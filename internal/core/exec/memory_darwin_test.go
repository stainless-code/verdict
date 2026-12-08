package exec

import (
	"encoding/binary"
	"os"
	osexec "os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestTheKernelRecordNamesTheProcess pins where each field is read from.
func TestTheKernelRecordNamesTheProcess(t *testing.T) {
	t.Parallel()
	rows, err := processTable(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(rows, func(row processRow) bool { return row.pid == os.Getpid() })
	if i < 0 {
		t.Fatalf("this process is not among the %d listed", len(rows))
	}
	row := rows[i]
	requireIdentityOfThisRun(t, row.identity)
	if row.ppid != os.Getppid() || row.pgid != syscall.Getpgrp() || row.rss < 1<<20 {
		t.Errorf("row = ppid %d pgid %d rss %d, want %d %d and over 1 MiB",
			row.ppid, row.pgid, row.rss, os.Getppid(), syscall.Getpgrp())
	}
}

// requireIdentityOfThisRun requires identity to be this process's: the unique
// id the kernel also gives on its own, then a start time within this run.
func requireIdentityOfThisRun(t *testing.T, identity string) {
	t.Helper()
	var alone [56]byte
	if !pidInfo(os.Getpid(), 17, alone[:]) {
		t.Fatal("this process has no unique id")
	}
	unique, started, found := strings.Cut(identity, "@")
	if !found || unique != strconv.FormatUint(binary.LittleEndian.Uint64(alone[16:]), 10) {
		t.Fatalf("identity = %q, want the unique id %d first", identity, binary.LittleEndian.Uint64(alone[16:]))
	}
	seconds, micros, _ := strings.Cut(started, ".")
	at, err := strconv.ParseInt(seconds, 10, 64)
	if age := time.Since(time.Unix(at, 0)); err != nil || age < 0 || age > time.Hour {
		t.Errorf("started %q is %v ago (%v), want within this run", started, age, err)
	}
	if us, err := strconv.Atoi(micros); err != nil || us < 0 || us >= 1_000_000 {
		t.Errorf("microseconds = %q (%v)", micros, err)
	}
}

// TestAReplacementStartedAtTheSameTimeIsNotTheMember pins that the start time
// is not the identity: it is read off the wall clock, so a clock set back gives
// a later process the member's. The member's record is made from the
// replacement's, with only the unique id of an earlier process.
func TestAReplacementStartedAtTheSameTimeIsNotTheMember(t *testing.T) {
	t.Parallel()
	child := osexec.CommandContext(t.Context(), "/bin/sleep", "30")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- child.Wait() }()
	pid := child.Process.Pid

	record := make([]byte, 192)
	if !pidInfo(pid, 18, record) {
		t.Fatal("the child has no record")
	}
	binary.LittleEndian.PutUint64(record[152:], binary.LittleEndian.Uint64(record[152:])-1)
	pinProcess(pid, rowOf(pid, record).identity, nil)(t.Context())
	select {
	case err := <-exited:
		t.Fatalf("a later process of the same start time was ended: %v", err)
	case <-time.After(time.Second):
	}
	pinProcess(pid, identityOf(pid), nil)(t.Context())
	select {
	case <-exited: //nolint:errcheck // a killed process exits with an error
	case <-time.After(10 * time.Second):
		t.Error("the process of that identity was not ended")
	}
}

// TestAMemberKeepsItsIdentityAcrossAnExec pins that a member which execs is
// still ended: were its identity to change with the program, it would escape.
func TestAMemberKeepsItsIdentityAcrossAnExec(t *testing.T) {
	t.Parallel()
	pid, stdin, exited := startThatExecs(t)
	identity := identityOf(pid)
	first, found := incarnation(pid)
	if !found || identity == "" {
		t.Fatalf("the child has no identity (%q)", identity)
	}
	replace(t, pid, first, stdin)
	if now := identityOf(pid); now != identity {
		t.Errorf("identity after an exec = %q, want %q", now, identity)
	}
	pinProcess(pid, identity, nil)(t.Context())
	select {
	case <-exited: //nolint:errcheck // a killed process exits with an error
	case <-time.After(10 * time.Second):
		t.Error("the member was not ended after its exec")
	}
}

func TestHeldMemoryIsTheLargerCount(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ resident, footprint, want uint64 }{
		{resident: 3, footprint: 5, want: 5},
		{resident: 9, footprint: 2, want: 9},
	} {
		usage := make([]byte, 96)
		binary.LittleEndian.PutUint64(usage[64:], tc.resident)
		binary.LittleEndian.PutUint64(usage[72:], tc.footprint)
		if got := heldBy(usage); got != int64(tc.want) {
			t.Errorf("resident %d, footprint %d: held %d, want %d", tc.resident, tc.footprint, got, tc.want)
		}
	}
}
