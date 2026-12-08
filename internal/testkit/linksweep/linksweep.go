// Package linksweep proves that no store writer follows a link out of its
// repository. [Writers] is the table of writers; each package runs its own
// rows with [Run], because most writers are unexported. The architecture guard
// fails for a function that takes a store lock without a row here, and for a
// row no test runs.
package linksweep

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/storepath"
)

const (
	bundle = ".verdict/state/42"
	home   = ".verdict"
)

// Writers maps each writer, as "<package directory>.<function>", to the
// directory it writes in. Every level of that directory is linked in turn.
var Writers = map[string]string{
	// What every other store write goes through.
	"internal/atomic.CreateFileModeIn":        bundle,
	"internal/atomic.Replace":                 bundle,
	"internal/atomic.WriteErrSidecar":         bundle,
	"internal/atomic.WriteFile":               bundle,
	"internal/atomic.WriteFileIn":             bundle,
	"internal/atomic.WriteFileKeepingModTime": bundle,
	"internal/atomic.WriteFileMode":           bundle,
	"internal/atomic.WriteFileModeIn":         bundle,
	"internal/atomic.WriteFileModeInAt":       bundle,
	"internal/atomic.WriteThrough":            bundle,
	"internal/storelock.Acquire":              bundle,
	"internal/storelock.AcquireContext":       bundle,
	"internal/storepath.Mkdir":                bundle,
	"internal/storepath.MkdirAll":             bundle,
	"internal/storepath.MkdirTemp":            bundle,
	"internal/storepath.OpenRoot":             bundle,
	"internal/storepath.Remove":               bundle,
	"internal/storepath.RemoveAll":            bundle,

	// The writers that own a store.
	"internal/config.WriteRunState":              bundle,
	"internal/config.lockRunState":               bundle,
	"internal/core/backtest.lockReverts":         home,
	"internal/core/drain.AppendLedger":           bundle,
	"internal/core/fetch.writeBudgetReceipt":     bundle,
	"internal/core/journal.appendLineWithLimits": "verdict/journal/repo-key",
	"internal/core/run.acquireMonthlyLock":       ".verdict/state",
	"internal/core/run.updateLedger":             bundle,
	"internal/core/triage.lockBundle":            bundle,
	"internal/core/verify.appendHistory":         bundle,
	"internal/drain.acquireDrainLock":            bundle,
	"internal/incident.lock":                     home,
	"internal/kb.acquireLock":                    home,
	"internal/kb.appendJoin":                     home,
	"internal/lsp.lockBundle":                    bundle,
	"internal/serve.acquireBundleLock":           bundle,
	"internal/serve.takeBundleLock":              bundle,

	// The writers that confine through a directory handle of their own.
	"internal/core/fetch.writeContextFiles": bundle,
	"internal/core/learn.persistRejection":  ".verdict/learning-rejections",
	"internal/core/learn.writeProposal":     ".verdict/learnings/learn-42",
	"internal/core/pack.openPacksRoot":      ".verdict/packs",
	"internal/core/run.retireArtifacts":     bundle,
	"internal/core/verify.openBundle":       bundle,
	"internal/repro.capture":                bundle,
}

// RunAll runs the rows of writes, which share one seed. The architecture guard
// reads their names from the map written out in the call.
func RunAll(t *testing.T, seed func(string) error, writes map[string]func(context.Context, string) string) {
	t.Helper()
	for id, write := range writes {
		Run(t, id, Writer{Seed: seed, Write: write})
	}
}

// Writer is one row's two halves.
type Writer struct {
	// Seed lays down, under a fresh root, what the writer needs to succeed.
	// Nil seeds nothing.
	Seed func(root string) error
	// Write runs the writer against root and answers its refusal text, ""
	// when it succeeded.
	Write func(ctx context.Context, root string) string
}

// dirMode is the mode of the directories the sweep lays down.
const dirMode = 0o755

// Run sweeps the writer named id. It must succeed on a real layout, so a
// refusal for any other reason cannot pass. Then each level of its directory
// is a link to a directory outside the root, first an empty one and then one
// holding what was there, and the writer must refuse naming the link and leave
// the outside directory as it was.
func Run(t *testing.T, id string, w Writer) {
	t.Helper()
	dir, listed := Writers[id]
	if !listed {
		t.Fatalf("%s has no row in linksweep.Writers", id)
	}
	t.Run(id+"/unlinked", func(t *testing.T) {
		t.Helper()
		if refusal := w.Write(t.Context(), seeded(t, dir, w)); refusal != "" {
			t.Fatalf("on a real layout the writer refused: %s", refusal)
		}
	})
	parts := strings.Split(dir, "/")
	for end := 1; end <= len(parts); end++ {
		level := strings.Join(parts[:end], "/")
		t.Run(id+"/linked "+level+" to an empty directory", func(t *testing.T) {
			t.Helper()
			linkedToEmpty(t, level, w)
		})
		t.Run(id+"/linked "+level+" to its moved content", func(t *testing.T) {
			t.Helper()
			linkedToContent(t, dir, level, w)
		})
	}
}

func linkedToEmpty(t *testing.T, level string, w Writer) {
	t.Helper()
	root, outside := t.TempDir(), t.TempDir()
	link := filepath.Join(root, filepath.FromSlash(level))
	mkdir(t, filepath.Dir(link))
	symlink(t, outside, link)
	refused(t, w, root, outside)
}

func linkedToContent(t *testing.T, dir, level string, w Writer) {
	t.Helper()
	root := seeded(t, dir, w)
	link := filepath.Join(root, filepath.FromSlash(level))
	outside := filepath.Join(t.TempDir(), "moved")
	if err := os.Rename(link, outside); err != nil {
		t.Fatal(err)
	}
	symlink(t, outside, link)
	refused(t, w, root, outside)
}

func refused(t *testing.T, w Writer, root, outside string) {
	t.Helper()
	before := snapshot(t, outside)
	refusal := w.Write(t.Context(), root)
	if !strings.Contains(refusal, storepath.ErrLinked.Error()) {
		t.Errorf("refusal = %q, want one saying the path %q", refusal, storepath.ErrLinked)
	}
	if after := snapshot(t, outside); after != before {
		t.Errorf("outside the root changed:\n before %q\n after  %q", before, after)
	}
}

func seeded(t *testing.T, dir string, w Writer) string {
	t.Helper()
	root := t.TempDir()
	mkdir(t, filepath.Join(root, filepath.FromSlash(dir)))
	if w.Seed == nil {
		return root
	}
	if err := w.Seed(root); err != nil {
		t.Fatal(err)
	}
	return root
}

func mkdir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, dirMode); err != nil {
		t.Fatal(err)
	}
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("this platform cannot create symlinks here: %v", err)
	}
}

// snapshot lists every entry below dir with each file's bytes.
func snapshot(t *testing.T, dir string) string {
	t.Helper()
	var out strings.Builder
	tree := os.DirFS(dir)
	err := fs.WalkDir(tree, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		out.WriteString(name + "\n")
		return appendFile(&out, tree, name, d)
	})
	if err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func appendFile(out *strings.Builder, tree fs.FS, name string, d fs.DirEntry) error {
	if !d.Type().IsRegular() {
		return nil
	}
	raw, err := fs.ReadFile(tree, name)
	out.Write(raw)
	return err //nolint:wrapcheck // the walk reports it to the test
}
