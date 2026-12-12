package testenv_test

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stainless-code/verdict/internal/hostsandbox/sandboxmsg"
	"github.com/stainless-code/verdict/internal/testenv"
)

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
	if got.failed != host.failed || (got.skipped && !got.failed) != host.skipped {
		t.Errorf("skipped = %v, failed = %v; want %v, %v", got.skipped, got.failed, host.skipped, host.failed)
	}
}

type recordingTB struct {
	testing.TB
	skipped, failed bool
}

func (r *recordingTB) Skipf(string, ...any)  { r.skipped = true }
func (r *recordingTB) Fatalf(string, ...any) { r.failed = true }
