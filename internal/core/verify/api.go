package verifycore

import "github.com/stainless-code/verdict/internal/core"

// ExpectedCheck is the patch.json check a surface read for one finding.
type ExpectedCheck struct {
	Finding string
	Command string
	Named   bool
}

// Request is the verify service invocation.
type Request struct { //nolint:govet // field grouping documents the request surface
	core.ReadRequest
	TimeoutRaw string
	Environ    []string
	JSONMode   bool
	Warnings   []string
	Group      string
	Command    string
	Expect     *ExpectedCheck `json:"-"`
	// Sandbox runs the command in the host's enforced sandbox and refuses sandbox-unavailable instead of running unwrapped.
	Sandbox bool
	// SandboxNetworkOnly is the Linux unshare-net fallback: network isolation only, mutually exclusive with Sandbox.
	SandboxNetworkOnly bool
	accountHome        string
	afterShares        func()
	// EnvAllowlist permits additional child environment variable names beyond the default allowlist.
	EnvAllowlist []string
	// Rerun replays the commands verify-history.json recorded.
	Rerun  bool
	replay *core.VerifyRun
}

// Response carries the verify outcome.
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
	stale    string
	differs  []string
}
