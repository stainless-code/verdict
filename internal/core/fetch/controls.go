package fetchcore

import (
	"context"

	"github.com/stainless-code/verdict/internal/controls"
	"github.com/stainless-code/verdict/internal/jq"
)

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

func optionalRepoLayer(rc *runConfig) bool { return rc != nil && rc.optional }

func (s *session) readControl(rel string) ([]byte, bool) { return s.controls.ReadFile(rel) }

func controlsWire(ctx2 *fetchRunCtx) *jq.Obj {
	snap := ctx2.runner.controls
	if snap == nil {
		return nil
	}
	return jq.NewObj("policy", snap.File.Policy, "sha", snap.File.SHA, "files", snap.Used())
}
