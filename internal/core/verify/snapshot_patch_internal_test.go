package verifycore

import (
	"os"
	"path/filepath"
	"testing"
)

// TestPatchBundleAnswersFromOneRead replaces patch.json after the bundle is
// pinned: the sig a receipt names and the command that runs still come from
// the same file, for every caller of the patch path.
func TestPatchBundleAnswersFromOneRead(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, patchFile), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"findingSig":"aaaa1111","verifyCmd":"check-a"}`)
	bundle, ref := openPatchBundle(dir)
	if ref != nil {
		t.Fatal(ref.Message)
	}
	defer bundle.close()
	write(`{"findingSig":"bbbb2222","verifyCmd":"check-b"}`)
	vcmd, ref := bundle.verifyCmd()
	if ref != nil || vcmd != "check-a" || bundle.sig != "aaaa1111" {
		t.Errorf("sig %q command %q (%v), want aaaa1111 check-a", bundle.sig, vcmd, ref)
	}
}
