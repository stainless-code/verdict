package contenttree_test

import (
	"cmp"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stainless-code/verdict/internal/contenttree"
	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/testenv"
)

// converted is a file of each kind that git stores in another form, or might.
var converted = map[string]struct{ attributes, autocrlf, body, want string }{
	"ident":    {attributes: "*.x ident\n", body: "a $Id$ line\n", want: "a $Id: "},
	"encoding": {attributes: "*.x working-tree-encoding=UTF-16LE\n", body: "a\x00\n\x00", want: "a\x00\n\x00"},
	"eol":      {attributes: "*.x text eol=crlf\n", body: "a\r\n", want: "a\n"},
	"autocrlf": {autocrlf: "true", body: "a\r\n", want: "a\n"},
	"filter":   {attributes: "*.x filter=f\n", body: "a\r\n", want: "a\r\n"},
}

func convertedRepo(t *testing.T, kind string) (string, contenttree.Git) {
	t.Helper()
	root, g := repo(t)
	c := converted[kind]
	g.Env = testenv.GitSetting(testenv.Base(nil), "core.autocrlf", cmp.Or(c.autocrlf, "false"))
	write(t, root, ".gitattributes", c.attributes)
	// Under autocrlf git keeps the CRLF of a file whose commit has them.
	write(t, root, "d/e/a.x", strings.ReplaceAll(c.body, "\r\n", "\n"))
	git(t, root, "add", "-A")
	git(t, root, "commit", "-qm", kind)
	write(t, root, "d/e/a.x", c.body)
	git(t, root, "config", "filter.f.clean", "echo a filter program of the repository ran; false")
	git(t, root, "config", "filter.f.required", "true")
	return root, g
}

// swaps replace a file, or a folder above it, with a link to something of the
// same name and size that is not in the checkout.
func swaps(t *testing.T, root, kind string) map[string]func() {
	t.Helper()
	target := t.TempDir()
	body := []byte(outside + "\r\n")
	copy(body, converted[kind].body)
	write(t, target, "e/a.x", string(body))
	link := func(name, to string) func() {
		return func() {
			at := filepath.Join(root, filepath.FromSlash(name))
			if err := os.Rename(at, at+".was"); err != nil {
				t.Error(err)
			}
			if err := os.Symlink(to, at); err != nil {
				t.Skipf("no symlink here: %v", err)
			}
		}
	}
	return map[string]func(){
		"file": link("d/e/a.x", filepath.Join(target, "e", "a.x")), "folder": link("d/e", filepath.Join(target, "e")),
		"folder above": link("d", target),
	}
}

func TestCopyRefusesAFileForGitThatBecomesALink(t *testing.T) {
	t.Parallel()
	eachSwap(t, func(t *testing.T, kind, what string) {
		t.Helper()
		root, g := convertedRepo(t, kind)
		dest := copyDest(t)
		if _, err := g.Copy(t.Context(), dest, onceLooked(swaps(t, root, kind)[what])); err == nil {
			t.Errorf("the copy went on: %q", filesIn(t, dest))
		}
		requireOnlyTracked(t, dest)
	})
}

func eachSwap(t *testing.T, check func(t *testing.T, kind, what string)) {
	t.Helper()
	for kind := range converted {
		for _, what := range []string{"file", "folder", "folder above"} {
			t.Run(kind+"/"+what, func(t *testing.T) {
				t.Parallel()
				check(t, kind, what)
			})
		}
	}
}

// beforeGit runs once, just before git is started to read files.
type beforeGit struct {
	do func()
	coreexec.Runner
}

func (b beforeGit) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	reads := slices.Contains(cmd.Argv, "update-index") && !slices.Contains(cmd.Argv, "--index-info") ||
		slices.Contains(cmd.Argv, "hash-object") || slices.Contains(cmd.Argv, "checkout-index")
	if reads {
		b.do()
	}
	return b.Runner.Run(ctx, cmd)
}

// What git is given to read was read and checked before, so it does not matter
// any more what the checkout has under that name.
func TestGitNeverReadsTheCheckoutForACopy(t *testing.T) {
	t.Parallel()
	eachSwap(t, func(t *testing.T, kind, what string) {
		t.Helper()
		root, g := convertedRepo(t, kind)
		dest, started := copyDest(t), false
		swap := sync.OnceFunc(swaps(t, root, kind)[what])
		g.Cmdr = beforeGit{do: func() { started = true; swap() }}
		if _, err := g.Copy(t.Context(), dest, all); err != nil {
			t.Fatal(err)
		}
		if got, want := filesIn(t, dest)["d/e/a.x"], converted[kind].want; !started || !strings.HasPrefix(got, want) {
			t.Errorf("git started = %t, the copy holds %q, want %q", started, got, want)
		}
		requireOnlyTracked(t, dest)
	})
}

// Attributes that nobody tracks count for git too, and are nothing to copy.
func TestCopyLendsGitTheAttributesOfTheCheckout(t *testing.T) {
	t.Parallel()
	root, g := repo(t)
	for _, name := range []string{"plain/a.x", "text/a.x", "text/deep/a.x"} {
		write(t, root, name, "a\r\n")
	}
	git(t, root, "add", "-A")
	git(t, root, "commit", "-qm", "crlf")
	write(t, root, "text/.gitattributes", "*.x text\n")
	write(t, root, "text/deep/.gitattributes", "*.x -text\n")
	dest := copyDest(t)
	if _, err := g.Copy(t.Context(), dest, all); err != nil {
		t.Fatal(err)
	}
	got := filesIn(t, dest)
	if got["plain/a.x"] != "a\r\n" || got["text/a.x"] != "a\n" || got["text/deep/a.x"] != "a\r\n" || len(got) != 5 {
		t.Errorf("the copy holds %q", got)
	}
}
