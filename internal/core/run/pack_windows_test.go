package run

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Another program reads a file of the first copy when the first agent is to get
// it: for a moment, or for as long as that agent is at work.
func TestAFileOfTheFirstCopyIsOpenInAnotherProgram(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		open  time.Duration
		stays bool
	}{
		"for a moment": {open: 200 * time.Millisecond},
		"for long":     {open: time.Minute, stays: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ws, root := fakeCanonical(t, manyFiles())
			want, _ := viewOf(t, ws, root)
			first := ws.tree
			packNow(t, ws)
			closeIt := openFor(t, filepath.Join(first, "flat", "f7.txt"), tc.open)
			v, strays := viewOf(t, ws, root)
			requireSameTree(t, v, want)
			shut(t, v)
			wantStrays(t, strays())
			if _, err := os.Lstat(first); tc.stays != (err == nil) {
				t.Errorf("the first copy is there: %v, want %v", err == nil, tc.stays)
			}
			closeIt()
		})
	}
}

func openFor(t *testing.T, file string, d time.Duration) (closeIt func()) {
	t.Helper()
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	timer := time.AfterFunc(d, func() { _ = f.Close() })
	return func() {
		if timer.Stop() {
			_ = f.Close()
		}
	}
}
