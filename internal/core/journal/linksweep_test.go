package journal

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/storelock"
	"github.com/stainless-code/verdict/internal/testkit/linksweep"
)

// TestJournalRefusesALinkedJournalDirectory sweeps the directories the journal
// creates under the user's state directory.
func TestJournalRefusesALinkedJournalDirectory(t *testing.T) {
	linksweep.Run(t, "internal/core/journal.appendLineWithLimits", linksweep.Writer{
		Write: func(_ context.Context, root string) string {
			path := filepath.Join(root, "verdict", "journal", "repo-key", "bundle.jsonl")
			err := appendLineWithLimits(path, "repo", []byte("{}\n"), time.Unix(0, 0), storelock.DefaultWait, 0, 0)
			if err != nil {
				return err.Error()
			}
			return ""
		},
	})
}
