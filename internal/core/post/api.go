package postcore

import "github.com/stainless-code/verdict/internal/core"

// Flags carries the resolved post options.
type Flags struct {
	Approve     string `enum:"true|false"`
	MinSeverity string `enum:"critical|important|informational|off"`
	ReviewFile  string
	// Summary opts into one PR-level summary comment (comment) or disables it (off).
	Summary        string `enum:"off|comment"`
	RequestChanges bool
	Bind           bool
	Force          bool
	DryRun         bool
	// RequireCoverage refuses an absent or partial diff-coverage
	// attestation; --force never bypasses it.
	RequireCoverage bool
	// AllowSecretValues publishes a review whose text carries a secret-shaped value.
	AllowSecretValues bool
	Provenance        bool
}

// Request is the post service invocation.
type Request struct { //nolint:govet // field grouping documents the request surface
	core.ReadRequest
	Flags Flags
	// RequireRigor names the per-tier evidence floors this invocation demands
	// (`critical=walked`).
	RequireRigor []string
	Effective    core.Effective
	JSONMode     bool
	Warnings     []string
	// PinnedContentHash is the digest of the exact payloads a previewed review
	// would hand the host; a real post that digests differently refuses
	// post-content-changed. Empty pins nothing.
	PinnedContentHash string
	// NoPersist runs the dry-run without writing any bundle or store state.
	NoPersist bool
}

// Response carries the post outcome.
type Response struct { //nolint:govet // field grouping documents the response surface
	Repo     string
	Pr       string
	At       string
	Data     *core.PostData
	Warnings []string
	Next     string
}
