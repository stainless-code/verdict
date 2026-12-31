package fetchcore

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/stainless-code/verdict/internal/controls"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/kb"
	"github.com/stainless-code/verdict/internal/readcommon"
)

// newerRulesShown caps the ids one warning names.
const newerRulesShown = 5

const (
	settingsFile = ".verdict/config.json"
	maxSettings  = 1 << 20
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

// warnOtherSettings says that a local review does not go by the settings in the
// checkout: a spend limit nobody committed holds nothing, for one.
func warnOtherSettings(r *session, root, baseSHA string) {
	if baseSHA == "" || r.controls.File.Policy == controls.PolicyHead {
		return
	}
	now, err := jq.CappedFile(filepath.Join(root, filepath.FromSlash(settingsFile)), maxSettings)
	if err != nil {
		return
	}
	at, before := "and that commit has none", []byte{}
	if raw, held := r.readControl(settingsFile); held {
		at, before = "and the ones there differ", raw
	}
	if sameSettings(before, now) {
		return
	}
	r.Warn(fmt.Sprintf("this review does not use the settings in your %s, spend limits included. It reads the ones of the commit it "+
		"starts at (%s), %s: a change does not bring the settings it is judged by. A review that starts at a commit "+
		"with yours uses them", settingsFile, readcommon.ShortSHA(baseSHA), at))
}

// sameSettings compares what two files say, not how they are written.
func sameSettings(before, now []byte) bool {
	if bytes.Equal(before, now) {
		return true
	}
	was, errWas := jq.Decode(before)
	is, errIs := jq.Decode(now)
	return errWas == nil && errIs == nil && jq.Compact(was) == jq.Compact(is)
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
