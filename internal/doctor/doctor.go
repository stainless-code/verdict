// Package doctor is the doctor verb's CLI adapter: argv parsing, one call
// into the doctorcore service, warning routing, envelope rendering, and
// exit mapping. Domain logic lives in internal/core/doctor.
package doctor

import (
	"context"
	"fmt"
	"time"

	"github.com/stainless-code/verdict/internal/cli"
	"github.com/stainless-code/verdict/internal/core"
	doctorcore "github.com/stainless-code/verdict/internal/core/doctor"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/readcommon"
)

// Request wires a doctor run.
type Request = readcommon.Request

// Run executes `doctor [--provider <name>] [--json]`, returning the exit code.
func Run(ctx context.Context, r *cli.Runner, args []string, req Request) int {
	provider, code, done := parseFlags(r, args)
	if done {
		return code
	}
	if code, done := r.Canceled(ctx, "doctor"); done {
		return code
	}
	now := runTime(r)
	writeStamp(r, now)
	resp, ref := doctorcore.Run(ctx, doctorRequest(r, req, now, provider))
	if ref != nil {
		return r.Refuse(ref)
	}
	r.Warnings = resp.Warnings
	writeResponse(r, resp)
	if resp.Healthy {
		return 0
	}
	return 1
}

func writeStamp(r *cli.Runner, now time.Time) {
	if r.JSONMode {
		return
	}
	fmt.Fprint(r.Human, core.Msgf("doctor @ %s\n", core.NowUTC(now)))
}

func writeResponse(r *cli.Runner, resp *doctorcore.Response) {
	if r.JSONMode {
		r.Emit("doctor", "", "", resp.At, resp.Next,
			resp.Warnings, resp.Data.Wire())
		return
	}
	ok, warn, fail := resp.Data.Counts()
	verdict := "unhealthy"
	if resp.Healthy {
		verdict = "healthy"
	}
	fmt.Fprint(r.Human, core.Msgf("Summary: %s — %d ok, %d warn, %d fail\n", verdict, ok, warn, fail))
}

func runTime(r *cli.Runner) time.Time {
	if r.Now == nil {
		return time.Now()
	}
	return r.Now()
}

func doctorRequest(r *cli.Runner, req Request, now time.Time, provider string) *doctorcore.Request {
	read := r.Read(req, coreexec.Runner{})
	read.Now = func() time.Time { return now }
	return &doctorcore.Request{
		ReadRequest: read,
		Provider:    provider,
		Warnings:    append([]string{}, r.Warnings...),
	}
}

func parseFlags(r *cli.Runner, args []string) (string, int, bool) {
	provider := ""
	for i := 0; i < len(args); i++ {
		switch a := args[i]; a {
		case "--provider":
			v, next, u := cli.FlagValue(args, i, a, "<name>")
			if u != nil {
				return "", r.ReportUsage(u), true
			}
			provider, i = v, next
		default:
			return "", r.ReportUsage(&cli.UsageError{Message: core.Msgf(
				"unknown flag '%s' for doctor (want --provider <name>, --json)", a)}), true
		}
	}
	return provider, 0, false
}
