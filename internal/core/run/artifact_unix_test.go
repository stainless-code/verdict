//go:build unix

package run

import (
	"path/filepath"
	"syscall"
	"testing"
)

func TestRunRefusesAFIFOInTheBundle(t *testing.T) {
	t.Parallel()
	assertUnsafeBundleRefused(t, func(_ *testing.T, bundle, _ string) error {
		return syscall.Mkfifo(filepath.Join(bundle, "cost.json"), 0o600)
	})
}
