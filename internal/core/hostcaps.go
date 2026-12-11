package core

import "slices"

// HostCapabilities declares what verdict can do through one code host's own
// CLI or API.
type HostCapabilities struct {
	Provider         string
	Fetch            bool
	Post             bool
	InlineAnchors    bool
	Approve          bool
	RequestChanges   bool
	ThreadResolution bool
	ThreadReply      bool
	Ready            bool
	PRWait           bool
	Calibrate        bool
	Reactions        bool
	NoReactionsAPI   bool
	BranchLookup     bool
	ReviewVerdicts   bool
}

// Capability names as published in data.capabilities, in wire order.
const (
	CapabilityFetch            = "fetch"
	CapabilityPost             = "post"
	CapabilityInlineAnchors    = "inline_anchors"
	CapabilityApprove          = "approve"
	CapabilityRequestChanges   = "request_changes"
	CapabilityThreadResolution = "thread_resolution"
	CapabilityThreadReply      = "thread_reply"
)

const capabilityTotal = 5

const (
	reasonUnknownHost       = "unknown-host"
	reasonFetchOnly         = "fetch-only"
	reasonNoApproveVerdict  = "no-approve-verdict"
	reasonNoChangesEvent    = "no-request-changes-event"
	reasonNoInlineAnchors   = "no-inline-anchors"
	reasonNoResolveMutation = "no-resolve-mutation"
	reasonNoThreadReply     = "no-thread-reply"
	reasonNoReactionsAPI    = "no-reactions-api"
)

// CapabilityGap is one absent capability and the code that says why.
type CapabilityGap struct {
	Capability string
	Reason     string
}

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
// providers read as fetch-less.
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

// PRWaitProviders lists the hosts `pr-wait` has live reads for, sorted.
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
// order.
func (c HostCapabilities) Unsupported() []CapabilityGap {
	if !c.Fetch {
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
// the host carries it.
func (c HostCapabilities) ReasonFor(capability string) string {
	for _, gap := range c.Unsupported() {
		if gap.Capability == capability {
			return gap.Reason
		}
	}
	return ""
}

// ThreadReplyReason returns the published cause for a host with no reply
// call.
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
// reactions to read.
func (c HostCapabilities) ReactionsReason() string {
	if c.NoReactionsAPI {
		return reasonNoReactionsAPI
	}
	return ""
}

func (c HostCapabilities) submitReason(without string) string {
	if !c.Post {
		return reasonFetchOnly
	}
	return without
}
