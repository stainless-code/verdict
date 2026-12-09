package core

import "slices"

// HostCapabilities declares what verdict can do through one code host's own
// CLI or API. It is the single source for the fetch envelope's
// data.capabilities object and for the gates that depend on a host feature, so
// an agent learns which hosts take a review before writing one instead of by
// refusal.
//
// A capability that reads true has code behind it and a test that fails when
// it flips: post is the submit path, inline_anchors is the merge's inline- or
// body-only partition, approve is the host's own approval write,
// request_changes is the review event a host accepts, and thread_resolution
// is the host's own resolve call. A host with no documented resolve endpoint
// reads false and its reason says why.
type HostCapabilities struct {
	Provider         string
	Fetch            bool
	Post             bool
	InlineAnchors    bool
	Approve          bool
	RequestChanges   bool
	ThreadResolution bool
	// ThreadReply is drain's host reply call. It is internal to post mode in
	// v1, so it is not published in data.capabilities and adds no fetch golden.
	ThreadReply bool
	// Ready and PRWait say the host has live reads behind `ready` and
	// `pr-wait`. They are internal like ThreadReply, not published in
	// data.capabilities. This row is the one source for the advertised
	// providers of both verbs (CLI help, MCP schema, refusals); a test pins the
	// implementations to it, so a host cannot be advertised before it is built.
	Ready  bool
	PRWait bool
	// Calibrate says the host has the reads behind calibrate's live join, and
	// Reactions that it also reads the reactions --reactions proposes from.
	// Internal like Ready and PRWait; a test pins the implementations to them.
	Calibrate bool
	Reactions bool
	// NoReactionsAPI marks a host that publishes no reactions at all, so
	// Reactions can never read true there.
	NoReactionsAPI bool
	// BranchLookup says the host CLI can list the open pull request whose head
	// is a branch (`gh pr list --head`, `glab mr list --source-branch`), which
	// target inference asks only for verbs that already talk to the host.
	// Internal like Ready and PRWait; a test pins the lookup argv to it.
	BranchLookup bool
	// ReviewVerdicts is the compatibility sum of Approve and RequestChanges.
	// CapabilitiesFor derives it, so no table row can claim a verdict pair it
	// does not carry; new readers branch on the two split flags instead.
	ReviewVerdicts bool
}

// Capability names as published in data.capabilities, in wire order. The
// reason map keys these same names, and a receipt that names a withheld
// capability uses them too, so one vocabulary spans every surface that
// reports what a host can do. Exported because the post service records them
// in post.json instead of spelling the strings a second time.
const (
	CapabilityFetch            = "fetch"
	CapabilityPost             = "post"
	CapabilityInlineAnchors    = "inline_anchors"
	CapabilityApprove          = "approve"
	CapabilityRequestChanges   = "request_changes"
	CapabilityThreadResolution = "thread_resolution"
	// CapabilityThreadReply names the internal capability drain's reply gate.
	CapabilityThreadReply = "thread_reply"
)

// capabilityTotal is how many capability names the table publishes. Unsupported
// sizes its gap slice with it so appending every gap never reallocates, and a
// new capability name extends this count in the same edit.
const capabilityTotal = 5

// Capability reasons are machine-readable codes, not prose: an agent branches
// on the exact string, and docs/manual.md § Providers maps each code to the
// operator sentence. Codes are stable; a new gap adds a code.
const (
	// reasonUnknownHost is the whole row of a provider verdict has never heard
	// of: every host verdict knows how to read reads.
	reasonUnknownHost = "unknown-host"
	// reasonFetchOnly names a host with no submit path at all.
	reasonFetchOnly = "fetch-only"
	// reasonNoApproveVerdict names a host that posts without an approval write.
	reasonNoApproveVerdict = "no-approve-verdict"
	// reasonNoChangesEvent names a host with no request-changes review event;
	// the submit path posts the findings and summary note and says so.
	reasonNoChangesEvent = "no-request-changes-event"
	// reasonNoInlineAnchors names a host that takes a body but no anchored
	// comment.
	reasonNoInlineAnchors = "no-inline-anchors"
	// reasonNoResolveMutation names a host verdict cannot close threads on:
	// it has no documented resolve endpoint, so resolution stays a manual
	// host/CLI step there.
	reasonNoResolveMutation = "no-resolve-mutation"
	reasonNoThreadReply     = "no-thread-reply"
	reasonNoReactionsAPI    = "no-reactions-api"
)

// CapabilityGap is one absent capability and the code that says why.
type CapabilityGap struct {
	Capability string
	Reason     string
}

// hostCapabilities lists every supported host. Reading threads is part of
// fetch, so fetch is true everywhere; posting — and with it inline anchors —
// lands on GitHub (one atomic review), GitLab (one discussion per finding, then
// the summary note, then the approval last), Forgejo (one atomic review
// over its REST API, because it ships no CLI), Bitbucket Cloud (one
// comment per finding, the summary comment, then the approval last, over
// its REST API for the same reason), and Azure DevOps (one anchored thread per
// finding, then the general thread carrying the body, over `az rest`).
// GitHub and Forgejo carry both binding verdicts; GitLab and Bitbucket carry
// the approval only, because they have no request-changes review event, so
// request_changes reads false there and the submit path posts the findings plus
// a warning instead of inventing a verdict the host cannot record. Azure posts
// neither: it records a verdict as a reviewer vote keyed by an identity verdict
// does not resolve, so approve and request_changes both read false and the
// submit path comments instead. review_verdicts is derived from that pair by
// CapabilitiesFor, never declared here. Thread resolution reads true on GitHub
// (resolveReviewThread), GitLab (the discussion resolved flag), Bitbucket
// (the comment resolve call) and Azure (the thread status set to fixed);
// Forgejo has no wired resolve endpoint, so it reads false there and on every
// fetch-only host.
var hostCapabilities = map[string]HostCapabilities{
	providerGitHub: {
		Provider: providerGitHub, Fetch: true, Post: true,
		InlineAnchors: true, Approve: true, RequestChanges: true,
		ThreadResolution: true, ThreadReply: true, Ready: true, PRWait: true, BranchLookup: true,
		Calibrate: true, Reactions: true,
	},
	providerGitLab: {
		Provider: providerGitLab, Fetch: true, Post: true, InlineAnchors: true,
		Approve: true, ThreadResolution: true, ThreadReply: true, Ready: true, PRWait: true, BranchLookup: true,
		Calibrate: true, Reactions: true,
	},
	providerGitCafe: {Provider: providerGitCafe, Fetch: true},
	providerForgejo: {
		Provider: providerForgejo, Fetch: true, Post: true,
		InlineAnchors: true, Approve: true, RequestChanges: true,
		ThreadReply: true, Ready: true, PRWait: true, Calibrate: true, Reactions: true,
	},
	providerBitbucket: {
		Provider: providerBitbucket, Fetch: true, Post: true, InlineAnchors: true,
		Approve: true, ThreadResolution: true, ThreadReply: true, Ready: true, PRWait: true,
		Calibrate: true, NoReactionsAPI: true,
	},
	providerAzure: {
		Provider: providerAzure, Fetch: true, Post: true, InlineAnchors: true,
		ThreadResolution: true, ThreadReply: true, Ready: true, PRWait: true, Calibrate: true, Reactions: true,
	},
}

// CapabilitiesFor returns the declared capabilities for provider. Unknown
// providers read as fetch-less so a caller never advertises a host it cannot
// read. The returned value carries the derived verdict sum, so a caller never
// has to recompute or trust a declared one.
func CapabilitiesFor(provider string) HostCapabilities {
	caps, ok := hostCapabilities[provider]
	if !ok {
		caps = HostCapabilities{Provider: provider}
	}
	caps.ReviewVerdicts = caps.Approve && caps.RequestChanges
	return caps
}

// ReadyProviders lists the hosts `ready` has live reads for, sorted.
func ReadyProviders() []string {
	return providersWith(func(c HostCapabilities) bool { return c.Ready })
}

// PRWaitProviders lists the hosts `pr-wait` has live reads for, sorted. Every
// surface that advertises the verb's providers reads this list.
func PRWaitProviders() []string {
	return providersWith(func(c HostCapabilities) bool { return c.PRWait })
}

// CalibrateProviders lists the hosts calibrate can join live, sorted.
func CalibrateProviders() []string {
	return providersWith(func(c HostCapabilities) bool { return c.Calibrate })
}

// BranchLookupProviders lists the hosts whose CLI can name the open pull
// request for a branch, sorted.
func BranchLookupProviders() []string {
	return providersWith(func(c HostCapabilities) bool { return c.BranchLookup })
}

func providersWith(has func(HostCapabilities) bool) []string {
	names := make([]string, 0, len(hostCapabilities))
	for name, caps := range hostCapabilities {
		if has(caps) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// Unsupported lists every absent capability with its reason, in capability
// order. Reasons are derived from the flags, never stored beside them, so a
// capability that flips on loses its reason instead of keeping a stale one.
func (c HostCapabilities) Unsupported() []CapabilityGap {
	if !c.Fetch {
		// Only an unregistered provider is fetch-less, so one cause explains
		// the whole row.
		return []CapabilityGap{
			{Capability: CapabilityFetch, Reason: reasonUnknownHost},
			{Capability: CapabilityPost, Reason: reasonUnknownHost},
			{Capability: CapabilityInlineAnchors, Reason: reasonUnknownHost},
			{Capability: CapabilityApprove, Reason: reasonUnknownHost},
			{Capability: CapabilityRequestChanges, Reason: reasonUnknownHost},
			{Capability: CapabilityThreadResolution, Reason: reasonUnknownHost},
		}
	}
	gaps := make([]CapabilityGap, 0, capabilityTotal)
	if !c.Post {
		gaps = append(gaps, CapabilityGap{Capability: CapabilityPost, Reason: reasonFetchOnly})
	}
	if !c.InlineAnchors {
		gaps = append(gaps, CapabilityGap{Capability: CapabilityInlineAnchors, Reason: c.submitReason(reasonNoInlineAnchors)})
	}
	if !c.Approve {
		gaps = append(gaps, CapabilityGap{Capability: CapabilityApprove, Reason: c.submitReason(reasonNoApproveVerdict)})
	}
	if !c.RequestChanges {
		gaps = append(gaps, CapabilityGap{Capability: CapabilityRequestChanges, Reason: c.submitReason(reasonNoChangesEvent)})
	}
	if !c.ThreadResolution {
		gaps = append(gaps, CapabilityGap{Capability: CapabilityThreadResolution, Reason: reasonNoResolveMutation})
	}
	return gaps
}

// ReasonFor returns the published code for one absent capability, or "" when
// the host carries it. A caller that has to record why a write was withheld
// reads this instead of re-deriving a code from a flag, so the receipt and the
// envelope cannot disagree about the cause.
func (c HostCapabilities) ReasonFor(capability string) string {
	for _, gap := range c.Unsupported() {
		if gap.Capability == capability {
			return gap.Reason
		}
	}
	return ""
}

// ThreadReplyReason returns the published cause for a host with no reply
// call: a host with no submit path says so, and a posting host names the gap.
func (c HostCapabilities) ThreadReplyReason() string {
	if c.ThreadReply {
		return ""
	}
	if !c.Post {
		return c.submitReason(reasonNoThreadReply)
	}
	return reasonNoThreadReply
}

// ReactionsReason returns the published cause for a host that has no
// reactions to read, or "" where the gap is only that verdict does not read
// them.
func (c HostCapabilities) ReactionsReason() string {
	if c.NoReactionsAPI {
		return reasonNoReactionsAPI
	}
	return ""
}

// submitReason names why one submit-side capability is absent: the host has no
// submit path at all, or it posts without that one write.
func (c HostCapabilities) submitReason(without string) string {
	if !c.Post {
		return reasonFetchOnly
	}
	return without
}
