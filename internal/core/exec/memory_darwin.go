package exec

import (
	"context"
	"encoding/binary"
	"errors"
	"runtime"
	"strconv"
	"syscall"
	"unsafe"
)

// The kernel's own records are read, not ps's report of them: one record names
// a process, its parent and group and when it started to the microsecond.
const (
	// The sysctl name kern.proc.all, and kern.proc.pid with a number after it.
	ctlKern     = 1
	kernProc    = 14
	kernProcAll = 0
	kernProcPID = 1

	// struct kinfo_proc and what is read of it.
	kinfoSize     = 648
	kinfoStartSec = 0
	kinfoStartUS  = 8
	kinfoState    = 36
	kinfoPID      = 40
	kinfoPPID     = 560
	kinfoPGID     = 564
	zombie        = 5

	// listRoom is the room for processes that start between asking how many
	// there are and listing them, and listTries bounds the asking.
	listRoom  = 64
	listTries = 4

	// proc_pid_rusage's RUSAGE_INFO_V0 and what is read of it.
	rusageFlavor    = 0
	rusageSize      = 96
	rusageResident  = 64
	rusageFootprint = 72

	decimal = 10
)

//go:cgo_import_dynamic libc_sysctl sysctl "/usr/lib/libSystem.B.dylib"
//go:cgo_import_dynamic libc_proc_pid_rusage proc_pid_rusage "/usr/lib/libSystem.B.dylib"

// The trampolines in mark_darwin_$GOARCH.s.
var sysctlAddr, procRusageAddr uintptr

// processTable reads every live process from the kernel.
func processTable(ctx context.Context) ([]processRow, error) {
	records, err := kernelRecords([]int32{ctlKern, kernProc, kernProcAll})
	if err != nil {
		return nil, watchdogError("list the processes: " + err.Error())
	}
	var rows []processRow
	for ; len(records) >= kinfoSize; records = records[kinfoSize:] {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		rows = appendLive(rows, records)
	}
	if len(rows) == 0 {
		return nil, watchdogError("the kernel lists no process")
	}
	return rows, nil
}

// appendLive adds the process of record to rows, with what it holds, unless it
// has ended.
func appendLive(rows []processRow, record []byte) []processRow {
	row, state := kernelRow(record)
	if state == zombie || row.pid == 0 {
		return rows
	}
	row.rss = memoryOf(row.pid)
	return append(rows, row)
}

// kernelRow is what one record says of its process, and the process's state.
func kernelRow(record []byte) (processRow, byte) {
	number := func(at int) int {
		return int(int32(binary.LittleEndian.Uint32(record[at:]))) //nolint:gosec // G115: a pid_t
	}
	started := strconv.FormatUint(binary.LittleEndian.Uint64(record[kinfoStartSec:]), decimal) + "." +
		strconv.FormatUint(uint64(binary.LittleEndian.Uint32(record[kinfoStartUS:])), decimal)
	return processRow{
		pid: number(kinfoPID), ppid: number(kinfoPPID), pgid: number(kinfoPGID), started: started,
	}, record[kinfoState]
}

// kernelRecords reads the process records the sysctl name mib holds.
func kernelRecords(mib []int32) ([]byte, error) {
	var err error
	for range listTries {
		var size uintptr
		if err = sysctl(mib, nil, &size); err != nil {
			return nil, err
		}
		records := make([]byte, size+listRoom*kinfoSize)
		size = uintptr(len(records))
		err = sysctl(mib, &records[0], &size)
		if err == nil {
			return records[:size], nil
		}
		if !errors.Is(err, syscall.ENOMEM) {
			break
		}
	}
	return nil, err
}

func sysctl(mib []int32, into *byte, size *uintptr) error {
	_, _, errno := libSystemCall(sysctlAddr, uintptr(unsafe.Pointer(&mib[0])), uintptr(len(mib)),
		uintptr(unsafe.Pointer(into)), uintptr(unsafe.Pointer(size)), 0, 0)
	runtime.KeepAlive(mib)
	if errno != 0 {
		return errno
	}
	return nil
}

// memoryOf is what pid holds ([heldBy]), 0 for another user's process, which
// no sandboxed tree holds: the sandbox starts no setuid program.
func memoryOf(pid int) int64 {
	var usage [rusageSize]byte
	result, _, errno := libSystemCall(procRusageAddr, uintptr(pid), rusageFlavor,
		uintptr(unsafe.Pointer(&usage[0])), 0, 0, 0)
	if errno != 0 || int32(result) != 0 { //nolint:gosec // G115: the call returns a C int
		return 0
	}
	return heldBy(usage[:])
}

// heldBy is the larger of a usage record's resident pages and its physical
// footprint: the footprint still counts a page the system has compressed or
// swapped out.
func heldBy(usage []byte) int64 {
	held := max(binary.LittleEndian.Uint64(usage[rusageResident:]), binary.LittleEndian.Uint64(usage[rusageFootprint:]))
	return int64(held) //nolint:gosec // G115: a process holds far less than the int64 range
}

// swappedBytes has nothing to add: [memoryOf] counts them.
func swappedBytes(int) int64 { return 0 }

// pinProcess is the kill of the process listed as pid started at started: it is
// signaled while it is under the launch's mark, or started when it did, and no
// later process given the number is ([signalIf]).
func pinProcess(pid int, started string, mark *launchMark) func(context.Context) {
	return func(context.Context) {
		signalIf(pid, syscall.SIGKILL, func() bool { return mark.holds(pid) || startedAt(pid) == started })
	}
}

// startedAt is when the process pid started, "" when there is none.
func startedAt(pid int) string {
	records, err := kernelRecords([]int32{ctlKern, kernProc, kernProcPID, int32(pid)}) //nolint:gosec // G115: a pid_t
	if err != nil || len(records) < kinfoSize {
		return ""
	}
	row, _ := kernelRow(records)
	return row.started
}
