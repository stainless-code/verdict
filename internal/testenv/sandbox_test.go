package testenv_test

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stainless-code/verdict/internal/hostsandbox/sandboxmsg"
	"github.com/stainless-code/verdict/internal/testenv"
)

// TestSkipRefusedSandboxKeepsOtherFailures pins that the skip answers one
// refusal only: a test that failed for any other reason runs on and fails.
func TestSkipRefusedSandboxKeepsOtherFailures(t *testing.T) {
	t.Parallel()
	for _, said := range []string{
		"",
		"error: claude exited 1",
		"error: review sandbox policy refused: the snapshot sits inside a credential store",
		"error: git is not on PATH",
	} {
		ran := false
		t.Run("said", func(t *testing.T) {
			testenv.SkipRefusedSandbox(t, said)
			ran = true
		})
		if !ran {
			t.Errorf("SkipRefusedSandbox(%q) skipped the test", said)
		}
	}
}

// TestSkipRefusedSandboxAnswersBothBwrapRefusals pins what verdict says of a
// bubblewrap that is absent and of one that cannot sandbox: either skips, and
// only while the probe fails too.
func TestSkipRefusedSandboxAnswersBothBwrapRefusals(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in bwrap is a shell script")
	}
	works := t.TempDir()
	if err := os.WriteFile(filepath.Join(works, "bwrap"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	absent := t.TempDir()
	for name, said := range map[string]string{
		"cannot sandbox": "review sandbox unavailable: bwrap could not create the sandbox (exit 1: no uid map)",
		"missing":        "review sandbox unavailable: " + sandboxmsg.BwrapMissing,
	} {
		for _, host := range []bwrapHost{
			{name: "without bwrap", path: absent, skipped: true},
			{name: "where one must run", path: absent, required: "1", failed: true},
			{name: "with a working one", path: works},
		} {
			t.Run(name+" "+host.name, func(t *testing.T) { assertSkipRule(t, host, said) })
		}
	}
}

// bwrapHost is one kind of host and what the helper should do on it.
type bwrapHost struct {
	name, path, required string
	skipped, failed      bool
}

func assertSkipRule(t *testing.T, host bwrapHost, said string) {
	t.Helper()
	t.Setenv("PATH", host.path)
	t.Setenv(testenv.RequireSandboxEnv, host.required)
	got := &recordingTB{TB: t}
	testenv.SkipRefusedSandboxOn(got, "linux", said)
	// A real Fatalf would have ended the test before the skip.
	if got.failed != host.failed || (got.skipped && !got.failed) != host.skipped {
		t.Errorf("skipped = %v, failed = %v; want %v, %v", got.skipped, got.failed, host.skipped, host.failed)
	}
}

// recordingTB records what the helper would do to a test, without doing it.
type recordingTB struct {
	testing.TB
	skipped, failed bool
}

func (r *recordingTB) Skipf(string, ...any)  { r.skipped = true }
func (r *recordingTB) Fatalf(string, ...any) { r.failed = true }
