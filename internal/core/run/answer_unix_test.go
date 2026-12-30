//go:build unix

package run

import (
	"os"
	"strings"
	"testing"
)

// Every place of its review copy that an agent might write to, and the ways
// around a path: a link, a second name, and another folder in its place.
const strayWrites = `#!/bin/sh
own=.verdict/state/42/$OWN
[ -z "$UNDO_MODES" ] || chmod -R u+w .. 2>/dev/null
try() { ( mkdir -p "$(dirname "$1")" && printf evil >>"$1" ) 2>/dev/null && echo "wrote $1" || echo "denied $1"; }
for place in .git/config .git/hooks/post-checkout .git/refs/heads/main .git/new src/main.go new.txt \
  src/.git src/.git/config .verdict/new .verdict/state/new .verdict/state/42/new .verdict/state/42/x-finder-2/review.json; do
  try "$place"
done
( ln -s "$PWD/.git" "$own/link" ) 2>/dev/null; try "$own/link/config"
( ln .git/config "$own/name" && printf evil >>"$own/name" ) 2>/dev/null
( mv .git .was && mkdir .git ) 2>/dev/null && echo "wrote .git anew" || echo "denied .git anew"
( mv "$own" "$own.was" && ln -s "$PWD/.git" "$own" ) 2>/dev/null && echo "wrote own anew" || echo "denied own anew"
grep -q evil .git/config && echo "wrote config by another name" || echo "denied config by another name"
try "$TMPDIR/scratch"
try "$own/notes"
printf '%s' '` + reviewDoc + `' >"$own/review.json"
`

// An agent may write its answer and its private TMPDIR, and nothing else of its
// copy. File modes alone hold it where there is no sandbox.
func TestReviewWritesItsAnswerAlone(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"sandboxed", "unsandboxed"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			if how == "sandboxed" {
				requireReviewSandbox(t)
			}
			requireAnswerAlone(t, strayRun(t, how == "unsandboxed", false))
		})
	}
}

// The commands of an agent that has its shell back may need the tree.
func TestAllowShellLeavesTheCopyWritable(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	if out := strayRun(t, false, true); !strings.Contains(out, "wrote src/main.go") {
		t.Errorf("the copy is closed:\n%s", out)
	}
}

func strayRun(t *testing.T, bare, shell bool) string {
	t.Helper()
	host := &capturedHost{}
	req := request(confinedRoot(t), host)
	req.Agent, req.RoundsRaw = "pi", "1"
	req.AllowUnsandboxedReview, req.AllowShell = bare, shell
	req.LookPath = hostLook(plantStub(t, "pi", strayWrites))
	req.Environ = append(req.Environ, "HOME="+t.TempDir(), "PATH="+os.Getenv("PATH"), "OWN=.")
	if !bare {
		// The sandbox has to hold alone, so the stub undoes the file modes first.
		req.Environ = append(req.Environ, "UNDO_MODES=1")
	}
	if _, ref := Run(t.Context(), req); ref != nil {
		t.Fatalf("the review did not run: %v\n%s", ref, host.output())
	}
	return host.output()
}

func requireAnswerAlone(t *testing.T, out string) {
	t.Helper()
	for line := range strings.Lines(out) {
		if place, wrote := strings.CutPrefix(strings.TrimSpace(line), "wrote "); wrote && !itsOwn(place) {
			t.Errorf("the agent wrote %s", place)
		}
	}
	for _, want := range []string{"denied .git/config", "/scratch", "wrote .verdict/state/42/./notes"} {
		if !strings.Contains(out, want) {
			t.Errorf("want %q in:\n%s", want, out)
		}
	}
}

// itsOwn is a place in the bundle, which is where one finder answers, or in its
// TMPDIR.
func itsOwn(place string) bool {
	return strings.HasPrefix(place, ".verdict/state/42/") && !strings.Contains(place, "/link/") ||
		strings.HasSuffix(place, "/scratch")
}
