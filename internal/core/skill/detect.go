package skill

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
)

const codeNoDetected = "skill-no-detected-agent"

// Detection is one --detect install: the agents whose skills dir already
// holds a setup, in agent-table order, and the plan for each.
type Detection struct {
	Name    string
	Version string
	Agents  []string
	Plans   []Plan
}

// InstallDetected plans and applies an install for every agent whose skills
// dir already holds a setup, using install-skill.sh's --detect rule: the dir
// exists and is not empty. The agent table is the same one --agent resolves.
//
// Every target keeps the single-target safety rules: the receipt check, a
// typed refusal without --force, and foreign files left untouched. Every target
// is also prepared before the first byte is written, so a refused or
// unwritable target leaves no half-installed set behind.
func InstallDetected(ctx context.Context, req *Request) (Detection, *core.RefusalError) {
	if err := ctx.Err(); err != nil {
		return Detection{}, refuse(codeCanceled, "canceled before skill install completed")
	}
	det, ref := planDetected(ctx, req)
	if ref != nil {
		return Detection{}, ref
	}
	if len(det.Plans) == 0 {
		return Detection{}, refuse(codeNoDetected, "no agent with an existing skills dir was detected; "+
			"run --agent <name> to pick one ("+strings.Join(supportedAgents(), ", ")+")")
	}
	if req.DryRun {
		return det, nil
	}
	if ref := applyDetected(req, det.Plans); ref != nil {
		return Detection{}, ref
	}
	return det, nil
}

// InstallAgents plans and applies one install per named agent, in argv order
// and deduped. Every target keeps the single-target safety rules, and every
// target is prepared before the first byte is written.
func InstallAgents(ctx context.Context, req *Request, agents []string) (Detection, *core.RefusalError) {
	if err := ctx.Err(); err != nil {
		return Detection{}, refuse(codeCanceled, "canceled before skill install completed")
	}
	files := InstallInventory(req)
	plans, agents, ref := planAgents(req, files, agents)
	if ref != nil {
		return Detection{}, ref
	}
	det := Detection{Name: files.Name, Version: files.Version, Agents: agents, Plans: plans}
	if req.DryRun {
		return det, nil
	}
	if ref := applyDetected(req, det.Plans); ref != nil {
		return Detection{}, ref
	}
	return det, nil
}

// planAgents resolves one target per named agent in argv order, dropping a
// repeated agent and every later agent that resolves to a target already
// planned.
func planAgents(req *Request, files Inventory, agents []string) ([]Plan, []string, *core.RefusalError) {
	agents = dedupeAgents(agents)
	plans := make([]Plan, 0, len(agents))
	kept := make([]string, 0, len(agents))
	seen := make(map[string]bool, len(agents))
	for _, agent := range agents {
		target, ref := req.resolvedTarget(agent)
		if ref != nil {
			return nil, nil, ref
		}
		if seen[target] {
			continue
		}
		seen[target] = true
		plan, ref := planAt(files, target)
		if ref != nil {
			return nil, nil, ref
		}
		plan.Agent = agent
		plans = append(plans, plan)
		kept = append(kept, agent)
	}
	return plans, kept, nil
}

func dedupeAgents(agents []string) []string {
	out := make([]string, 0, len(agents))
	for _, agent := range agents {
		if !slices.Contains(out, agent) {
			out = append(out, agent)
		}
	}
	return out
}

// applyDetected prepares every target, then applies them: a target that cannot
// be installed refuses before the first write, so no earlier target is left
// half-installed.
func applyDetected(req *Request, plans []Plan) *core.RefusalError {
	for i := range plans {
		if ref := prepare(req, &plans[i]); ref != nil {
			return ref
		}
	}
	for i := range plans {
		if ref := apply(req, &plans[i]); ref != nil {
			return ref
		}
	}
	return nil
}

func planDetected(ctx context.Context, req *Request) (Detection, *core.RefusalError) {
	if err := ctx.Err(); err != nil {
		return Detection{}, refuse(codeCanceled, "canceled before skill install completed")
	}
	files := InstallInventory(req)
	agents, plans, resolvable, ref := detectAll(files, req)
	if ref != nil {
		return Detection{}, ref
	}
	if !resolvable {
		return Detection{}, refuse(codeNoHome,
			"cannot resolve any agent skills dir: HOME is unset or relative, and no CLAUDE_CONFIG_DIR, CODEX_HOME "+
				"or XDG_CONFIG_HOME names one; pass --dir or --agent")
	}
	return Detection{Name: files.Name, Version: files.Version, Agents: agents, Plans: plans}, nil
}

func detectAll(files Inventory, req *Request) (agents []string, plans []Plan, resolvable bool, ref *core.RefusalError) {
	for _, agent := range supportedAgents() {
		dir, _ := req.agentDir(agent)
		if dir == "" {
			continue
		}
		resolvable = true
		plan, ok, refusal := detectTarget(files, agent, dir)
		if refusal != nil {
			return nil, nil, false, refusal
		}
		if ok {
			agents = append(agents, agent)
			plans = append(plans, plan)
		}
	}
	return agents, plans, resolvable, nil
}

func detectTarget(files Inventory, agent, dir string) (Plan, bool, *core.RefusalError) {
	if !isLive(dir) {
		return Plan{}, false, nil
	}
	plan, ref := planAt(files, filepath.Join(dir, Name))
	if ref != nil {
		return Plan{}, false, ref
	}
	plan.Agent = agent
	return plan, true, nil
}

// isLive reports whether a skills dir already holds a setup: it exists as a
// directory and is not empty. That is the same test install-skill.sh's
// --detect applies, so both routes agree on which agents are present.
func isLive(dir string) bool {
	entries, err := os.ReadDir(dir)
	return err == nil && len(entries) > 0
}
