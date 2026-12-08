package serve

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stainless-code/verdict/internal/storelock"
	"github.com/stainless-code/verdict/internal/testkit/linksweep"
)

// TestServerLocksRefuseALinkedStoreDirectory sweeps the server's two ways to a
// bundle lock.
func TestServerLocksRefuseALinkedStoreDirectory(t *testing.T) {
	bundle := func(root string) string { return filepath.Join(root, ".verdict", "state", "42") }
	linksweep.Run(t, "internal/serve.takeBundleLock", linksweep.Writer{
		Write: func(ctx context.Context, root string) string {
			jobs := &jobManager{lockWait: storelock.DefaultWait}
			unlock, jerr := jobs.takeBundleLock(ctx, &job{bundleDir: bundle(root)})
			if jerr != nil {
				return jerr.message
			}
			unlock()
			return ""
		},
	})
	linksweep.Run(t, "internal/serve.acquireBundleLock", linksweep.Writer{
		Write: func(ctx context.Context, root string) string {
			unlock, refusal := (&Server{}).acquireBundleLock(ctx, filepath.Join(bundle(root), "findings.json"))
			if refusal != nil {
				return refusal.message
			}
			unlock()
			return ""
		},
	})
}
