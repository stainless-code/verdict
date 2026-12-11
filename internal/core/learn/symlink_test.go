package learncore

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/kb"
)

const symlinkSeed = `{"id":"active-one","rule":"Retire the first active rule","scope":"internal","provenance":"manual","rigor":"walked","status":"active"}
{"id":"retired-one","rule":"Restore the first retired rule","scope":"internal","provenance":"manual","rigor":"walked","status":"retired"}
`

func TestKBWritesRefuseAnEscapingVerdictSymlink(t *testing.T) {
	pack := importFixture(t)
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, filepath.Base(kb.File)), []byte(symlinkSeed), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, config.VerdictDir)); err != nil {
		t.Fatalf("symlink .verdict: %v", err)
	}
	before := dirNames(t, outside)
	for _, mode := range writeModes(pack) {
		assertLayoutRefusal(t, root, mode)
	}
	if got := dirNames(t, outside); !slices.Equal(got, before) {
		t.Fatalf("the link target gained files: %v; want %v", got, before)
	}
}

type writeMode struct {
	req  *Request
	mode string
}

func writeModes(pack string) []writeMode {
	return []writeMode{
		{mode: "--rule", req: &Request{Rule: "Prefer literal argv", Scope: "internal", Rigor: "walked"}},
		{mode: "--pack", req: &Request{Pack: pack, ID: "safe-rule", Rigor: "pointed"}},
		{mode: "--retire", req: &Request{Retire: "active-one", Reason: vetoReason}},
		{mode: "--restore", req: &Request{Restore: "retired-one", Reason: vetoReason}},
	}
}

func assertLayoutRefusal(t *testing.T, root string, mode writeMode) {
	t.Helper()
	req := mode.req
	req.RepoRoot = root
	req.Runtime = &core.Runtime{}
	_, ref := Run(t.Context(), req)
	if ref == nil {
		t.Fatalf("%s on an escaping .verdict symlink = nil; want bad-config", mode.mode)
	}
	if ref.Code != config.CodeBadConfig {
		t.Errorf("%s code = %q (%s); want %q", mode.mode, ref.Code, ref.Message, config.CodeBadConfig)
	}
	if ref.Message != ".verdict is a symlink: refusing to write through it; replace the link with a real file or directory, then re-run" {
		t.Errorf("%s message = %q; want the layout sentence naming .verdict once", mode.mode, ref.Message)
	}
}

func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}
