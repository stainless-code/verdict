package reportcore

import (
	"fmt"
	"os"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/coverage"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/noblock"
	"github.com/stainless-code/verdict/internal/readcommon"
)

const (
	msgCoverageChunked = "coverage: chunked bundle (%d chunks) — use the chunks[] attestation"
	msgCoverageBasis   = coverage.Basis
	msgCoverageNoStore = "coverage: %d%% of " + msgCoverageBasis + " — no review.json yet"
	msgCoverageHuman   = "coverage: %d%% of " + msgCoverageBasis + " (%d/%d lines, %d files%s)"
	msgCoverageExempt  = ", %d generated exempt"
	msgCoverageUnread  = "unattested:"
	msgCoverageNone    = "unattested: (none)"
	msgCoverageNA      = "coverage: n/a — nothing changed to measure"
	msgCoverageBadJSON = "review.json is not readable JSON: %v"
)

const reviewSuffix = "/review.json"

// RunNextCoverage reports how much of the changed diff the agent attested,
// from the bundle alone.
func RunNextCoverage(req *core.NextRequest) (*core.NextResponse, *core.RefusalError) {
	resp := &core.NextResponse{
		Repo:     req.Repo,
		Pr:       req.Pr,
		At:       req.TimeUTC(),
		Warnings: append([]string{}, req.Warnings...),
	}
	dir, ref := readcommon.ResolveBundleDir(req.RepoRootPath(), req.Pr)
	if ref != nil {
		return resp, ref
	}
	review, ref := loadCoverageReview(dir)
	if ref != nil {
		return resp, ref
	}
	sum, warns, ref := coverage.Evaluate(dir, review, readcommon.Generated)
	resp.Warnings = append(resp.Warnings, warns...)
	if ref != nil {
		return resp, ref
	}
	resp.Coverage = coverageReport(&sum)
	resp.Human = coverageHuman(&sum, review == nil)
	return resp, nil
}

func loadCoverageReview(dir string) (*jq.Obj, *core.RefusalError) {
	raw, err := noblock.ReadFile(dir + reviewSuffix)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, &core.RefusalError{Code: codeReportFailed, Message: core.Msgf("could not read %s%s: %v", dir, reviewSuffix, err)}
	}
	doc, derr := jq.DecodeOrdered(raw)
	if derr != nil {
		return nil, &core.RefusalError{Code: codeReportFailed, Message: core.Msgf(msgCoverageBadJSON, derr)}
	}
	obj, ok := doc.(*jq.Obj)
	if !ok {
		return nil, &core.RefusalError{Code: codeReportFailed, Message: core.Msgf(msgCoverageBadJSON, "not a JSON object")}
	}
	return obj, nil
}

func coverageReport(sum *coverage.Summary) *core.CoverageReport {
	out := &core.CoverageReport{
		Percent:  sum.Percent,
		Attested: sum.Attested,
		Total:    sum.Total,
		Files:    sum.Files,
		Exempt:   sum.Exempt,
		Chunked:  sum.Chunked,
	}
	for _, g := range sum.Unattested {
		out.Unattested = append(out.Unattested, core.CoverageGap{File: g.File, Ranges: g.Ranges})
	}
	if out.Unattested == nil {
		out.Unattested = []core.CoverageGap{}
	}
	return out
}

func incrementalHumanSuffix(sum *coverage.Summary) string {
	if sum.Incremental && sum.PriorLines > 0 {
		return " (incremental)"
	}
	return ""
}

func coverageHuman(sum *coverage.Summary, noReview bool) string {
	var b strings.Builder
	switch {
	case sum.Chunked:
		return fmt.Sprintf(msgCoverageChunked, sum.Chunks)
	case sum.Percent == nil:
		return msgCoverageNA
	case noReview:
		fmt.Fprintf(&b, msgCoverageNoStore, *sum.Percent)
	default:
		exempt := ""
		if sum.Exempt > 0 {
			exempt = fmt.Sprintf(msgCoverageExempt, sum.Exempt)
		}
		fmt.Fprintf(&b, msgCoverageHuman, *sum.Percent, sum.Attested, sum.Total, sum.Files, exempt)
		b.WriteString(incrementalHumanSuffix(sum))
	}
	if len(sum.Unattested) == 0 {
		b.WriteString("\n" + msgCoverageNone)
		return b.String()
	}
	b.WriteString("\n" + msgCoverageUnread)
	for _, g := range sum.Unattested {
		b.WriteString(core.Msgf("\n- %s:%s", g.File, g.Ranges))
	}
	return b.String()
}
