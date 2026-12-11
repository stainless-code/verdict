package fetchcore

import (
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
)

func capabilityWire(provider string) *jq.Obj {
	caps := core.CapabilitiesFor(provider)
	obj := jq.NewObj(
		keyProvider, caps.Provider,
		core.CapabilityFetch, caps.Fetch,
		core.CapabilityPost, caps.Post,
		core.CapabilityInlineAnchors, caps.InlineAnchors,
		core.CapabilityApprove, caps.Approve,
		core.CapabilityRequestChanges, caps.RequestChanges,
		core.CapabilityThreadResolution, caps.ThreadResolution,
		"review_verdicts", caps.ReviewVerdicts,
	)
	unsupported := jq.NewObj()
	for _, gap := range caps.Unsupported() {
		unsupported.Set(gap.Capability, gap.Reason)
	}
	obj.Set("unsupported", unsupported)
	return obj
}
