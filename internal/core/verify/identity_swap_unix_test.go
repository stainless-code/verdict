//go:build unix

package verifycore

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/contenttree"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/testenv"
)

type swapCheckout struct {
	t    *testing.T
	root string
	done bool
}

func (c *swapCheckout) Run(context.Context, *core.Command) (core.Result, error) {
	if !c.done {
		c.done = true
		testenv.Recreate(c.t, c.root)
	}
	return core.Result{}, nil
}

func TestSharesRefuseACheckoutMadeAgainBetweenTwoEntries(t *testing.T) {
	t.Parallel()
	root := filepath.Join(resolvedTemp(t), "checkout")
	for _, dir := range []string{"one", "two"} {
		mustMkdirAll(t, filepath.Join(root, dir))
	}
	st := &state{req: &Request{}, share: []string{"one", "two"}}
	shared, ref := st.resolveShares(t.Context(), contenttree.Git{Root: root, Cmdr: &swapCheckout{t: t, root: root}})
	closeShares(shared)
	if ref == nil || !strings.Contains(ref.Message, `"two" resolves outside the checkout`) {
		t.Errorf("resolveShares = %v, %v, want the second entry refused", sharedRels(shared), ref)
	}
}

func TestPinShareRefusesAComponentMadeAgain(t *testing.T) {
	for _, swap := range []string{"deps", "deps/inner"} {
		t.Run(swap, func(t *testing.T) { assertPinShareRefuses(t, swap) })
	}
}

func assertPinShareRefuses(t *testing.T, swap string) {
	t.Helper()
	root := resolvedTemp(t)
	mustMkdirAll(t, filepath.Join(root, "deps", "inner"))
	rootID, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	at := filepath.Join(root, filepath.FromSlash(swap))
	restore := shareStepOpening
	t.Cleanup(func() { shareStepOpening = restore })
	shareStepOpening = func(path string) {
		if path == at {
			testenv.Recreate(t, at)
		}
	}
	dir, err := pinShare(root, rootID, "deps/inner")
	if err == nil {
		_ = dir.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "was replaced while it was opened") {
		t.Errorf("pinShare = %v, want %s refused", err, swap)
	}
}

func TestAGitLocationMadeAgainIsNotProtected(t *testing.T) {
	t.Parallel()
	dir := resolvedTemp(t)
	hooks, config := filepath.Join(dir, "hooks"), filepath.Join(dir, "config")
	mustMkdirAll(t, hooks)
	if err := os.WriteFile(config, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	protected, release := sandboxHoldProtected([]string{hooks, config, filepath.Join(dir, "absent")})
	defer release()
	if len(protected) != 2 {
		t.Fatalf("protected %d locations, want 2", len(protected))
	}
	for i, location := range []string{hooks, config} {
		testenv.Recreate(t, location)
		if sandboxAncestorIsNode(location, protected[i]) {
			t.Errorf("%s made again is taken as the protected one", location)
		}
	}
}

func TestABundleMadeAgainRefusesTheReceipt(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(resolvedTemp(t), "bundle")
	mustMkdirAll(t, dir)
	bundle, ref := openBundle(dir)
	if ref != nil {
		t.Fatal(ref)
	}
	defer bundle.close()
	testenv.Recreate(t, dir)
	if ref := bundle.unchanged(); ref == nil || ref.Code != codeVerifyFailed {
		t.Errorf("unchanged() = %v, want the new directory refused", ref)
	}
}

func resolvedTemp(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func mustMkdirAll(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
}
