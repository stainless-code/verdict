package fetchcore

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/core"
	indexcore "github.com/stainless-code/verdict/internal/core/index"
	"github.com/stainless-code/verdict/internal/fence"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/noblock"
	"github.com/stainless-code/verdict/internal/storepath"
)

const (
	suffixImpact     = "/impact.json"
	impactSectionCap = 8192
	impactCapKiB     = impactSectionCap / 1024
	impactHeadSymbol = "symbols:\n"
	impactHeadCaller = "callers:\n"
	impactHeadTest   = "tests:\n"
	impactNoDiffWarn = "» impact: no %s in %s, so %s is unanswered"
)

type impactInput struct {
	index string
	head  string
}

func writeImpact(ctx context.Context, ctx2 *fetchRunCtx, in impactInput) error {
	if in.index == "" {
		return discardImpact(ctx2)
	}
	raw, found, err := impactDiff(ctx2)
	if !found || err != nil {
		return err
	}
	impact, ref := indexcore.ImpactOf(ctx, &indexcore.ImpactRequest{
		ReadRequest: ctx2.readRequest(), Index: in.index, Diff: string(raw), Head: in.head,
	})
	if ref != nil {
		//nolint:wrapcheck // the typed refusal crosses packages intact; the edge renders Code/Message
		return ref
	}
	for _, w := range impact.Warnings {
		ctx2.runner.Warn(w)
	}
	if werr := writeImpactFiles(ctx2, impact); werr != nil {
		return werr
	}
	impactLine(ctx2, impact)
	return nil
}

func discardImpact(ctx2 *fetchRunCtx) error {
	if err := storepath.Remove(ctx2.dir + suffixImpact); err != nil && !errors.Is(err, os.ErrNotExist) {
		return &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf("could not remove %s: %v", ctx2.dir+suffixImpact, err)}
	}
	return nil
}

func impactDiff(ctx2 *fetchRunCtx) (raw []byte, found bool, err error) {
	raw, err = noblock.ReadFile(ctx2.dir + suffixFullDiff)
	if errors.Is(err, os.ErrNotExist) {
		ctx2.runner.Warn(core.Msgf(impactNoDiffWarn, fullDiffFile, ctx2.runner.display(ctx2.dir), suffixImpact))
		return nil, false, nil
	}
	if err != nil {
		return nil, false, &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf(msgReadFailed, ctx2.dir+suffixFullDiff, err)}
	}
	return raw, true, nil
}

func writeImpactFiles(ctx2 *fetchRunCtx, impact *indexcore.Impact) error {
	if werr := atomic.WriteFile(ctx2.dir+suffixImpact, []byte(jq.PrettyOrdered(impactJSON(impact)))); werr != nil {
		return &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf("could not write %s/impact.json: %v", ctx2.dir, werr)}
	}
	return appendTOCSection(ctx2.dir, impactSection(impact))
}

func impactLine(ctx2 *fetchRunCtx, impact *indexcore.Impact) {
	fmt.Fprint(ctx2.runner.Human, core.Msgf("» impact: %d symbol(s), %d caller(s), %d test(s) from %s -> %s/impact.json\n",
		len(impact.Data.Blast.Symbols), len(impact.Data.Blast.Callers), len(impact.Data.Blast.Tests),
		impact.Index, ctx2.runner.display(ctx2.dir)))
}

func (c *fetchRunCtx) readRequest() core.ReadRequest {
	root := c.runner.repoRoot
	if root == "" {
		root = c.root
	}
	return core.ReadRequest{
		Runtime:  &core.Runtime{Commander: c.runner.commander, Env: c.env},
		RepoRoot: root,
	}
}

func impactJSON(impact *indexcore.Impact) *jq.Obj {
	b := impact.Data.Blast
	indexed := impact.Data.Wire()
	o := jq.NewObj(keySchema, "1", "sources", []any{impact.Index}, "tree", impact.Data.Tree,
		"commit", impact.Data.Commit, "stale", impact.Data.Stale,
		"coverage", jq.NewObj("files_indexed", impact.Data.Files, "skipped", impact.Data.Skipped),
		"input", jq.NewObj("head", impactNullString(b.Input.Head), "paths", impactStringValues(b.Input.Paths)),
		"limit", impact.Data.Limit)
	for _, key := range []string{"symbols", "callers", "tests"} {
		value, _ := indexed.Get(key)
		o.Set(key, value)
	}
	return o
}

func impactSection(impact *indexcore.Impact) string {
	b := impact.Data.Blast
	lines := []string{
		"## impact\n",
		fmt.Sprintf("index: %s (tree %s, commit %s)\n", impact.Index, impact.Data.Tree, impactNullDash(impact.Data.Commit)),
		fmt.Sprintf("coverage: %d file(s) indexed, %d skipped | changed files: %d\n",
			impact.Data.Files, impact.Data.Skipped, len(b.Input.Paths)),
		fmt.Sprintf("symbols: %s | callers: %s | tests: %s\n",
			impactCount(b.Counts.ChangedSymbols, b.Truncated.ChangedSymbols),
			impactCount(b.Counts.Callers, b.Truncated.Callers),
			impactCount(b.Counts.Tests, b.Truncated.Tests)),
	}
	rows := impactRowLines(b)
	kept, hidden := fitImpactRows(rows, len(strings.Join(lines, "")))
	lines = append(lines, kept...)
	if hidden > 0 {
		lines = append(lines, fmt.Sprintf("truncated: %d line(s) omitted to fit the %d KiB impact cap\n", hidden, impactCapKiB))
	}
	return strings.Join(lines, "")
}

func impactRowLines(b *indexcore.Blast) []string {
	var out []string
	if len(b.Symbols) > 0 {
		out = append(out, impactHeadSymbol)
	}
	for _, r := range b.Symbols {
		out = append(out, fmt.Sprintf("- %s:%d %s (%s)\n", impactSafe(r.Path), r.Line, impactSafe(r.Name), impactSafe(r.Kind)))
	}
	if len(b.Callers) > 0 {
		out = append(out, impactHeadCaller)
	}
	for _, r := range b.Callers {
		out = append(out, fmt.Sprintf("- %s:%d %s (%s, depth %d)\n",
			impactSafe(r.Path), r.Line, impactSafe(r.Symbol), impactSafe(r.Resolution), r.Depth))
	}
	if len(b.Tests) > 0 {
		out = append(out, impactHeadTest)
	}
	for _, r := range b.Tests {
		out = append(out, fmt.Sprintf("- %s (%s, depth %d)\n", impactSafe(r.Path), impactSafe(r.Via), r.Depth))
	}
	return out
}

func fitImpactRows(rows []string, head int) ([]string, int) {
	groups := groupImpactRows(rows)
	reserve := len(fmt.Sprintf("truncated: %d line(s) omitted to fit the %d KiB impact cap\n", len(rows), impactCapKiB))
	budget := impactSectionCap - head - reserve
	kept := make([]int, len(groups))
	for _, group := range groups {
		budget -= len(group[0]) + len(fmt.Sprintf("omitted: %d row(s)\n", len(group)-1))
	}
	allocateImpactRows(groups, kept, budget)
	var out []string
	hidden := 0
	for i, group := range groups {
		out = append(out, group[:kept[i]+1]...)
		omitted := len(group) - 1 - kept[i]
		hidden += omitted
		if omitted > 0 {
			out = append(out, fmt.Sprintf("omitted: %d row(s)\n", omitted))
		}
	}
	return out, hidden
}

func groupImpactRows(rows []string) [][]string {
	var groups [][]string
	for _, row := range rows {
		if row == impactHeadSymbol || row == impactHeadCaller || row == impactHeadTest {
			groups = append(groups, []string{row})
		} else {
			groups[len(groups)-1] = append(groups[len(groups)-1], row)
		}
	}
	return groups
}

func allocateImpactRows(groups [][]string, kept []int, budget int) {
	for progress := true; progress; {
		progress = false
		for i, group := range groups {
			next := kept[i] + 1
			if next < len(group) && len(group[next]) <= budget {
				budget -= len(group[next])
				kept[i]++
				progress = true
			}
		}
	}
}

func impactCount(count, truncated *int) string {
	if count == nil {
		return "null"
	}
	out := strconv.Itoa(*count)
	if truncated != nil && *truncated > 0 {
		out += fmt.Sprintf(" (%d not shown by --limit)", *truncated)
	}
	return out
}

func impactSafe(s string) string {
	if !strings.ContainsAny(s, "\n\r\t") {
		return fence.Safe(s)
	}
	var sb strings.Builder
	sb.Grow(len(s))
	for _, r := range s {
		switch r {
		case '\n':
			sb.WriteString(`\n`)
		case '\r':
			sb.WriteString(`\r`)
		case '\t':
			sb.WriteString(`\t`)
		default:
			sb.WriteRune(r)
		}
	}
	return fence.Safe(sb.String())
}

func appendTOCSection(dir, section string) error {
	path := dir + "/toc.txt"
	raw, err := noblock.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf("could not read %s: %v", path, err)}
	}
	body := string(raw)
	if body != "" && !strings.HasSuffix(body, "\n") {
		body += newline
	}
	body += newline + section
	if werr := atomic.WriteFile(path, []byte(body)); werr != nil {
		return &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf("could not write %s/toc.txt: %v", dir, werr)}
	}
	return nil
}

func impactPresent(dir string) bool {
	_, err := os.Stat(dir + suffixImpact)
	return err == nil
}

func impactArtifactRow(obj *jq.Obj, dir string) {
	if impactPresent(dir) {
		obj.Set("impact.json", dir+suffixImpact)
	}
}

func impactNullString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func impactStringValues(v []string) []any {
	out := make([]any, 0, len(v))
	for _, s := range v {
		out = append(out, s)
	}
	return out
}

func impactNullDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
