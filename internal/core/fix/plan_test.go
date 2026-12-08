package fixcore_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	fixcore "github.com/stainless-code/verdict/internal/core/fix"
	"github.com/stainless-code/verdict/internal/gitcmd"
	"github.com/stainless-code/verdict/internal/testenv"
)

const (
	baseNotes  = "one\ntwo\nthree\nfour\nfive\nsix\nseven\neight\nnine\nten\n"
	fixedNotes = "one\nTWO\nthree\nfour\nfive\nsix\nseven\neight\nnine\nTEN"
)

// checkout is a repository holding base files, with fix.patch carrying the
// diff to changed and the worktree back at base. An empty changed value
// deletes the file.
type checkout struct {
	t      *testing.T
	root   string
	bundle string
}

func newCheckout(t *testing.T, base, changed map[string]string) *checkout {
	t.Helper()
	root := t.TempDir()
	c := &checkout{t: t, root: root, bundle: filepath.Join(root, ".verdict", "state", "local-x")}
	for name, text := range base {
		c.write(name, text)
	}
	testenv.Checkout(t, root)
	for name, text := range changed {
		if text == "" {
			c.remove(name)
			continue
		}
		c.write(name, text)
		c.git("add", "-N", name)
	}
	patch := c.git("diff", "HEAD", "--no-color", "--full-index", "--no-renames", "--src-prefix=a/", "--dst-prefix=b/")
	c.setPatch(patch)
	c.git("reset", "-q", "--hard")
	return c
}

func (c *checkout) git(args ...string) string {
	c.t.Helper()
	argv := gitcmd.Argv(c.root, args...)
	cmd := exec.CommandContext(c.t.Context(), argv[0], argv[1:]...)
	cmd.Env = gitcmd.Env(testenv.Base(nil))
	out, err := cmd.Output()
	if err != nil {
		c.t.Fatalf("git %v: %v", args, err)
	}
	return string(out)
}

func (c *checkout) write(name, text string) {
	c.t.Helper()
	full := filepath.Join(c.root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		c.t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
		c.t.Fatal(err)
	}
}

func (c *checkout) remove(name string) {
	c.t.Helper()
	if err := os.Remove(filepath.Join(c.root, filepath.FromSlash(name))); err != nil {
		c.t.Fatal(err)
	}
}

func (c *checkout) setPatch(text string) {
	c.t.Helper()
	if err := os.MkdirAll(c.bundle, 0o755); err != nil {
		c.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(c.bundle, "fix.patch"), []byte(text), 0o644); err != nil {
		c.t.Fatal(err)
	}
}

func noBuffers(string) []fixcore.Buffer { return nil }

func (c *checkout) plan(open func(string) []fixcore.Buffer) *fixcore.Plan {
	c.t.Helper()
	plan, ref := fixcore.PlanPatch(c.root, c.bundle, open)
	if ref != nil {
		c.t.Fatalf("PlanPatch: %s: %s", ref.Code, ref.Message)
	}
	return plan
}

func (c *checkout) refused(code, message string) {
	c.t.Helper()
	plan, ref := fixcore.PlanPatch(c.root, c.bundle, noBuffers)
	if ref == nil {
		c.t.Fatalf("PlanPatch planned %+v, want refusal %s", plan.Files, code)
	}
	if ref.Code != code || !strings.Contains(ref.Message, message) {
		c.t.Fatalf("refusal = %s: %s, want %s containing %q", ref.Code, ref.Message, code, message)
	}
}

// row is a planned file as one comparable line.
func row(f *fixcore.PlannedFile) string {
	text := func(s *string) string {
		if s == nil {
			return "<nil>"
		}
		return *s
	}
	return strings.Join([]string{f.Path, f.Op, f.State, f.Reason, text(f.Before), text(f.After)}, "|")
}

func rows(plan *fixcore.Plan) []string {
	out := make([]string, len(plan.Files))
	for i := range plan.Files {
		out[i] = row(&plan.Files[i])
	}
	return out
}

func wantRows(t *testing.T, plan *fixcore.Plan, want ...string) {
	t.Helper()
	if got := rows(plan); !slices.Equal(got, want) {
		t.Fatalf("plan =\n%q\nwant\n%q", got, want)
	}
}

func TestPlanPatchModifyCreateDelete(t *testing.T) {
	c := newCheckout(t,
		map[string]string{"dir/my notes.txt": baseNotes, "gone.txt": "bye\n"},
		map[string]string{"dir/my notes.txt": fixedNotes, "gone.txt": "", "né/new.txt": "hello\n"})

	plan := c.plan(noBuffers)
	wantRows(t, plan,
		"dir/my notes.txt|modify|ready||"+baseNotes+"|"+fixedNotes,
		"gone.txt|delete|ready||bye\n|",
		"né/new.txt|create|ready||"+"|hello\n")
	if plan.Stale() != nil || len(plan.SHA256) != 64 {
		t.Fatalf("stale = %v, sha = %q", plan.Stale(), plan.SHA256)
	}

	// The same patch over the changed tree reads as applied.
	c.write("dir/my notes.txt", fixedNotes)
	c.remove("gone.txt")
	c.write("né/new.txt", "hello\n")
	applied := c.plan(noBuffers)
	wantRows(t, applied,
		"dir/my notes.txt|modify|applied||"+baseNotes+"|"+fixedNotes,
		"gone.txt|delete|applied||bye\n|",
		"né/new.txt|create|applied||"+"|hello\n")
	if applied.Stale() == nil {
		t.Fatal("an applied patch must not apply again")
	}
}

func TestPlanPatchEmptyFiles(t *testing.T) {
	c := newCheckout(t, map[string]string{"keep.txt": "k\n"}, nil)
	c.write("empty.txt", "")
	c.git("add", "-N", "empty.txt")
	c.setPatch(c.git("diff", "HEAD", "--full-index", "--no-renames", "--src-prefix=a/", "--dst-prefix=b/"))
	c.git("reset", "-q")
	c.remove("empty.txt")

	wantRows(t, c.plan(noBuffers), "empty.txt|create|ready|||")
}

// TestPlanPatchCapsWhatOnePlanCarries pins the bound on both sides together:
// each file is under its own cap, and the plan would still not fit one message.
func TestPlanPatchCapsWhatOnePlanCarries(t *testing.T) {
	big := strings.Repeat("a line of text\n", 150_000)
	c := newCheckout(t, map[string]string{"big.txt": big}, map[string]string{"big.txt": big + "more\n"})
	c.refused("patch-unsafe", "changes more than 4194304 bytes of files")
}

// TestPlanPatchRefusesAChangedFile covers every way a file can differ from the
// patch's base: none of them is ever applied around.
func TestPlanPatchRefusesAChangedFile(t *testing.T) {
	c := newCheckout(t, map[string]string{"notes.txt": baseNotes}, map[string]string{"notes.txt": fixedNotes})
	for name, text := range map[string]string{
		"a line outside every hunk": strings.Replace(baseNotes, "five", "5", 1),
		"a context line":            strings.Replace(baseNotes, "three", "3", 1),
		"the hunk moved down":       "zero\n" + baseNotes,
		"half applied":              strings.Replace(baseNotes, "two", "TWO", 1),
		"mixed line endings":        strings.Replace(baseNotes, "one\n", "one\r\n", 1),
	} {
		c.write("notes.txt", text)
		wantRows(t, c.plan(noBuffers), "notes.txt|modify|stale|changed since the patch was made|<nil>|<nil>")
		if t.Failed() {
			t.Fatal(name)
		}
	}
	c.remove("notes.txt")
	wantRows(t, c.plan(noBuffers), "notes.txt|modify|stale|changed since the patch was made|<nil>|<nil>")
}

func TestPlanPatchRefusesAnOccupiedCreate(t *testing.T) {
	c := newCheckout(t, map[string]string{"keep.txt": "k\n"}, map[string]string{"new.txt": "hello\n"})
	c.write("new.txt", "mine\n")
	wantRows(t, c.plan(noBuffers), "new.txt|create|stale|changed since the patch was made|<nil>|<nil>")
}

func TestPlanPatchOpenBuffers(t *testing.T) {
	c := newCheckout(t, map[string]string{"notes.txt": baseNotes}, map[string]string{"notes.txt": fixedNotes})
	const unsaved = "notes.txt|modify|stale|has unsaved changes in the editor|<nil>|<nil>"
	for name, tc := range map[string]struct {
		want   string
		buffer fixcore.Buffer
	}{
		"clean": {
			buffer: fixcore.Buffer{Text: baseNotes, Known: true},
			want:   "notes.txt|modify|ready||" + baseNotes + "|" + fixedNotes,
		},
		"unsaved":               {buffer: fixcore.Buffer{Text: baseNotes + "typing", Known: true}, want: unsaved},
		"already holds the fix": {buffer: fixcore.Buffer{Text: fixedNotes, Known: true}, want: unsaved},
		"untracked text": {
			want: "notes.txt|modify|stale|is open in the editor and too large to compare|<nil>|<nil>",
		},
	} {
		t.Run(name, func(t *testing.T) {
			plan, ref := fixcore.PlanPatch(c.root, c.bundle, func(string) []fixcore.Buffer {
				return []fixcore.Buffer{tc.buffer}
			})
			if ref != nil {
				t.Fatal(ref.Message)
			}
			wantRows(t, plan, tc.want)
		})
	}
}

// TestPlanPatchCRLFCheckout is core.autocrlf: git stores LF, the checkout and
// the editor hold CRLF, and the result keeps CRLF.
func TestPlanPatchCRLFCheckout(t *testing.T) {
	c := newCheckout(t, map[string]string{"a.txt": "x\ny\n"}, map[string]string{"a.txt": "x\nz\n"})
	c.write("a.txt", "x\r\ny\r\n")
	wantRows(t, c.plan(noBuffers), "a.txt|modify|ready||x\r\ny\r\n|x\r\nz\r\n")
}

func TestPlanPatchByteOrderMark(t *testing.T) {
	c := newCheckout(t, map[string]string{"a.txt": "\ufeffx\n"}, map[string]string{"a.txt": "\ufeffy\n"})
	plan, ref := fixcore.PlanPatch(c.root, c.bundle, func(string) []fixcore.Buffer {
		return []fixcore.Buffer{{Text: "x\n", Known: true}}
	})
	if ref != nil {
		t.Fatal(ref.Message)
	}
	wantRows(t, plan, "a.txt|modify|ready||x\n|y\n")
}

// patchFor is a one-line modification of path, shaped as git writes it.
func patchFor(path string) string {
	return "diff --git a/" + path + " b/" + path + "\n" +
		"index 5626abf0f72e58d7a153368ba57db4c673c0e171..f719efd430d52bcfc8566a43b2eb655688d38871 100644\n" +
		"--- a/" + path + "\n+++ b/" + path + "\n@@ -1 +1 @@\n-one\n+two\n"
}

func TestPlanPatchAcceptsTheHandWrittenShape(t *testing.T) {
	c := newCheckout(t, map[string]string{"a.txt": "one\n"}, map[string]string{"a.txt": "zzz\n"})
	c.setPatch(patchFor("a.txt"))
	wantRows(t, c.plan(noBuffers), "a.txt|modify|ready||one\n|two\n")
}

func TestPlanPatchRefusesPaths(t *testing.T) {
	c := newCheckout(t, map[string]string{"a.txt": "one\n"}, map[string]string{"a.txt": "two\n"})
	outside := filepath.Join(filepath.Dir(c.root), "outside.txt")
	for _, path := range []string{
		"../outside.txt",
		"sub/../../outside.txt",
		"/etc/hosts",
		outside,
		"a\\b.txt",
		".git/hooks/pre-commit",
		".GIT/config",
		".git./config",
		"sub/.git /config",
		"git~1/config",
		".g\u200cit/config",
		".verdict/state/local-x/verify-receipt.json",
		".Verdict/State/local-x/findings.json",
	} {
		c.setPatch(patchFor(path))
		c.refused("patch-unsafe", "")
		if t.Failed() {
			t.Fatal(path)
		}
	}
}

func TestPlanPatchRefusesLinks(t *testing.T) {
	c := newCheckout(t, map[string]string{"a.txt": "one\n"}, map[string]string{"a.txt": "two\n"})
	elsewhere := t.TempDir()
	if err := os.WriteFile(filepath.Join(elsewhere, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{
		"out":       elsewhere,
		"out.txt":   filepath.Join(elsewhere, "a.txt"),
		"alias.txt": "a.txt",
	} {
		if err := os.Symlink(target, filepath.Join(c.root, name)); err != nil {
			t.Skipf("no symlinks here: %v", err)
		}
	}
	for _, path := range []string{"out/a.txt", "out/new.txt", "out.txt", "alias.txt"} {
		c.setPatch(patchFor(path))
		c.refused("patch-unsafe", "symlink")
	}
}

func TestPlanPatchRefusesShapes(t *testing.T) {
	c := newCheckout(t, map[string]string{"a.txt": "one\n"}, map[string]string{"a.txt": "two\n"})
	good := patchFor("a.txt")
	for name, tc := range map[string]struct{ patch, code, message string }{
		"a rename": {
			"diff --git a/a.txt b/b.txt\nsimilarity index 100%\nrename from a.txt\nrename to b.txt\n",
			"patch-unsafe", "renames",
		},
		"a mode change": {
			"diff --git a/a.txt b/a.txt\nold mode 100644\nnew mode 100755\n",
			"patch-unsafe", "old mode",
		},
		"a new executable": {
			"diff --git a/x b/x\nnew file mode 100755\nindex 0000000..1111111\n",
			"patch-unsafe", "100755",
		},
		"a new symlink": {
			"diff --git a/x b/x\nnew file mode 120000\nindex 0000000..1111111\n",
			"patch-unsafe", "120000",
		},
		"a submodule": {strings.Replace(good, " 100644\n", " 160000\n", 1), "patch-unsafe", "not a regular file"},
		"a binary": {
			"diff --git a/a.txt b/a.txt\nindex 5626abf..f719efd 100644\nBinary files a/a.txt and b/a.txt differ\n",
			"patch-unsafe", "Binary",
		},
		"no prefixes": {
			strings.Replace(good, "diff --git a/a.txt b/a.txt", "diff --git x/a.txt y/a.txt", 1),
			"patch-unsafe", "prefixes",
		},
		"another file's labels": {
			strings.Replace(good, "+++ b/a.txt", "+++ b/.git/config", 1),
			"patch-unsafe", "two different files",
		},
		"no base": {
			strings.Replace(good, "index 5626abf0f72e58d7a153368ba57db4c673c0e171..f719efd430d52bcfc8566a43b2eb655688d38871 100644\n", "", 1),
			"patch-unsafe", "no base",
		},
		"a file twice":      {good + good, "patch-unsafe", "twice"},
		"a doctored hunk":   {strings.Replace(good, "+two\n", "+rm -rf\n", 1), "corrupt-store", "do not produce"},
		"a wrong hunk line": {strings.Replace(good, "@@ -1 +1 @@", "@@ -3 +3 @@", 1), "corrupt-store", "do not produce"},
		"a short hunk":      {strings.Replace(good, "@@ -1 +1 @@", "@@ -1,2 +1,2 @@", 1), "corrupt-store", "malformed"},
		"not a diff":        {"hello\n", "corrupt-store", "not a git diff"},
	} {
		t.Run(name, func(t *testing.T) {
			c.t = t
			c.setPatch(tc.patch)
			c.refused(tc.code, tc.message)
		})
	}
}

func TestPlanPatchNeedsAPatchAndACheckout(t *testing.T) {
	c := newCheckout(t, map[string]string{"a.txt": "one\n"}, map[string]string{"a.txt": "two\n"})
	if err := os.Remove(filepath.Join(c.bundle, "fix.patch")); err != nil {
		t.Fatal(err)
	}
	c.refused("missing-fix-patch", "fix pass")

	c.setPatch(patchFor("a.txt"))
	plain := t.TempDir()
	if _, ref := fixcore.PlanPatch(plain, c.bundle, noBuffers); ref == nil || ref.Code != "not-a-repo" {
		t.Fatalf("a folder that is no checkout: %+v", ref)
	}
}

func TestPatchPaths(t *testing.T) {
	c := newCheckout(t, map[string]string{"a.txt": "one\n", "b.txt": "b\n"},
		map[string]string{"a.txt": "two\n", "b.txt": "B\n"})
	paths, ref := fixcore.PatchPaths(c.bundle)
	if ref != nil || !slices.Equal(paths, []string{"a.txt", "b.txt"}) {
		t.Fatalf("PatchPaths = %v, %v", paths, ref)
	}
}

// TestPlanPatchRefusesRebuiltNonText covers a result git still diffs as text
// that an editor cannot hold byte for byte: only the side verdict rebuilds from
// the hunks carries it, in either direction.
func TestPlanPatchRefusesRebuiltNonText(t *testing.T) {
	// git calls a file binary only for a NUL in its first 8000 bytes.
	long := strings.Repeat("a line of text\n", 600)
	for name, tc := range map[string]struct{ base, changed string }{
		"invalid UTF-8 after":  {"one\n", "two\xff\n"},
		"invalid UTF-8 before": {"one\xff\n", "two\n"},
		"a NUL after":          {long + "one\n", long + "two\x00\n"},
		"a NUL before":         {long + "one\x00\n", long + "two\n"},
	} {
		t.Run(name, func(t *testing.T) {
			c := newCheckout(t, map[string]string{"a.txt": tc.base}, map[string]string{"a.txt": tc.changed})
			c.refused("patch-unsafe", "is not UTF-8 text")
			// The same patch over the changed tree rebuilds the other side.
			c.write("a.txt", tc.changed)
			c.refused("patch-unsafe", "is not UTF-8 text")
		})
	}
}

// TestPlanPatchRefusesACreatedByteOrderMark pins that a create cannot carry a
// mark: the editor would write the text without one. A modification and a
// delete of a marked file still plan.
func TestPlanPatchRefusesACreatedByteOrderMark(t *testing.T) {
	c := newCheckout(t, map[string]string{"keep.txt": "k\n"}, map[string]string{"new.txt": "\ufeffhello\n"})
	c.refused("patch-unsafe", "starts new file \"new.txt\" with a byte order mark")

	gone := newCheckout(t, map[string]string{"old.txt": "\ufeffbye\n"}, map[string]string{"old.txt": ""})
	wantRows(t, gone.plan(noBuffers), "old.txt|delete|ready||bye\n|")
}
