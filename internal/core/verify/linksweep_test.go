package verifycore

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/testkit/linksweep"
)

func TestReceiptBundleRefusesALinkedStoreDirectory(t *testing.T) {
	linksweep.Run(t, "internal/core/verify.openBundle", linksweep.Writer{
		Write: func(_ context.Context, root string) string {
			handle, ref := openBundle(filepath.Join(root, ".verdict", "state", "42"))
			if ref != nil {
				return ref.Message
			}
			handle.close()
			return ""
		},
	})
}

func TestVerifyHistoryRefusesALinkedStoreDirectory(t *testing.T) {
	linksweep.Run(t, "internal/core/verify.appendHistory", linksweep.Writer{Write: appendOneRun})
}

func appendOneRun(ctx context.Context, root string) string {
	handle := &bundleHandle{dir: filepath.Join(root, ".verdict", "state", "42")}
	if pinned, err := os.OpenRoot(handle.dir); err == nil {
		defer func() { _ = pinned.Close() }()
		handle.root = pinned
		if handle.info, err = pinned.Stat("."); err != nil {
			return err.Error()
		}
	}
	st := &state{req: &Request{}}
	if ref := st.appendHistory(ctx, handle, &core.VerifyRun{
		At: "2026-01-01T00:00:00Z", Command: "true", Tree: "t", Status: core.VerifyFreshPass,
	}); ref != nil {
		return ref.Message
	}
	return ""
}
