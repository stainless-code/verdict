package exec

import (
	"context"
	"encoding/binary"
	"strconv"
	"syscall"
	"unsafe"
)

// The kernel's unique id counts up from boot and survives exec; the start time
// is read off the wall clock, so alone it could repeat.
const (
	allPIDs = 1

	// proc_pidinfo's PROC_PIDT_BSDINFOWITHUNIQID and what is read of it.
	bsdInfo     = 18
	bsdInfoSize = 192
	bsdState    = 4
	bsdPPID     = 16
	bsdPGID     = 100
	bsdStartSec = 120
	bsdStartUS  = 128
	bsdUniqueID = 152
	zombie      = 5

	// proc_pid_rusage's RUSAGE_INFO_V0 and what is read of it.
	rusageFlavor    = 0
	rusageSize      = 96
	rusageResident  = 64
	rusageFootprint = 72

	decimal = 10
)

//go:cgo_import_dynamic libc_proc_pid_rusage proc_pid_rusage "/usr/lib/libSystem.B.dylib"

var procRusageAddr uintptr

func processTable(ctx context.Context) ([]processRow, error) {
	pids, err := listPIDs(allPIDs, 0)
	if err != nil {
		return nil, err
	}
	var rows []processRow
	for _, pid := range pids {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if row, live := readProcess(int(pid)); live {
			row.rss = memoryOf(row.pid)
			rows = append(rows, row)
		}
	}
	if len(rows) == 0 {
		return nil, watchdogError("the kernel lists no process")
	}
	return rows, nil
}

func readProcess(pid int) (processRow, bool) {
	var record [bsdInfoSize]byte
	if pid == 0 || !pidInfo(pid, bsdInfo, record[:]) || record[bsdState] == zombie {
		return processRow{}, false
	}
	return rowOf(pid, record[:]), true
}

func rowOf(pid int, record []byte) processRow {
	number := func(at int) int {
		return int(int32(binary.LittleEndian.Uint32(record[at:]))) //nolint:gosec // G115: a pid_t
	}
	count := func(at int) string { return strconv.FormatUint(binary.LittleEndian.Uint64(record[at:]), decimal) }
	return processRow{
		pid: pid, ppid: number(bsdPPID), pgid: number(bsdPGID),
		identity: count(bsdUniqueID) + "@" + count(bsdStartSec) + "." + count(bsdStartUS),
	}
}

func memoryOf(pid int) int64 {
	var usage [rusageSize]byte
	result, _, errno := libSystemCall(procRusageAddr, uintptr(pid), rusageFlavor,
		uintptr(unsafe.Pointer(&usage[0])), 0, 0, 0)
	if errno != 0 || int32(result) != 0 { //nolint:gosec // G115: the call returns a C int
		return 0
	}
	return heldBy(usage[:])
}

// The footprint still counts a page the system has compressed or swapped out.
func heldBy(usage []byte) int64 {
	held := max(binary.LittleEndian.Uint64(usage[rusageResident:]), binary.LittleEndian.Uint64(usage[rusageFootprint:]))
	return int64(held) //nolint:gosec // G115: a process holds far less than the int64 range
}

func swappedBytes(int) int64 { return 0 }

func pinProcess(pid int, identity string, mark *launchMark) func(context.Context) {
	return func(context.Context) {
		signalIf(pid, syscall.SIGKILL, func() bool { return mark.holds(pid) || identityOf(pid) == identity })
	}
}

func identityOf(pid int) string {
	row, _ := readProcess(pid)
	return row.identity
}
