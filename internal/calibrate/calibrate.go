// Package calibrate is the calibrate verb's CLI adapter: argv parsing, one
// call into the calibratecore service, warning routing, envelope
// rendering, and exit mapping. Domain logic lives in internal/core/calibrate.
package calibrate

import (
	"context"
	"fmt"
	"strings"

	"github.com/stainless-code/verdict/internal/cli"
	"github.com/stainless-code/verdict/internal/core"
	calibratecore "github.com/stainless-code/verdict/internal/core/calibrate"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/readcommon"
)

// Request wires a calibrate run.
type Request = readcommon.Request

// Run executes `calibrate <owner/repo> <pr> [--probe ...] [--json]`,
// returning the exit code.
func Run(ctx context.Context, r *cli.Runner, args []string, req Request) int {
	st, code, done := parseFlags(r, args)
	if done {
		return code
	}
	if code, done := r.Canceled(ctx, "calibrate"); done {
		return code
	}
	if msg := st.validationMessage(); msg != "" {
		return usage(r, msg)
	}
	resp, ref := calibratecore.Run(ctx, calibrateRequest(r, req, st))
	if ref != nil {
		return r.Refuse(ref)
	}
	r.Warnings = resp.Warnings
	r.Emit("calibrate", req.Repo, req.Pr, resp.At, resp.Next,
		resp.Warnings, resp.Data.Wire())
	return 0
}

func calibrateRequest(r *cli.Runner, req Request, st flagState) *calibratecore.Request {
	read := r.Read(req, coreexec.Runner{})
	return &calibratecore.Request{
		ReadRequest: read,
		Reactions:   st.reactions, ReactionReason: st.reason,
		Probe:     st.probe,
		Specs:     st.specs,
		JudgeFile: st.judgeFile,
		Warnings:  append([]string{}, r.Warnings...),
	}
}

type flagState struct {
	reason    string
	judgeFile string
	specs     []string
	probe     bool
	reactions bool
}

func parseFlags(r *cli.Runner, args []string) (flagState, int, bool) {
	var st flagState
	i := 0
	for i < len(args) {
		next, code, done := parseArg(r, &st, args, i)
		if done {
			return flagState{}, code, true
		}
		i = next
	}
	return st, 0, false
}

func parseArg(r *cli.Runner, st *flagState, args []string, i int) (int, int, bool) {
	a := args[i]
	switch {
	case a == "--reactions":
		st.reactions = true
		return i + 1, 0, false
	case a == "--reaction-reason":
		v, next, u := cli.FlagValue(args, i, "--reaction-reason", "TEXT")
		if u != nil {
			return 0, r.ReportUsage(u), true
		}
		st.reason = v
		return next + 1, 0, false
	case a == "--probe":
		st.probe = true
		return i + 1, 0, false
	case a == "--judge":
		return takeJudge(st, r, args, i)
	case strings.HasPrefix(a, "--judge="):
		return takeJudgeEq(st, r, strings.TrimPrefix(a, "--judge="), i)
	case a == "--judge-file":
		return takeJudgeFile(st, r, args, i)
	case strings.HasPrefix(a, "--judge-file="):
		return takeJudgeFileEq(st, r, strings.TrimPrefix(a, "--judge-file="), i)
	default:
		return 0, usage(r, fmt.Sprintf("unknown flag '%s' for calibrate (want --probe, --judge, --judge-file, --json)", a)), true
	}
}

func usage(r *cli.Runner, msg string) int {
	return r.ReportUsage(&cli.UsageError{Message: core.Msgf("%s", msg)})
}

const (
	judgeWant     = "SIG:VERDICT[:HELPFUL]"
	judgeFileWant = "PATH"
)

func takeJudge(st *flagState, r *cli.Runner, args []string, i int) (int, int, bool) {
	v, next, u := cli.FlagValue(args, i, "--judge", judgeWant)
	if u == nil && v == "" {
		u = cli.MissingValue("--judge", judgeWant)
	}
	if u != nil {
		return 0, r.ReportUsage(u), true
	}
	st.specs = append(st.specs, v)
	return next + 1, 0, false
}

func takeJudgeEq(st *flagState, r *cli.Runner, value string, i int) (int, int, bool) {
	if value == "" {
		return 0, usage(r, "empty value for --judge (want SIG:VERDICT[:HELPFUL])"), true
	}
	st.specs = append(st.specs, value)
	return i + 1, 0, false
}

func takeJudgeFile(st *flagState, r *cli.Runner, args []string, i int) (int, int, bool) {
	v, next, u := cli.FlagValue(args, i, "--judge-file", judgeFileWant)
	if u == nil && v == "" {
		u = cli.MissingValue("--judge-file", judgeFileWant)
	}
	if u != nil {
		return 0, r.ReportUsage(u), true
	}
	if st.judgeFile != "" {
		return 0, usage(r, "duplicate --judge-file (pass one fragment)"), true
	}
	st.judgeFile = v
	return next + 1, 0, false
}

func takeJudgeFileEq(st *flagState, r *cli.Runner, value string, i int) (int, int, bool) {
	if value == "" {
		return 0, usage(r, "empty value for --judge-file (want PATH)"), true
	}
	if st.judgeFile != "" {
		return 0, usage(r, "duplicate --judge-file (pass one fragment)"), true
	}
	st.judgeFile = value
	return i + 1, 0, false
}

func (st flagState) validationMessage() string {
	if st.reactions && st.probe {
		return "--reactions and --probe are mutually exclusive"
	}
	if st.reason != "" && !st.reactions {
		return "--reaction-reason needs --reactions"
	}
	if !st.probe && (len(st.specs) > 0 || st.judgeFile != "") {
		return "--judge and --judge-file need --probe (judgments only merge on a probe run)"
	}
	return ""
}
