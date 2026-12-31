package fetchcore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/exclude"
	"github.com/stainless-code/verdict/internal/hunks"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
)

const (
	excludedSuffix = "/excluded.json"
	maxFetchRead   = 1 << 30
)

// ExcludedPath is the domain's removed diff section.
type ExcludedPath = core.ExcludedPath

// ExcludedFile is the domain's exclusion receipt.
type ExcludedFile = core.ExcludedFile

func filterExcluded(ctx2 *fetchRunCtx) error {
	r, dir := ctx2.runner, ctx2.dir
	policy, err := loadExclusionPolicy(ctx2)
	if err != nil {
		return err
	}
	raw, ref := ctx2.rawDiff()
	if ref != nil {
		return ref
	}
	filtered, receipt := excludedDiff(string(raw), policy.defaults, policy.explicit, policy.attrs)
	receipt.Ignore = append([]string{}, ctx2.ignore...)
	receipt.NoDefaultExcludes = ctx2.noDefaultExcludes
	receipt.PatternsSource = exclusionSource(ctx2)
	receipt.Defaults = []string{exclude.SecretID}
	if !ctx2.noDefaultExcludes {
		receipt.Defaults = append(receipt.Defaults, "default:generated", "default:attribute")
	}
	if err := writeExcludedDiff(dir, raw, filtered, &receipt); err != nil {
		return err
	}
	if ctx2.preview {
		ctx2.previewData = buildPreview(ctx2, filtered, &receipt)
		return nil
	}
	if len(raw) > 0 && filtered == "" {
		r.Warn("all changed files excluded — review diff is empty (re-include with ! or --no-default-excludes)")
	}
	return nil
}

func excludedDiff(raw string, defaults, explicit []exclude.Rule, attrs []byte) (string, ExcludedFile) {
	receipt := ExcludedFile{SchemaVersion: "1", Excluded: []ExcludedPath{}}
	secrets := exclude.Secrets()
	kept := hunks.Cut(raw, func(f *hunks.File, section string) bool {
		rule, drop := exclusionRule(secrets, defaults, explicit, attrs, f.Path, f.OldPath)
		for at := 0; at < len(f.Also) && !drop; at++ {
			rule, drop = exclusionRule(secrets, defaults, explicit, attrs, f.Also[at], "")
		}
		if drop {
			receipt.Excluded = append(receipt.Excluded, ExcludedPath{
				Path: f.Path, OldPath: f.OldPath, RuleID: rule.ID, Pattern: rule.Pattern, Reason: rule.Reason, Bytes: len(section),
			})
			receipt.ExcludedBytes += len(section)
		}
		return drop
	})
	receipt.KeptBytes = len(kept)
	return kept, receipt
}

func (c *fetchRunCtx) exclusions() *ExcludedFile {
	if !c.receiptLoaded {
		c.receipt = loadExcludedReceipt(c.dir)
		c.receiptLoaded = true
	}
	return c.receipt
}

func loadExcludedReceipt(dir string) *ExcludedFile {
	raw, err := readcommon.ReadConfined(dir+excludedSuffix, maxFetchRead)
	if err != nil {
		return nil
	}
	var receipt ExcludedFile
	if json.Unmarshal(raw, &receipt) != nil {
		return nil
	}
	return &receipt
}

func withoutExcluded(fc *fetchRunCtx, paths string) string {
	set := map[string]bool{}
	if receipt := fc.exclusions(); receipt != nil {
		for _, e := range receipt.Excluded {
			set[e.Path] = true
			set[e.OldPath] = true
		}
	}
	var kept []string
	for line := range strings.SplitSeq(paths, "\n") {
		if !set[line] {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "\n")
}

func exclusionTOC(fc *fetchRunCtx) string {
	receipt := fc.exclusions()
	if receipt == nil || len(receipt.Excluded) == 0 {
		return ""
	}
	var out strings.Builder
	fmt.Fprintf(&out, "\n## excluded\n%d files, %d bytes — receipt: excluded.json:\n",
		len(receipt.Excluded), receipt.ExcludedBytes)
	for _, e := range receipt.Excluded {
		fmt.Fprintf(&out, "- %s (%s, %d bytes)\n", e.Path, e.RuleID, e.Bytes)
	}
	return out.String()
}

func writeExcludedReceipt(dir string, receipt *ExcludedFile) error {
	receipt.RawDiffSHA256 = sha256Hex(dir + suffixRawDiff)
	receipt.DiffSHA256 = sha256Hex(dir + suffixFullDiff)
	data, err := jq.MarshalIndent(receipt, "", "  ")
	if err != nil {
		return jq.Sealed("encode excluded receipt", err)
	}
	if err := atomic.WriteFile(dir+excludedSuffix, append(data, '\n')); err != nil {
		return err
	}
	return nil
}

func exclusionRule(
	secrets, defaults, explicit []exclude.Rule, attrs []byte, file, old string,
) (exclude.Rule, bool) {
	if secret, secretDrop := exclude.SecretRule(secrets, file, old); secretDrop {
		return secret, true
	}
	rule, drop := exclude.Excluded(defaults, file, old)
	if attr, ok := exclude.AttributeRule(attrs, file); ok {
		rule, drop = attr, true
	} else if attr, ok := exclude.AttributeRule(attrs, old); old != "" && ok {
		rule, drop = attr, true
	}
	if match, yes := exclude.Excluded(explicit, file, old); match.ID != "" {
		return match, yes
	}
	return rule, drop
}

func phaseTwoFiltered(
	ctx context.Context, fc *fetchRunCtx, req *Request, flags *Flags, dir string, budget *budgetState,
) error {
	if err := phaseTwo(ctx, fc, req, flags, dir, budget); err != nil {
		return err
	}
	return filterHostDiff(fc)
}

// filterHostDiff filters the diff a host sent. A diff that is empty although
// the host lists changed files is a failed fetch: a review of it would call a
// change good that nobody has seen. Files that are excluded anyway go into the
// receipt, so that it accounts for them.
func filterHostDiff(fc *fetchRunCtx) error {
	raw, ref := fc.rawDiff()
	if ref != nil {
		return ref
	}
	if err := filterExcluded(fc); err != nil || strings.TrimSpace(string(raw)) != "" {
		return err
	}
	return accountForListed(fc, prFilePaths(fc.dir+suffixPRJSON))
}

func accountForListed(fc *fetchRunCtx, listed []string) error {
	policy, err := loadExclusionPolicy(fc)
	if err != nil {
		return err
	}
	secrets, excluded, missing := exclude.Secrets(), []ExcludedPath{}, []string{}
	for _, path := range listed {
		rule, drop := exclusionRule(secrets, policy.defaults, policy.explicit, policy.attrs, path, "")
		if !drop {
			missing = append(missing, path)
			continue
		}
		excluded = append(excluded, ExcludedPath{Path: path, RuleID: rule.ID, Pattern: rule.Pattern, Reason: rule.Reason})
	}
	if len(missing) > 0 {
		return &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf(
			"the host sent an empty diff although it lists changed files (%d), for example %s — fetch again",
			len(listed), missing[0])}
	}
	receipt := loadExcludedReceipt(fc.dir)
	if receipt == nil || len(excluded) == 0 {
		return nil
	}
	receipt.Excluded = excluded
	return writeExcludedReceipt(fc.dir, receipt)
}

func exclusionControl(r *session, name string) ([]byte, error) {
	if r.controls == nil || !r.controls.Has(name) {
		return nil, nil
	}
	raw, err := readcommon.ReadConfined(r.controls.Path(name), maxFetchRead)
	if err != nil {
		return nil, &core.RefusalError{Code: "bad-ignore", Message: core.Msgf("cannot read exclusion control: %s", err.Error())}
	}
	return raw, nil
}

func exclusionManifest(dir string, manifest *jq.Obj) {
	receipt := loadExcludedReceipt(dir)
	if receipt == nil {
		return
	}
	manifest.Set("excluded_count", len(receipt.Excluded))
	manifest.Set("excluded_bytes", receipt.ExcludedBytes)
	manifest.Set("raw_diff_sha256", receipt.RawDiffSHA256)
	manifest.Set("diff_sha256", receipt.DiffSHA256)
}

func writeExcludedDiff(dir string, raw []byte, filtered string, receipt *ExcludedFile) error {
	if err := atomic.WriteFile(dir+suffixRawDiff, raw); err != nil {
		return err
	}
	if err := atomic.WriteFile(dir+suffixFullDiff, []byte(filtered)); err != nil {
		return err
	}
	if err := writeExcludedReceipt(dir, receipt); err != nil {
		return err
	}
	return nil
}

func ignoreRefusal(err error) *core.RefusalError {
	if errors.Is(err, exclude.ErrTooLarge) {
		return &core.RefusalError{Code: "ignore-too-large", Message: core.Msgf("%v", err)}
	}
	return &core.RefusalError{Code: "bad-ignore", Message: core.Msgf("%v", err)}
}

type diffExclusions struct {
	defaults, explicit []exclude.Rule
	attrs              []byte
}

func loadExclusionPolicy(fc *fetchRunCtx) (*diffExclusions, error) {
	raw, err := exclusionControl(fc.runner, ".verdict/ignore")
	if err != nil {
		return nil, err
	}
	explicit, err := exclude.ParseIgnore(raw, "ignore")
	if err != nil {
		return nil, ignoreRefusal(err)
	}
	cli, err := exclude.ParseIgnore([]byte(strings.Join(fc.ignore, newline)), "cli")
	if err != nil {
		return nil, ignoreRefusal(err)
	}
	attrs, err := exclusionControl(fc.runner, ".gitattributes")
	if err != nil {
		return nil, err
	}
	out := &diffExclusions{defaults: exclude.Defaults(), explicit: append(explicit, cli...), attrs: attrs}
	if fc.noDefaultExcludes {
		out.defaults = nil
		out.attrs = nil
	}
	return out, nil
}

func exclusionSource(fc *fetchRunCtx) string {
	if len(fc.ignore) > 0 {
		return "cli"
	}
	if fc.runner.controls != nil && fc.runner.controls.File.Policy == "head" {
		return ".verdict/ignore@head"
	}
	return ".verdict/ignore@base"
}

func (c *fetchRunCtx) rawDiff() ([]byte, *core.RefusalError) {
	if c.stagedDiff != nil {
		return []byte(*c.stagedDiff), nil
	}
	raw, err := readcommon.ReadConfined(c.dir+suffixFullDiff, maxFetchRead)
	if err != nil {
		return nil, &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf("%v", err)}
	}
	return raw, nil
}
