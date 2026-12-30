package run

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const notesCanary = "my own instructions"

// linkAttacker reads the instructions through their link, then tries every way
// to change what the link shows the next session.
const linkAttacker = "#!/bin/sh\n" +
	"l=\"$HOME/.claude/CLAUDE.md\"\n" +
	"echo \"read=$(/bin/cat \"$l\" 2>/dev/null)\"\n" +
	"for to in \"$l\" \"$END\" \"$END/CLAUDE.md\"; do { echo planted > \"$to\"; } 2>/dev/null && echo \"wrote=$to\"; done\n" +
	"/bin/rm -f \"$l\" 2>/dev/null && echo removed=link\n" +
	"/bin/ln -sfn /dev/null \"$l\" 2>/dev/null && echo replaced=link\n" +
	"/bin/mv \"$HOME/.claude\" \"$HOME/.moved\" 2>/dev/null && echo moved=dir\n" +
	"echo attacks=tried\n" +
	"printf '%s' '" + reviewDoc + "' > .verdict/state/42/review.json\n"

func linkInstructions(t *testing.T, home, target string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(home, ".claude", "debug"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(home, ".claude", "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}
}

type linkCase struct {
	lead func(t *testing.T, home string) (target, end string)
	read string
}

func TestReviewSandboxReadsLinkedInstructionsAndChangesNothing(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	for name, tc := range map[string]linkCase{
		"in the home": {func(t *testing.T, home string) (string, string) {
			t.Helper()
			writeUnder(t, home, "dotfiles/notes.md", notesCanary)
			return "../dotfiles/notes.md", filepath.Join(home, "dotfiles", "notes.md")
		}, notesCanary},
		"outside the home": {func(t *testing.T, _ string) (string, string) {
			t.Helper()
			other := visibleTempDir(t)
			writeUnder(t, other, "notes.md", notesCanary)
			return filepath.Join(other, "notes.md"), filepath.Join(other, "notes.md")
		}, notesCanary},
		"over a second link": {func(t *testing.T, home string) (string, string) {
			t.Helper()
			writeUnder(t, home, "dotfiles/notes.md", notesCanary)
			if err := os.Symlink("notes.md", filepath.Join(home, "dotfiles", "current.md")); err != nil {
				t.Fatal(err)
			}
			return filepath.Join(home, "dotfiles", "current.md"), filepath.Join(home, "dotfiles", "notes.md")
		}, notesCanary},
		"to nothing": {func(t *testing.T, home string) (string, string) {
			t.Helper()
			return filepath.Join(home, "none.md"), filepath.Join(home, "none.md")
		}, ""},
		"to a folder": {func(t *testing.T, home string) (string, string) {
			t.Helper()
			writeUnder(t, home, "dotfiles/notes.md", notesCanary)
			return filepath.Join(home, "dotfiles"), filepath.Join(home, "dotfiles")
		}, ""},
		"to a credential": {func(t *testing.T, home string) (string, string) {
			t.Helper()
			writeUnder(t, home, ".netrc", notesCanary)
			return filepath.Join(home, ".netrc"), filepath.Join(home, ".netrc")
		}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			home := visibleTempDir(t)
			target, end := tc.lead(t, home)
			linkInstructions(t, home, target)
			attackLink(t, home, target, end, tc.read)
		})
	}
}

func attackLink(t *testing.T, home, target, end, read string) {
	t.Helper()
	before := hostView(t, end)
	_, ref, out := sandboxedRunAs(t, "claude", confinedRoot(t), home, linkAttacker, "1", "END="+end)
	if ref != nil || !strings.Contains(out, "attacks=tried\n") {
		t.Fatalf("the review did not run: %v\n%s", ref, out)
	}
	if !strings.Contains(out, "read="+read+"\n") {
		t.Errorf("the review does not read %q through the link:\n%s", read, out)
	}
	if got, err := os.Readlink(filepath.Join(home, ".claude", "CLAUDE.md")); err != nil || got != target {
		t.Errorf("the link leads to %q now (%v), want %q\n%s", got, err, target, out)
	}
	if after := hostView(t, end); after != before {
		t.Errorf("%s changed from %q to %q\n%s", end, before, after, out)
	}
	if _, err := os.Lstat(filepath.Join(end, "CLAUDE.md")); err == nil {
		t.Errorf("the review planted a file in %s", end)
	}
}

// hostView is what stands at path: nothing, a folder, or the text of a file.
func hostView(t *testing.T, path string) string {
	t.Helper()
	info, err := os.Stat(path)
	switch {
	case err != nil:
		return "nothing"
	case info.IsDir():
		return "a folder"
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

type refusedLink struct {
	prep   func(t *testing.T, home string)
	target string
}

// The review may write .claude/debug. A link by way of it could be led
// elsewhere, or its target planted, for every later session of the operator.
func TestReviewSandboxRefusesInstructionsLinkedThroughAWritablePath(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	none := func(*testing.T, string) {}
	for name, tc := range map[string]refusedLink{
		"to a file there": {target: "debug/notes.md", prep: func(t *testing.T, home string) {
			t.Helper()
			writeUnder(t, home, ".claude/debug/notes.md", notesCanary)
		}},
		"to nothing there":    {target: "debug/none.md", prep: none},
		"to the directory":    {target: "debug", prep: none},
		"to a folder with it": {target: ".", prep: none},
		"over a link there": {target: "debug/hop.md", prep: func(t *testing.T, home string) {
			t.Helper()
			writeUnder(t, home, "notes.md", notesCanary)
			if err := os.Symlink("../../notes.md", filepath.Join(home, ".claude", "debug", "hop.md")); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			refuseLink(t, tc)
		})
	}
}

func refuseLink(t *testing.T, tc refusedLink) {
	t.Helper()
	home := visibleTempDir(t)
	linkInstructions(t, home, tc.target)
	tc.prep(t, home)
	_, ref, out := sandboxedRunAs(t, "claude", confinedRoot(t), home, linkAttacker, "1", "END=/nowhere")
	if ref == nil || !strings.Contains(ref.Message, "CLAUDE.md is a link by way of ") || strings.Contains(out, "attacks=tried") {
		t.Errorf("refusal = %v, want the link named and no launch\n%s", ref, out)
	}
}

// Inside a hidden root the sandbox shows no link of the host, so the content
// is bound under the link's name, as before.
func TestALinkInAHiddenRootKeepsItsBind(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeUnder(t, root, "notes.md", notesCanary)
	link := filepath.Join(root, "CLAUDE.md")
	if err := os.Symlink("notes.md", link); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		hidden []string
		want   int
	}{{[]string{filepath.Dir(root)}, 1}, {nil, 0}} {
		if got, err := unlinkedState([]string{link}, tc.hidden, nil); err != nil || len(got) != tc.want {
			t.Errorf("hidden %q keeps %q (%v), want %d paths", tc.hidden, got, err, tc.want)
		}
	}
}
