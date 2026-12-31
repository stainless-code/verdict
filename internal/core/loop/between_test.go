package loopcore

import (
	"path/filepath"
	"strings"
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
		limit func(*Request)
		agent agentCommander
	}{
		"monthly, measured":                       {monthly, agentCommander{repairFirst: true, measured: true}},
		"monthly, from the agent's record":        {monthly, agentCommander{repairFirst: true}},
		"monthly, no file":                        {monthly, agentCommander{forgetful: true, measured: true}},
		"--max-cost-usd, measured":                {ceiling, agentCommander{repairFirst: true, measured: true}},
		"--max-cost-usd, from the agent's record": {ceiling, agentCommander{repairFirst: true}},
		"--max-cost-usd, no file":                 {ceiling, agentCommander{forgetful: true, measured: true}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			agent := tc.agent
			agent.t, agent.reportFixCost = t, true
			stopsAfterOneLaunch(t, tc.limit, &agent)
		})
	}
}

func stopsAfterOneLaunch(t *testing.T, limit func(*Request), agent *agentCommander) {
	t.Helper()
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
	if agent.forgetful && !strings.Contains(strings.Join(resp.Warnings, "\n"), "wrote no ") {
		t.Errorf("warnings = %q, want the missing file named", resp.Warnings)
	}
}
