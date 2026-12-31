package fetchcore

import (
	"context"
	"fmt"
	"strings"

	"github.com/stainless-code/verdict/internal/controls"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/kb"
	"github.com/stainless-code/verdict/internal/readcommon"
)

// newerRulesShown caps the ids one warning names.
const newerRulesShown = 5

func resolveControls(
	ctx context.Context, ctx2 *fetchRunCtx, repo, root, baseSHA string, allowHead, allowEmptyBase bool,
) error {
	r := ctx2.runner
	snap, ref := controls.Resolve(ctx, r.commander, &controls.Request{
		BundleDir: ctx2.dir, Repo: repo, BaseSHA: baseSHA, AllowHead: allowHead,
		AllowEmptyBase: allowEmptyBase,
		Env:            ctx2.env, Root: root, Optional: optionalRepoLayer(ctx2.runCfg),
	})
	if ref != nil {
		return ref //nolint:wrapcheck // the typed refusal passes through unchanged
	}
	r.controls = snap
	if allowHead {
		r.Warn("controls resolved from HEAD/worktree (explicit opt-out --allow-head-controls) — a PR can edit its judge")
	}
	return nil
}

// warnNewerRules names the rules of the checkout a local review leaves out,
// because it takes its rules from the commit it starts at.
func warnNewerRules(r *session, root, baseSHA string) {
	if baseSHA == "" || r.controls.File.Policy == controls.PolicyHead {
		return
	}
	ids := newerRules(r, root)
	if len(ids) == 0 {
		return
	}
	names := strings.Join(ids[:min(len(ids), newerRulesShown)], ", ")
	if more := len(ids) - newerRulesShown; more > 0 {
		names += fmt.Sprintf(" and %d more", more)
	}
	r.Warn(fmt.Sprintf("this review does not use %d of the rules in your %s: %s. It reads the rules of the commit it starts at "+
		"(%s), and that commit has no such rule: a change does not bring the rules it is judged by. A review that starts at a commit "+
		"with the rule uses it",
		len(ids), kb.File, names, readcommon.ShortSHA(baseSHA)))
}

// newerRules compares the checkout's rules with those of the snapshot. A
// store that does not decode is reported where the review reads it, not here.
func newerRules(r *session, root string) []string {
	now, ok := kb.ReadRowsOK(root)
	raw, held := r.readControl(kb.File)
	if !ok || !held {
		return kb.NewerRules(nil, now)
	}
	before, err := kb.ParseRows(raw)
	if err != nil {
		return nil
	}
	return kb.NewerRules(before, now)
}

func optionalRepoLayer(rc *runConfig) bool { return rc != nil && rc.optional }

func (s *session) readControl(rel string) ([]byte, bool) { return s.controls.ReadFile(rel) }

func controlsWire(ctx2 *fetchRunCtx) *jq.Obj {
	snap := ctx2.runner.controls
	if snap == nil {
		return nil
	}
	return jq.NewObj("policy", snap.File.Policy, "sha", snap.File.SHA, "files", snap.Used())
}
