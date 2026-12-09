package drain

import (
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/jq"
)

// TestPostWithoutResolveFinishesByHand: on a host with no resolve call a
// withdrawal ends at its reply, as a finished state a re-run leaves alone.
func TestPostWithoutResolveFinishesByHand(t *testing.T) {
	req, calls, _ := postFixture(t, nil)
	req.Resolve = nil
	res, ref := Post(req)
	if ref != nil || res.Incomplete || len(res.Failed) != 0 {
		t.Fatalf("result = %+v, refusal = %+v; want a complete run", res, ref)
	}
	assertByHand(t, req.Plan, res.Posted)
	markMarkedReplyVerdict(req)
	*calls = nil
	again, ref := Post(req)
	if ref != nil || again.Incomplete || len(*calls) != 0 || !req.Plan.Posted[1].ResolveByHand {
		t.Errorf("re-run = %+v calls %d receipt %+v; want nothing left to do", again, len(*calls), req.Plan.Posted)
	}
}

// assertByHand: only the withdrawal waits to be resolved.
func assertByHand(t *testing.T, plan *File, posted []Posted) {
	t.Helper()
	if !posted[1].ResolveByHand || posted[1].Resolved || posted[0].ResolveByHand {
		t.Errorf("posted = %+v; want only the withdrawal left for the operator", posted)
	}
	if got := jq.Compact(plan.Wire()); strings.Count(got, `"resolve_by_hand":true`) != 1 {
		t.Errorf("receipt = %s; want one resolve_by_hand", got)
	}
}
