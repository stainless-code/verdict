//go:build windows

package dashboard

import (
	"errors"
	"syscall"
	"testing"
	"unsafe"
)

// TestInputRecordLayout pins INPUT_RECORD's size: PeekConsoleInputW writes
// 20 bytes per record, so any other size reads the wrong fields.
func TestInputRecordLayout(t *testing.T) {
	t.Parallel()
	if got := unsafe.Sizeof(inputRecord{}); got != 20 {
		t.Fatalf("inputRecord is %d bytes, want 20", got)
	}
}

func TestRestoreFailureIsNotNoVT(t *testing.T) {
	t.Parallel()
	bad := &winTTY{in: syscall.InvalidHandle, out: syscall.InvalidHandle}
	if err := bad.restore(); !errors.Is(err, errRestore) {
		t.Fatalf("restore = %v, want errRestore", err)
	}
}
