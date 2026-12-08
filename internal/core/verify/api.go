package verifycore

import "github.com/stainless-code/verdict/internal/core"

// ExpectedCheck is the patch.json check a surface read for one finding.
type ExpectedCheck struct {
	// Finding is the finding's full sig.
	Finding string
	// Command is the verifyCmd read for it, empty when none was.
	Command string
	// Named is whether that patch.json named its finding (findingSig or
	// sig). A check read as named never runs once the name is gone: its
	// receipt would carry no sig and could back another finding.
	Named bool
}

// Request is the verify service invocation: the read runtime and
// positionals, the raw --timeout value (so bad-timeout stays a typed
// refusal at exit 1), the ordered process-environ snapshot the child
// inherits (order preserved like [os.Environ]), and whether --json mode
// defaults NO_COLOR on for the child. Commander arrives via the runtime;
// tests inject a scripted one, the adapter installs the production
// watchdog.
type Request struct { //nolint:govet // field grouping documents the request surface
	core.ReadRequest
	TimeoutRaw string
	Environ    []string
	JSONMode   bool
	Warnings   []string
	// Group selects deep group-validation mode: the stable PlanGroup.ID
	// whose validation this run records, with Command the explicit
	// operator-supplied command to execute. Both are required together;
	// neither keeps the ordinary patch.json verify path, which never reads
	// these fields.
	Group   string
	Command string
	// Expect, when set, binds the patch.json path to the check a caller
	// already accepted for one finding: patch.json replaced since then
	// refuses no-verify-cmd before anything runs. It is the calling surface's
	// own gate, never an argument, so no tool schema carries it.
	Expect *ExpectedCheck `json:"-"`
	// Sandbox wraps the executed command in the host's enforced sandbox:
	// bwrap on Linux (no network, empty credential dirs, a writable reviewed
	// root, a private /tmp) and sandbox-exec on macOS (no network, no Mach
	// services, writes only to the reviewed root and a private TMPDIR, denied
	// credential paths and shared host temp roots). A host that cannot
	// enforce it, or a reviewed root whose shape it cannot protect, refuses
	// sandbox-unavailable instead of running unwrapped; it never falls back
	// to the network-only opt-in. The Linux shapes: no .git; a symlinked
	// .git; a .git that is neither a directory nor a gitdir: file; a gitdir or
	// commondir that does not resolve to an existing directory; a gitdir that
	// is the root itself; a pointer file that is not regular, unreadable, or
	// over its cap; and a pointer whose walk (git's own, `..` included) passes
	// through a symlink or a missing component inside the root.
	Sandbox bool
	// SandboxNetworkOnly is the explicit Linux fallback for hosts without
	// bubblewrap: a user and network namespace from unshare, and nothing else.
	// It provides no mount, filesystem, or PID isolation — credential paths,
	// /tmp, the host /proc, and filesystem unix sockets stay reachable — and
	// every run says so in its warnings and records sandboxMechanism
	// "unshare-net" without `sandboxed`. It refuses sandbox-unavailable on
	// every other host and is mutually exclusive with Sandbox (bad-flags).
	SandboxNetworkOnly bool
	// accountHome replaces the passwd-database lookup of the home the sandbox
	// also hides the credential table under. It is unexported on purpose: no
	// adapter (CLI, MCP, serve, the Go facade) can point it elsewhere, and
	// only tests pin it through SetAccountHomeForTest.
	accountHome string
	// afterShares runs once the shares are checked and held, before the
	// snapshot is made: the window a swap in the checkout would use. Only
	// tests set it.
	afterShares func()
	// EnvAllowlist explicitly permits additional child environment variable
	// names (even if secret-named) on top of the default allowlist and any
	// base-snapshotted .verdict/verify-env entries.
	EnvAllowlist []string
	// Rerun replays the commands verify-history.json recorded, each only on
	// the content it ran on and under a posture no broader than its own. It
	// takes neither Group nor Command.
	Rerun bool
	// replay is the recorded run this request repeats; only [rerun] sets it.
	replay *core.VerifyRun
}

// Response carries the verify outcome: the envelope data, warnings,
// the next step, and the recorded patch fields. Human lines stream live
// through the runtime progress observer (they interleave with warnings on
// the diagnostic stream), so the response carries no rendered lines.
type Response struct { //nolint:govet // field grouping documents the response surface
	Repo     string
	Pr       string
	At       string
	Data     *core.VerifyData
	Warnings []string
	Next     string
	Exit     int
	TimedOut bool
	Tail     string
	PatchDir string
	// stale and differs carry a replay's per-check facts to its row.
	stale   string
	differs []string
}
