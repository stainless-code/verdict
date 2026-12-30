package reportcore

import (
	"context"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/shellquote"
)

// RunNext returns the top-ranked actionable finding plus the command to act
// on it.
func RunNext(ctx context.Context, req *core.NextRequest) (*core.NextResponse, *core.RefusalError) {
	statusF := orDefault(req.Status, statusOpen)
	resp := &core.NextResponse{
		Repo:     req.Repo,
		Pr:       req.Pr,
		At:       req.TimeUTC(),
		Status:   statusF,
		Warnings: req.Warnings,
	}
	if !validStatus(statusF) {
		resp.StoreUnreadable = true
		return resp, nil
	}
	reportResp, ref := Run(ctx, &Request{
		ReadRequest: req.ReadRequest,
		Flags:       Flags{Status: statusF, Kind: statusAll, Live: liveAuto},
		Effective:   req.Effective,
		Warnings:    req.Warnings,
	})
	if ref != nil {
		resp.StoreUnreadable = true
		resp.ReportRefusal = ref
		//nolint:nilerr // the report refusal is classified into the response, not returned
		return resp, nil
	}
	resp.Receipt = reportResp.Data.Receipt.ForResult(min(len(reportResp.Data.Items), 1))
	if len(reportResp.Data.Items) == 0 {
		resp.Human = "next: none " + statusF + " — nothing to act on"
		if resp.Receipt != nil {
			resp.Human = "next: no matching finding in partial results — a miss is not proof of absence"
		}
		return resp, nil
	}
	top := reportResp.Data.Items[0]
	resp.Item = &top
	resp.Human = nextTopLines(&top, req.Repo, req.Pr)
	return resp, nil
}

// nextTopLines names the finding and a command that works on every bundle, a
// local one included.
func nextTopLines(top *core.FindingItem, repo, pr string) string {
	entry := any(top.Raw)
	target := shellquote.Arg(repo) + " " + shellquote.Arg(pr) + " --sig " + sigOf(top)
	lines := []string{core.Msgf("next: [%s] %s", statusOf(top), readcommon.FindingLine(entry))}
	if statusOf(top) == statusOpen && readcommon.KindOf(entry) == kindInline {
		lines = append(lines, "to fix it, give your agent what this prints: verdict fix "+target)
	} else {
		lines = append(lines, "all of it: verdict show "+target)
	}
	if statusOf(top) == statusOpen {
		lines = append(lines, readcommon.DismissLine([]any{entry}, repo, pr))
	}
	return strings.Join(lines, "\n")
}

func sigOf(top *core.FindingItem) string {
	if top.Raw == nil {
		return jq.Str(top.Sig)
	}
	if sig, ok := readcommon.FieldOf(top.Raw, "sig").(string); ok {
		return readcommon.Prefix(sig)
	}
	return jq.Str(readcommon.FieldOf(top.Raw, "sig"))
}

func statusOf(top *core.FindingItem) string {
	if top.Raw == nil {
		return jq.Str(top.Status)
	}
	return jq.Str(readcommon.FieldOf(top.Raw, "status"))
}

func validStatus(s string) bool {
	switch s {
	case statusAll, statusOpen, "addressed", "deferred", "wont-fix", "false-positive":
		return true
	default:
		return false
	}
}
