package readcommon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/storepath"
	"github.com/stainless-code/verdict/internal/testkit/linksweep"
)

func TestTheBundleLocksRefuseALinkedStoreDirectory(t *testing.T) {
	linksweep.Run(t, "internal/readcommon.lockBeside", linksweep.Writer{
		Write: func(ctx context.Context, root string) string {
			release, err := lockBeside(ctx, filepath.Join(root, ".verdict", "state", "42"), "fetch-", time.Second)
			if err != nil {
				return err.Error()
			}
			release()
			return ""
		},
	})
}

func TestAReviewBehindALinkedBundleStaysWhereItIs(t *testing.T) {
	outside, dir := t.TempDir(), filepath.Join(t.TempDir(), ".verdict", "state", "42")
	writeRound(t, outside, "one")
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	linkOrSkip(t, outside, dir)
	if _, err := SetReviewAside(dir, "s"); err == nil || !strings.Contains(err.Error(), storepath.ErrLinked.Error()) {
		t.Errorf("set aside through a link: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outside, reviewDocument)); err != nil {
		t.Errorf("the review outside is gone: %v", err)
	}
}
