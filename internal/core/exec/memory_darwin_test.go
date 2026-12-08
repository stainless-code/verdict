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
	requireStartedNow(t, row.started)
	if row.ppid != os.Getppid() || row.pgid != syscall.Getpgrp() || row.rss < 1<<20 {
		t.Errorf("row = ppid %d pgid %d rss %d, want %d %d and over 1 MiB",
			row.ppid, row.pgid, row.rss, os.Getppid(), syscall.Getpgrp())
	}
}

// requireStartedNow requires started to be this process's start, in seconds
// within this run and microseconds.
func requireStartedNow(t *testing.T, started string) {
	t.Helper()
	seconds, micros, found := strings.Cut(started, ".")
	if !found || started != startedAt(os.Getpid()) {
		t.Fatalf("started = %q, and %q asked for alone", started, startedAt(os.Getpid()))
	}
	at, err := strconv.ParseInt(seconds, 10, 64)
	if age := time.Since(time.Unix(at, 0)); err != nil || age < 0 || age > time.Hour {
		t.Errorf("started %q is %v ago (%v), want within this run", started, age, err)
	}
	if us, err := strconv.Atoi(micros); err != nil || us < 0 || us >= 1_000_000 {
		t.Errorf("microseconds = %q (%v)", micros, err)
	}
}

// TestAReplacementOfTheSameSecondIsNotTheMember puts at the number, before
// anything reads it again, a process that started in the same second as the
// member did: only the microseconds tell them apart.
func TestAReplacementOfTheSameSecondIsNotTheMember(t *testing.T) {
	t.Parallel()
	member, replacement := twoOfOneSecond(t)
	pinProcess(replacement.pid, member.started, nil)(t.Context())
	select {
	case err := <-replacement.exited:
		t.Fatalf("a process started %s was ended as the one started %s: %v",
			replacement.started, member.started, err)
	case <-time.After(time.Second):
	}
	pinProcess(replacement.pid, replacement.started, nil)(t.Context())
	select {
	case <-replacement.exited: //nolint:errcheck // a killed process exits with an error
	case <-time.After(10 * time.Second):
		t.Error("the process of that start time was not ended")
	}
}

type sleeper struct {
	exited  <-chan error
	started string
	pid     int
}

// twoOfOneSecond starts two processes within one second of the clock.
func twoOfOneSecond(t *testing.T) (sleeper, sleeper) {
	t.Helper()
	start := func() sleeper {
		child := osexec.CommandContext(t.Context(), "/bin/sleep", "30")
		if err := child.Start(); err != nil {
			t.Fatal(err)
		}
		exited := make(chan error, 1)
		go func() { exited <- child.Wait() }()
		return sleeper{pid: child.Process.Pid, started: startedAt(child.Process.Pid), exited: exited}
	}
	second := func(s sleeper) string {
		whole, _, _ := strings.Cut(s.started, ".")
		return whole
	}
	for range 20 {
		first, next := start(), start()
		if second(first) == second(next) {
			return first, next
		}
	}
	t.Fatal("no two processes started within one second")
	return sleeper{}, sleeper{}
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
