//go:build unix

package run

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/cli"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/testkit"
)

// TestRunHintNamesOnlyRunsFlagsAndFiles holds run's `try:` lines against what
// run really has: every flag named is one it takes, in a combination it
// accepts, and launcher.json carries the tail where the line says it is.
func TestRunHintNamesOnlyRunsFlagsAndFiles(t *testing.T) {
	t.Run("agent-failed", checkRunFailedHint)
	t.Run("agent-failed with two finders", checkRunTwoFinderFailedHint)
	t.Run("no-review-artifact", checkRunNoArtifactHint)
	t.Run("repair-exhausted", checkRunRepairExhaustedHint)
}

// checkRunRepairExhaustedHint drives a review that repeats unchanged: only
// that stop earns the code, so no larger --rounds would answer it.
func checkRunRepairExhaustedHint(t *testing.T) {
	f := newFixture(t)
	f.plant(t, "write")
	src := filepath.Join(f.bin, "review-src.json")
	writeFile(t, src, `{"schema_version":"1"}`)
	t.Setenv("FAKE_REVIEW_SRC", src)
	_, _, diag := runVerb(t, f, "--agent", "claude")
	assertRunHint(t, diag, "byte-identical to round 1")
	if !strings.Contains(diag, "try: fix every error named in error.problems") {
		t.Errorf("not the repair-exhausted line:\n%s", diag)
	}
}

func checkRunFailedHint(t *testing.T) {
	f := newFixture(t)
	f.plant(t, "exit")
	t.Setenv("FAKE_EXIT", "1")
	_, _, diag := runVerb(t, f, "--agent", "claude")
	assertRunHint(t, diag, "claude exited 1", "--", "--agent", "launcher.json")
	assertRecordedTail(t, f.dir)
}

func checkRunTwoFinderFailedHint(t *testing.T) {
	f := twoFinderFixture(t, "exit")
	t.Setenv("FAKE_EXIT", "1")
	_, _, diag := runVerb(t, f, "--finders", "2", "--agent", "claude")
	assertRunHint(t, diag, "every finder failed", "--", "--agent", "launcher.json")
	if !strings.Contains(diag, "under x-finder-N/ when two finders ran") {
		t.Errorf("try: line does not say where two finders record the tail:\n%s", diag)
	}
	assertRecordedTail(t, filepath.Join(f.dir, "x-finder-1"))
	if tail := launcherRecord(t, f.dir)["output_tail"]; tail != nil {
		t.Errorf("the bundle's own launcher.json carries a tail %v; the hint need not name x-finder-N/", tail)
	}
}

// checkRunNoArtifactHint also renders the line's own flags: --print alone
// refuses a bundle that launches two finders.
func checkRunNoArtifactHint(t *testing.T) {
	f := twoFinderFixture(t, "silent")
	_, _, diag := runVerb(t, f, "--finders", "2", "--agent", "claude")
	assertRunHint(t, diag, "wrote no", "--agent", "--finders", "--print", "review.json")
	code, out, diag := runVerb(t, f, "--finders", "1", "--agent", "claude", "--print")
	if code != cli.ExitOK || !strings.Contains(out, "review.json") {
		t.Errorf("--print --finders 1 = %d, want the rendered command\nstdout: %s\nstderr: %s", code, out, diag)
	}
	if code, out, diag := runVerb(t, f, "--finders", "2", "--agent", "claude", "--print"); code == cli.ExitOK {
		t.Errorf("--print rendered two finders; the hint need not name --finders\nstdout: %s\nstderr: %s", out, diag)
	}
}

// twoFinderFixture is a bundle the default two-finder launch accepts.
func twoFinderFixture(t *testing.T, mode string) *fixture {
	t.Helper()
	f := newFixture(t)
	f.plant(t, mode)
	seedControls(t, f)
	writeFile(t, filepath.Join(f.dir, "PR.json"), `{"headRefOid":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`)
	writeFile(t, filepath.Join(f.dir, "procedure.md"), "authoritative procedure")
	return f
}

func assertRunHint(t *testing.T, diag, cause string, names ...string) {
	t.Helper()
	if !strings.Contains(diag, cause) {
		t.Fatalf("refusal does not name %q:\n%s", cause, diag)
	}
	if got := testkit.HintNames(diag); !slices.Equal(got, names) {
		t.Errorf("try: line names %q, want %q\n%s", got, names, diag)
	}
}

func assertRecordedTail(t *testing.T, dir string) {
	t.Helper()
	if tail := jq.StrOf(launcherRecord(t, dir)["output_tail"]); !strings.Contains(tail, "the model refused the request") {
		t.Errorf("%s/launcher.json tail = %q, want the agent's own words", dir, tail)
	}
}
