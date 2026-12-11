package query

import (
	"context"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/reviewdoc"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/shellquote"
)

// Compare composes one bundle's comparison against a baseline bundle: the
// report service's data under the compare flags, so `data` is byte-identical
// to `report --compare --json`'s data.
func (l *Layer) Compare(ctx context.Context, rootID, bundle, baseline string) (*View, error) {
	root, ok := l.rootByID(rootID)
	if !ok {
		return nil, ErrNotFound
	}
	names, _, _ := l.listBundles(root)
	set := bundleSet(names)
	dir, ok, ref := l.resolveAmong(root, bundle, set)
	if ref != nil {
		return nil, ref
	}
	if !ok {
		return nil, ErrNotFound
	}
	baseDir, ref := l.baselineAmong(root, baseline, set)
	if ref != nil {
		return nil, ref
	}
	flags := l.detailFlags()
	flags.Compare = filepath.ToSlash(baseDir)
	flags.CompareSet = true
	resp, refusal, inv := l.cached(ctx, root, bundle, dir, baseDir, &flags)
	if refusal != nil {
		return nil, refusal
	}
	view := &View{
		At:       resp.At,
		Next:     reportCommand(bundleRepo(dir), bundle, filepath.Base(baseDir)),
		Repo:     bundleRepo(dir),
		Pr:       bundle,
		Warnings: l.detailWarnings(resp.Warnings, bundle, inv),
		Data:     normalizeReportData(root.Path, resp.Data),
		Sources:  inv.sources,
	}
	return view, nil
}

func (l *Layer) baselineAmong(root Root, baseline string, names map[string]bool) (string, *core.RefusalError) {
	if _, ref := config.BundleDir(root.Path, baseline); ref != nil {
		return "", l.badBaseline(baseline, ref.Message)
	}
	dir, ok, ref := l.resolveAmong(root, baseline, names)
	switch {
	case ref != nil:
		return "", l.badBaseline(baseline, ref.Message)
	case !ok:
		return "", &core.RefusalError{
			Code: "missing-compare-bundle",
			Message: core.Msgf("%s compare: baseline %q is not a bundle in this served root "+
				"(fetch, record, or post that bundle first)", l.verb, baseline),
		}
	case !insideRoot(root.Path, dir):
		return "", l.badBaseline(baseline, "it resolves outside this served root")
	}
	return dir, nil
}

func (l *Layer) badBaseline(baseline, detail string) *core.RefusalError {
	return &core.RefusalError{
		Code: "bad-baseline",
		Message: core.Msgf("%s compare: baseline %q must name a bundle in this served root: %s",
			l.verb, baseline, detail),
	}
}

func insideRoot(root, dir string) bool {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return false
	}
	realDir, err := filepath.EvalSymlinks(filepath.FromSlash(dir))
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(realRoot, realDir)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	return rel != parentDir && !strings.HasPrefix(rel, parentDir+string(filepath.Separator))
}

func reportCommand(repo, bundle, baseline string) string {
	words := []string{
		"verdict", "report", repoArg(repo), shellquote.Arg(bundle),
		"--compare", shellquote.Arg(baseline), "--cost", "--json",
	}
	return strings.Join(words, " ")
}

// Copy assembles one finding's copy payloads: the deterministic `Prompt for
// AI agent` block and the ready-to-run `verdict triage` command.
func (l *Layer) Copy(ctx context.Context, rootID, bundle, sig string) (*View, error) {
	stored, err := l.storedRecord(ctx, rootID, bundle, sig)
	if err != nil {
		return nil, err
	}
	named := filepath.Base(filepath.FromSlash(stored.dir))
	return &View{
		At:   stored.resp.At,
		Repo: stored.resp.Repo,
		Pr:   stored.resp.Pr,
		Data: jq.NewObj(
			"sig", sig,
			"prompt", reviewdoc.RenderFixPrompt(stored.record),
			"triage", triageCommand(bundleRepo(stored.dir), named, sig, stored.record),
		),
	}, nil
}

func copyableRecord(resp *core.ShowResponse) (*jq.Obj, error) {
	if resp.Item == nil {
		return nil, ErrNotFound
	}
	rec := resp.Item.Raw
	if readcommon.WithheldSource(rec) != "" {
		return nil, ErrNotFound
	}
	return rec, nil
}

const triageRationaleFloor = 30

const defaultTriageRationale = "Finding reviewed and addressed in repository."

func triageRationale(rec *jq.Obj) string {
	text := firstText(rec, "claim", "body")
	if utf8.RuneCountInString(text) < triageRationaleFloor {
		return defaultTriageRationale
	}
	return text
}

func triageCommand(repo, bundle, sig string, rec *jq.Obj) string {
	words := []string{
		"verdict", "triage", repoArg(repo), shellquote.Arg(bundle),
		"--sig", shellquote.Arg(sig),
		"--status", "addressed",
		"--rationale", shellquote.Arg(triageRationale(rec)),
	}
	return strings.Join(words, " ")
}

func repoArg(repo string) string {
	if repo == "" {
		return "."
	}
	return shellquote.Arg(repo)
}

func firstText(m *jq.Obj, keys ...string) string {
	for _, key := range keys {
		if value, ok := m.Get(key); ok {
			if text, ok := value.(string); ok && text != "" {
				return text
			}
		}
	}
	return ""
}
