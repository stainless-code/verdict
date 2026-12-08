//go:build unix

package extensioncore_test

import (
	"context"
	"errors"
	"os"
	"syscall"
	"testing"
)

// TestAPipeAtAPinnedPathIsRefused pins that a pipe put where the program was
// is refused, not waited on.
func TestAPipeAtAPinnedPathIsRefused(t *testing.T) {
	requireSandbox(t)
	ext := fixture(t, "exit 0")
	late := content()
	fill := late.Fill
	late.Fill = func(ctx context.Context, view string) ([]string, error) {
		if err := errors.Join(os.Remove(ext.Path), syscall.Mkfifo(ext.Path, 0o700)); err != nil {
			return nil, err
		}
		return fill(ctx, view)
	}
	_, err := host(t, "").Scan(t.Context(), &ext, late)
	wantRefusal(t, err, "extension-invalid", "not a regular file")
}

// TestAProgramThatLostItsExecuteBitIsRefused pins that the copy is made from a
// file that is still a program, not only from one that was when first looked
// at.
func TestAProgramThatLostItsExecuteBitIsRefused(t *testing.T) {
	requireSandbox(t)
	ext := fixture(t, "exit 0")
	late := content()
	fill := late.Fill
	late.Fill = func(ctx context.Context, view string) ([]string, error) {
		if err := os.Chmod(ext.Path, 0o600); err != nil {
			return nil, err
		}
		return fill(ctx, view)
	}
	refusedUnrun(t, host(t, ""), &ext, late, "extension-invalid", "not an executable file")
}
