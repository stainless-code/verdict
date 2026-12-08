package testenv

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/hostsandbox/sandboxmsg"
)

// bwrapRefusal is what verdict says when an installed bubblewrap fails to build
// the review sandbox.
const bwrapRefusal = "bwrap could not create the sandbox"

// probeWait bounds the wait for the probe's output once it has ended.
const probeWait = 10 * time.Second

// BwrapProbe reports why this host's bubblewrap cannot create the namespaces a
// review sandbox needs, nil when it can. A host that restricts unprivileged
// user namespaces (Ubuntu 24.04's AppArmor default, a container without the
// privilege) fails here.
func BwrapProbe(ctx context.Context) error {
	probe := exec.CommandContext(ctx, "bwrap", "--ro-bind", "/", "/", "--dev", "/dev",
		"--proc", "/proc", "--unshare-pid", "--unshare-net", "true")
	probe.WaitDelay = probeWait
	if out, err := probe.CombinedOutput(); err != nil {
		return &probeError{output: strings.TrimSpace(string(out)), err: err}
	}
	return nil
}

type probeError struct {
	err    error
	output string
}

// Error implements error.
func (e *probeError) Error() string { return e.err.Error() + ": " + e.output }

// Unwrap returns the exec failure.
func (e *probeError) Unwrap() error { return e.err }

// SkipRefusedSandbox skips a fake-agent test whose launch verdict refused
// because this host cannot build the review sandbox; said is what verdict
// reported. It skips only when verdict named a bubblewrap it lacks or cannot
// use and [BwrapProbe] fails too, so a sandbox verdict builds wrongly on a
// working host still fails the test, as does any other refusal. Where
// [RequireSandboxEnv] is set it fails instead.
func SkipRefusedSandbox(tb testing.TB, said string) {
	tb.Helper()
	skipRefusedSandbox(tb, runtime.GOOS, said)
}

func skipRefusedSandbox(tb testing.TB, goos, said string) {
	tb.Helper()
	if goos != "linux" || !strings.Contains(said, bwrapRefusal) && !strings.Contains(said, sandboxmsg.BwrapMissing) {
		return
	}
	if err := BwrapProbe(tb.Context()); err != nil {
		SkipMechanismf(tb, "this host cannot build the review sandbox (restricted user namespaces?), "+
			"so verdict refuses the fake agent's launch: %v", err)
	}
}

// RequireSandboxEnv, set to any value, makes a test that needs a real OS
// mechanism fail where it would skip. CI sets it on the lane that proves its
// bubblewrap works, so a lost mechanism cannot pass as a skipped test.
const RequireSandboxEnv = "VERDICT_REQUIRE_SANDBOX"

// SkipMechanismf skips a test whose real mechanism this host lacks, and fails
// it where [RequireSandboxEnv] says there is no such host.
func SkipMechanismf(tb testing.TB, format string, args ...any) {
	tb.Helper()
	if os.Getenv(RequireSandboxEnv) != "" {
		tb.Fatalf(RequireSandboxEnv+" is set and the test cannot run: "+format, args...)
	}
	tb.Skipf(format, args...)
}
