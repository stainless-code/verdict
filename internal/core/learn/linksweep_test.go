package learncore

import (
	"context"
	"testing"

	"github.com/stainless-code/verdict/internal/core/pack"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/testkit/linksweep"
)

// TestProposalWritersRefuseALinkedStoreDirectory sweeps a learning's proposal
// and its rejection.
func TestProposalWritersRefuseALinkedStoreDirectory(t *testing.T) {
	linksweep.Run(t, "internal/core/learn.writeProposal", linksweep.Writer{
		Write: func(_ context.Context, root string) string {
			candidate := &proposal{Manifest: pack.Manifest{Rules: []pack.RuleSpec{{ID: "rule"}}}}
			if ref := (&state{root: root}).writeProposal(learningsDir+"/learn-42", candidate); ref != nil {
				return ref.Message
			}
			return ""
		},
	})
	linksweep.Run(t, "internal/core/learn.persistRejection", linksweep.Writer{
		Write: func(_ context.Context, root string) string {
			if ref := (&state{root: root}).persistRejection("learn-42", jq.NewObj("id", "learn-42")); ref != nil {
				return ref.Message
			}
			return ""
		},
	})
}
