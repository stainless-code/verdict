package config

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stainless-code/verdict/internal/testkit/linksweep"
)

// TestRunStateWritersRefuseALinkedStoreDirectory sweeps the run state's two
// ways in.
func TestRunStateWritersRefuseALinkedStoreDirectory(t *testing.T) {
	bundle := func(root string) string { return filepath.Join(root, VerdictDir, StateDirName, "42") }
	linksweep.Run(t, "internal/config.WriteRunState", linksweep.Writer{
		Write: func(_ context.Context, root string) string {
			if serr := WriteRunState(bundle(root), &RunState{}); serr != nil {
				return serr.Error()
			}
			return ""
		},
	})
	linksweep.Run(t, "internal/config.lockRunState", linksweep.Writer{
		Write: func(_ context.Context, root string) string {
			unlock, err := lockRunState(bundle(root))
			if err != nil {
				return err.Error()
			}
			unlock()
			return ""
		},
	})
}
