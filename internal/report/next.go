package report

import (
	"context"
	"fmt"

	"github.com/stainless-code/verdict/internal/cli"
	"github.com/stainless-code/verdict/internal/core"
	reportcore "github.com/stainless-code/verdict/internal/core/report"
	"github.com/stainless-code/verdict/internal/jq"
)

const (
	nextVerb        = "next"
	nextNone        = "none — nothing to act on"
	nextAddress     = "address via address-reviews mode, then post"
	percentComplete = 100
)

// RunNext executes `next <owner/repo> <pr> [--status, --json]`: the
// top-ranked actionable finding plus the command to act on it. The service
// is called directly: the adapter resolved prefs once, so the report run
// behind next carries the same warnings instead of re-resolving them.
func RunNext(ctx context.Context, r *cli.Runner, args []string, req Request) int {
	setRentry(r, nextVerb, req, args)
	statusF, covMode, code, done := parseNextFlags(r, args)
	if done {
		return code
	}
	if code, done := r.Canceled(ctx, nextVerb); done {
		return code
	}
	resp, ref := callNext(ctx, r, req, statusF, covMode)
	if ref != nil {
		r.Warnings = ref.Warnings
		return r.Refuse(ref)
	}
	if resp.StoreUnreadable {
		return nextStoreError(r, resp)
	}
	fmt.Fprintln(r.Human, resp.Human)
	if !r.JSONMode {
		return cli.ExitOK
	}
	return renderNextJSON(r, req, resp, covMode)
}

func callNext(ctx context.Context, r *cli.Runner, req Request, statusF string, covMode bool) (*core.NextResponse, *core.RefusalError) {
	call := &core.NextRequest{
		ReadRequest: readRequest(r, req),
		Status:      statusF,
		Coverage:    covMode,
		Effective:   r.Effective,
		Warnings:    append([]string{}, r.Warnings...),
	}
	if covMode {
		return reportcore.RunNextCoverage(call)
	}
	return reportcore.RunNext(ctx, call)
}

func renderNextJSON(r *cli.Runner, req Request, resp *core.NextResponse, covMode bool) int {
	if covMode {
		r.Emit(nextVerb, req.Repo, req.Pr, resp.At, coverageNextLine(resp.Coverage),
			resp.Warnings, jq.NewObj("coverage", resp.Coverage))
		return cli.ExitOK
	}
	next := nextNone
	if resp.Receipt != nil {
		next = "partial results — a miss is not proof of absence"
	}
	var item any
	if resp.Item != nil {
		next = nextAddress
		item = resp.Item.Wire()
	}
	r.Emit(nextVerb, req.Repo, req.Pr, resp.At, next,
		resp.Warnings, resp.Receipt.Apply(jq.NewObj("item", item)))
	return cli.ExitOK
}

type nextFlags struct {
	status    string
	statusSet bool
	coverage  bool
}

func parseNextFlags(r *cli.Runner, args []string) (string, bool, int, bool) {
	flags, code, done := parseNextArgs(r, args)
	if done {
		return "", false, code, true
	}
	if flags.coverage && flags.statusSet {
		return "", false, r.ReportUsage(&cli.UsageError{Message: "--coverage and --status are mutually exclusive"}), true
	}
	return flags.status, flags.coverage, 0, false
}

func parseNextArgs(r *cli.Runner, args []string) (nextFlags, int, bool) {
	flags := nextFlags{status: statusOpen}
	for i := 0; i < len(args); {
		a := args[i]
		switch a {
		case flagStatus:
			v, next, u := cli.FlagValue(args, i, a, "<status>")
			if u != nil {
				return nextFlags{}, r.ReportUsage(u), true
			}
			flags.status, flags.statusSet, i = v, true, next+1
		case flagCoverage:
			flags.coverage, i = true, i+1
		default:
			return nextFlags{}, r.ReportUsage(&cli.UsageError{Message: core.Msgf(
				"unknown flag '%s' for next (want --status, --coverage, --json)", a)}), true
		}
	}
	return flags, 0, false
}

func coverageNextLine(rep *core.CoverageReport) string {
	switch {
	case rep == nil:
		return "none — nothing to act on"
	case rep.Chunked:
		return "chunks[] is the attestation for this bundle"
	case rep.Percent != nil && *rep.Percent == percentComplete:
		return "coverage complete"
	default:
		return "stamp review.json coverage[] for every changed file, then re-run"
	}
}

func nextStoreError(r *cli.Runner, resp *core.NextResponse) int {
	ref := resp.ReportRefusal
	code := cli.ExitRefused
	if ref != nil {
		code = cli.ExitFor(ref, code)
	}
	if !r.JSONMode {
		fmt.Fprintln(r.Diag, "next: cannot read store (run post or record first)")
		r.WriteRentry()
		return code
	}
	if ref == nil {
		return r.Refuse(&cli.RefusalError{Code: "report-failed", Message: "next: report produced no output"})
	}
	env := core.RenderEnvelope(nextVerb, r.Repo, r.Pr, resp.At, "",
		ref.Warnings, nil, &core.SchemaError{
			Code:    ref.Code,
			Message: ref.Message + "\n" + core.RefusalHint(ref),
		})
	fmt.Fprint(r.Out, jq.PrettyOrdered(env))
	r.WriteRentry()
	return code
}
