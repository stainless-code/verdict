package report

import (
	"context"
	"fmt"
	"slices"

	"github.com/stainless-code/verdict/internal/cli"
	"github.com/stainless-code/verdict/internal/core"
	reportcore "github.com/stainless-code/verdict/internal/core/report"
	"github.com/stainless-code/verdict/internal/jq"
)

const verbShow = "show"

// RunShow executes `show <owner/repo> <pr> --sig <sig> [--json]`: one full
// finding record.
func RunShow(ctx context.Context, r *cli.Runner, args []string, req Request) int {
	setRentry(r, verbShow, req, args)
	sig, code, done := parseShowFlags(r, args)
	if done {
		return code
	}
	if code, done := r.Canceled(ctx, verbShow); done {
		return code
	}
	inheritedWarnings := len(r.Warnings)
	resp, ref := reportcore.RunShow(ctx, &core.ShowRequest{
		ReadRequest: readRequest(r, req),
		Sig:         sig,
		Warnings:    append([]string{}, r.Warnings...),
	})
	if ref != nil {
		return refuseShow(r, args, req, ref)
	}
	var rec any
	if resp.Item != nil {
		rec = resp.Item.Raw
	}
	if r.JSONMode {
		renderShowJSON(r, req, resp, rec)
		return cli.ExitOK
	}
	for _, warning := range resp.Warnings[inheritedWarnings:] {
		r.Warn(warning)
	}
	if resp.Item == nil {
		fmt.Fprintln(r.Human, "show: sig not in partial results — a miss is not proof of absence")
		return cli.ExitOK
	}
	fmt.Fprint(r.Human, showText(rec))
	fmt.Fprintln(r.Human, core.Msgf("\nevery field: verdict show %s %s --sig %s --json", req.Repo, req.Pr, sig))
	return cli.ExitOK
}

func refuseShow(r *cli.Runner, args []string, req Request, ref *core.RefusalError) int {
	if ref.Code == "missing-sig" {
		setRentry(r, verbShow, req, append(slices.Clone(args), "--sig", "<sig>"))
	}
	return r.Refuse(ref)
}

func renderShowJSON(r *cli.Runner, req Request, resp *core.ShowResponse, rec any) {
	data := jq.NewObj("item", rec, "fix", nil)
	if resp.Fix != nil {
		data.Set("fix", resp.Fix.Wire())
	}
	next := "address via address-reviews mode, then post"
	if resp.Item == nil {
		next = "partial results — a miss is not proof of absence"
	}
	r.Emit(verbShow, req.Repo, req.Pr, resp.At,
		next, resp.Warnings,
		resp.Receipt.Apply(data))
}

func parseShowFlags(r *cli.Runner, args []string) (string, int, bool) {
	sig := ""
	i := 0
	for i < len(args) {
		a := args[i]
		switch a {
		case "--sig":
			v, next, u := cli.FlagValue(args, i, a, "<sig>")
			if u != nil {
				return "", r.ReportUsage(u), true
			}
			sig = v
			i = next + 1
		default:
			return "", r.ReportUsage(&cli.UsageError{Message: core.Msgf("unknown flag '%s' for show (want --sig, --json)", a)}), true
		}
	}
	return sig, 0, false
}
