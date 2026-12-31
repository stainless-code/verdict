package loopcore

import (
	"path/filepath"
	"testing"
)

// TestALimitHoldsBetweenTheLaunchesOfOneReview has a first launch that costs
// more than the limit and leaves work for a repair round.
func TestALimitHoldsBetweenTheLaunchesOfOneReview(t *testing.T) {
	t.Parallel()
	monthly := func(req *Request) {
		req.Flow.SettingsPath = filepath.Join(t.TempDir(), "settings.json")
		write(t, req.Flow.SettingsPath, `{"spend":{"monthly_budget_usd":0.05}}`)
	}
	ceiling := func(req *Request) { req.MaxCostUSD = "0.05" }
	for name, tc := range map[string]struct {
		limit    func(*Request)
		measured bool
	}{
		"monthly, measured": {monthly, true}, "monthly, from the agent's record": {monthly, false},
		"--max-cost-usd, measured": {ceiling, true}, "--max-cost-usd, from the agent's record": {ceiling, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			stopsAfterOneLaunch(t, tc.limit, tc.measured)
		})
	}
}

func stopsAfterOneLaunch(t *testing.T, limit func(*Request), measured bool) {
	t.Helper()
	agent := &agentCommander{t: t, reportFixCost: true, repairFirst: true, measured: measured}
	req := sideBySide(t, flowRepo(t), agent)
	req.MaxRounds = 1
	limit(req)
	resp, ref := Run(t.Context(), req)
	if ref != nil {
		t.Fatal(ref)
	}
	if len(agent.spawns) != 1 {
		t.Errorf("spawns = %q, want none after the one that took the whole limit", agent.spawns)
	}
	data := resp.Data
	if data.Stop != StopCostBudget || data.Refusal == nil || data.Refusal.Code != "spend-capped" ||
		data.CostUSD == nil || *data.CostUSD != 0.1 {
		t.Errorf("stop = %s, refusal = %+v, cost = %v; want cost-budget at 0.1", data.Stop, data.Refusal, data.CostUSD)
	}
}
