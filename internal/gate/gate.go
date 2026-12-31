// Package gate is the gate verb's CLI adapter: argv parsing, one composed
// report-core call, and the gate's own exit table (0 pass, 1 gate failed or
// unknown, 2 usage, 3 tool error). Domain logic lives in internal/core/report,
// which already evaluates every dimension; gate only composes them.
package gate

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/cli"
	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	panelcore "github.com/stainless-code/verdict/internal/core/panel"
	reportcore "github.com/stainless-code/verdict/internal/core/report"
	"github.com/stainless-code/verdict/internal/core/risk"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/untrusted"
)

// Request wires a gate run.
type Request = readcommon.Request

const (
	liveStrict       = "strict"
	statusPass       = "pass"
	statusFail       = "fail"
	statusSkip       = "skip"
	statusUnknown    = "unknown"
	idFindings       = "findings"
	idHead           = "head"
	idLive           = "live_threads"
	idCompliance     = "compliance"
	idSpec           = "spec"
	idEvidence       = "evidence"
	idRisk           = "risk"
	flagMaxSeverity  = "--max-severity"
	flagRequireHE    = "--require-head"
	flagLive         = "--live"
	flagCoverage     = "--coverage"
	flagMaxRisk      = "--max-risk"
	flagCategory     = "--category"
	coverageWarn     = "warn"
	idCoverage       = "coverage"
	idWidth          = 12
	actionFindings   = "address or triage the open findings"
	actionUnfinished = "run the review again with verdict run and let it end, then record it with verdict record"
	actionResume     = "finish the incomplete execution with the same verdict run command plus --resume, then re-run record"
	actionCross      = "review again with verdict run and record, so that a second reviewer can confirm the findings"
	actionMissing    = "review + post the fetched HEAD"
	actionCoverage   = "attest the unattested ranges in review.json (coverage[], or every " +
		"chunk in chunks[] when the bundle is chunked), then re-record or re-post"
	actionRisk        = "resolve the open findings that raise the reported risk, or re-record a lower risk claim"
	actionRiskUnknown = "record a risk claim in review.json (risk: low|medium|high|critical), then re-record"
)

// DefaultLive is the --live posture a gate run starts from.
const DefaultLive = "auto"

const categoryWant = "logic|edge-case|security|performance|accidental-commit|style|docs|other"

// DefaultCoverage is the --coverage posture a gate run starts from.
const DefaultCoverage = "require"

// Run executes `gate <owner/repo> <pr> [flags]`, returning the exit code.
func Run(ctx context.Context, r *cli.Runner, args []string, req Request) int {
	r.Repo, r.Pr = req.Repo, req.Pr
	flags, code, done := parseFlags(r, args)
	if done {
		return code
	}
	if code, done := r.Canceled(ctx, "gate"); done {
		return code
	}
	resp, ref := reportcore.Run(ctx, gateRequest(r, req, &flags))
	if ref != nil {
		return r.RefuseExit(ref, cli.ExitBroke)
	}
	r.Warnings = resp.Warnings
	emit(r, req, resp)
	if resp.GateFailed {
		return cli.ExitRefused
	}
	return cli.ExitOK
}

func gateRequest(r *cli.Runner, req Request, flags *reportcore.Flags) *reportcore.Request {
	var cmdr core.Commander = coreexec.Runner{}
	if req.Runtime != nil && req.Commander != nil {
		cmdr = req.Commander
	}
	read := r.Read(req, cmdr)
	return &reportcore.Request{
		ReadRequest: read,
		Flags:       *flags,
		Effective:   r.Effective,
		Warnings:    append([]string{}, r.Warnings...),
	}
}

func emit(r *cli.Runner, req Request, resp *reportcore.Response) {
	gate := resp.Gate
	r.HumanLines(gateLines(gate))
	if r.JSONMode {
		r.Emit("gate", req.Repo, req.Pr, resp.At, gateNext(gate),
			resp.Warnings, gate.Wire())
		return
	}
	r.HumanLines(resp.Blocking)
	// The hint names the way to close a finding in the requested tier.
	if resp.Dismiss != "" && gate.Close == "" {
		fmt.Fprintln(r.Human, resp.Dismiss)
	}
	if hint := gateHint(gate); hint != "" {
		fmt.Fprintln(r.Human, core.Msgf("try: %s", hint))
	}
}

func gateLines(gate *core.ReportGate) []string {
	lines := make([]string, 0, len(gate.Dimensions)+2)
	for _, dim := range gate.Dimensions {
		lines = append(lines, fmt.Sprintf("gate: %-*s %s  %s", idWidth, dim.ID, dim.Status, untrusted.Line(dim.Detail)))
	}
	verdict := "gate: PASS"
	if gate.Note != "" {
		verdict += " — " + untrusted.Line(gate.Note)
	}
	if gate.Unreviewed != "" {
		joint := ", but "
		if gate.Note != "" {
			joint = "; "
		}
		verdict += joint + untrusted.Line(gate.Unreviewed)
	}
	if !gate.Passed {
		verdict = "gate: FAIL (" + gateTally(gate) + ")"
	}
	lines = append(lines, verdict)
	if skipped := gateSkipped(gate); skipped != "" {
		lines = append(lines, "gate: skipped "+skipped)
	}
	return lines
}

func gateTally(gate *core.ReportGate) string {
	counts := map[string]int{}
	for _, dim := range gate.Dimensions {
		counts[dim.Status]++
	}
	var parts []string
	for _, status := range []string{statusFail, statusUnknown, statusPass, statusSkip} {
		if counts[status] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", counts[status], status))
		}
	}
	return strings.Join(parts, ", ")
}

func gateSkipped(gate *core.ReportGate) string {
	var ids []string
	for _, dim := range gate.Dimensions {
		if dim.Status == statusSkip {
			ids = append(ids, dim.ID)
		}
	}
	return strings.Join(ids, ", ")
}

func gateHint(gate *core.ReportGate) string {
	actions := gateActions(gate)
	if len(actions) == 0 {
		return ""
	}
	return strings.Join(actions, ", then ") + ", then re-run gate"
}

func gateNext(gate *core.ReportGate) string {
	actions := gateActions(gate)
	if len(actions) == 0 {
		return "none — every requested dimension passed"
	}
	return strings.Join(actions, ", then ")
}

// findingsAction says how a finding is closed. A fix alone closes none, and a
// decision made before the fix was reviewed is about the old code.
func findingsAction(gate *core.ReportGate) string {
	if gate.Close == "" {
		return actionFindings
	}
	if gate.Contested {
		return "decide on the finding that no second reviewer confirmed: review again with verdict run and record, or close it with " +
			gate.Close + " (or --status false-positive)"
	}
	return actionFindings + ": fix, review the fix (fetch, run, record), then close it with " + gate.Close +
		" (or --status false-positive when it is no real problem) — a fix alone closes nothing"
}

func gateActions(gate *core.ReportGate) []string {
	actions := make([]string, 0, len(gate.Dimensions)+1)
	if action := stoppedAction(gate); action != "" {
		actions = append(actions, action)
	}
	for _, dim := range gate.Dimensions {
		if coveredElsewhere(gate, dim) {
			continue
		}
		if action := actionFor(gate, dim); action != "" && !slices.Contains(actions, action) {
			actions = append(actions, action)
		}
	}
	return actions
}

// actionFor is the dimension's usual advice, unless the gate knows better.
func actionFor(gate *core.ReportGate, dim core.GateDimension) string {
	action := gateAction(gate, dim)
	switch {
	case action != "" && dim.ID == idFindings:
		return findingsAction(gate)
	case action != "" && dim.ID == idHead && gate.HeadAction != "":
		return gate.HeadAction
	case dim.ID != idEvidence || dim.Status != statusFail || !gate.CrossOnly:
		return action
	case gate.Close != "":
		return ""
	}
	return actionCross
}

func stoppedAction(gate *core.ReportGate) string {
	switch {
	case gate.Running:
		return "wait until the review that is running has ended, or, if it was killed, " + actionUnfinished
	case gate.Unfinished != "":
		return actionUnfinished
	case gate.Resume:
		return actionResume
	case gate.Blocked != "":
		return "restore the input a resume reads (" + gate.Blocked + ")"
	case gate.Restart != "":
		return "re-run the same verdict run command without --resume (the execution cannot be resumed: " +
			gate.Restart + "), then re-run record"
	}
	return ""
}

// coveredElsewhere reports a dimension whose failure another action repairs.
func coveredElsewhere(gate *core.ReportGate, dim core.GateDimension) bool {
	switch dim.ID {
	case idFindings:
		return stoppedAction(gate) != ""
	case idSpec:
		return stoppedAction(gate) != "" && dim.Status == statusUnknown
	case idEvidence:
		return stoppedAction(gate) != "" || gate.EvidenceIsSpec
	}
	return false
}

func gateAction(gate *core.ReportGate, dim core.GateDimension) string {
	if try := gate.Try[dim.ID]; try != "" && dim.Status == statusUnknown {
		return try
	}
	action, ok := gateActionsByID[dim.ID]
	if !ok {
		return ""
	}
	return action(dim.Status)
}

var gateActionsByID = map[string]func(status string) string{
	idFindings: func(status string) string {
		if status == statusPass {
			return ""
		}
		return actionFindings
	},
	idHead: func(status string) string {
		switch status {
		case statusUnknown:
			return actionMissing
		case statusFail:
			return "post a review for the fetched HEAD"
		}
		return ""
	},
	idLive: func(status string) string {
		switch status {
		case statusFail:
			return "resolve or reply to the live threads"
		case statusUnknown:
			return "restore the network or re-run with --live skip"
		}
		return ""
	},
	idCompliance: func(status string) string {
		switch status {
		case statusFail:
			return "clear the compliance blockers"
		case statusUnknown:
			return "record the compliance evidence the warnings name"
		}
		return ""
	},
	idCoverage: func(status string) string {
		switch status {
		case statusFail:
			return actionCoverage
		case statusUnknown:
			return "attest coverage for the fetched HEAD (post or record)"
		}
		return ""
	},
	idSpec: func(status string) string {
		switch status {
		case statusPass:
			return ""
		case statusUnknown:
			return panelcore.SpecSplit
		}
		return panelcore.SpecFix
	},
	idRisk: func(status string) string {
		switch status {
		case statusFail:
			return actionRisk
		case statusUnknown:
			return actionRiskUnknown
		}
		return ""
	},
	idEvidence: func(status string) string {
		switch status {
		case statusFail:
			return "fix the evidence gaps in review.json and re-run record"
		case statusUnknown:
			return "record an evidence receipt for the fetched HEAD (verdict record)"
		}
		return ""
	},
}

func parseFlags(r *cli.Runner, args []string) (reportcore.Flags, int, bool) {
	flags := reportcore.Flags{Live: DefaultLive, Coverage: DefaultCoverage}
	gated := false
	i := 0
	for i < len(args) {
		consumed, code, done := parseFlag(r, &flags, &gated, args, i)
		if done {
			return flags, code, true
		}
		i += consumed
	}
	if !gated {
		return flags, r.ReportUsage(&cli.UsageError{Message: "gate needs at least one dimension " +
			"(want --max-severity critical|important|informational, --require-head, or --max-risk low|medium|high|critical; " +
			"--live only sets the offline posture)"}), true
	}
	if flags.Category != "" && flags.Check == "" {
		return flags, r.ReportUsage(&cli.UsageError{Message: "--category narrows --max-severity; " +
			"pass a tier with it (a category alone gates nothing)"}), true
	}
	r.RouteHuman()
	return flags, 0, false
}

func parseFlag(r *cli.Runner, flags *reportcore.Flags, gated *bool, args []string, i int) (int, int, bool) {
	switch args[i] {
	case flagRequireHE:
		flags.Completeness = true
		*gated = true
		return 1, 0, false
	case flagMaxSeverity, flagLive, flagCoverage, flagMaxRisk, flagCategory:
		return parseValueFlag(r, flags, gated, args, i)
	default:
		return 0, r.ReportUsage(&cli.UsageError{Message: core.Msgf(
			"unknown flag '%s' for gate (want --max-severity, --require-head, --max-risk, "+
				"--category, --live, --coverage, --json)", args[i])}), true
	}
}

func parseValueFlag(r *cli.Runner, flags *reportcore.Flags, gated *bool, args []string, i int) (int, int, bool) {
	name := args[i]
	want := "auto|strict|skip"
	switch name {
	case flagMaxSeverity:
		want = "critical|important|informational"
	case flagCoverage:
		want = "require|warn"
	case flagMaxRisk:
		want = "low|medium|high|critical"
	case flagCategory:
		want = categoryWant
	}
	v, next, u := cli.FlagValue(args, i, name, want)
	if u != nil {
		return 0, r.ReportUsage(u), true
	}
	switch name {
	case flagMaxSeverity:
		return applyTier(r, flags, gated, v, next-i+1)
	case flagCoverage:
		return applyCoverage(r, flags, v, next-i+1)
	case flagMaxRisk:
		return applyMaxRisk(r, flags, gated, v, next-i+1)
	case flagCategory:
		return applyCategory(r, flags, v, next-i+1)
	}
	return applyLive(r, flags, v, next-i+1)
}

func applyTier(r *cli.Runner, flags *reportcore.Flags, gated *bool, v string, consumed int) (int, int, bool) {
	if !core.ValidTier(v) {
		return 0, r.ReportUsage(&cli.UsageError{Message: core.Msgf(
			"unknown --max-severity tier '%s' for gate (want critical|important|informational)", v)}), true
	}
	flags.Check = v
	*gated = true
	return consumed, 0, false
}

func applyCategory(r *cli.Runner, flags *reportcore.Flags, v string, consumed int) (int, int, bool) {
	if !core.ValidCategory(v) {
		return 0, r.ReportUsage(&cli.UsageError{Message: core.Msgf(
			"unknown --category '%s' for gate (want %s)", v, categoryWant)}), true
	}
	flags.Category = v
	return consumed, 0, false
}

func applyMaxRisk(r *cli.Runner, flags *reportcore.Flags, gated *bool, v string, consumed int) (int, int, bool) {
	if !risk.ValidLevel(v) {
		return 0, r.ReportUsage(&cli.UsageError{Message: core.Msgf(
			"unknown --max-risk level '%s' for gate (want low|medium|high|critical)", v)}), true
	}
	flags.MaxRisk = v
	*gated = true
	return consumed, 0, false
}

func applyLive(r *cli.Runner, flags *reportcore.Flags, v string, consumed int) (int, int, bool) {
	if !validLive(v) {
		return 0, r.ReportUsage(&cli.UsageError{Message: core.Msgf(
			"unknown --live posture '%s' for gate (want auto|strict|skip)", v)}), true
	}
	flags.Live = v
	return consumed, 0, false
}

func applyCoverage(r *cli.Runner, flags *reportcore.Flags, v string, consumed int) (int, int, bool) {
	if !validCoverage(v) {
		return 0, r.ReportUsage(&cli.UsageError{Message: core.Msgf(
			"unknown --coverage posture '%s' for gate (want require|warn)", v)}), true
	}
	flags.Coverage = v
	return consumed, 0, false
}

func validLive(s string) bool {
	switch s {
	case DefaultLive, liveStrict, "skip":
		return true
	default:
		return false
	}
}

func validCoverage(s string) bool {
	return s == DefaultCoverage || s == coverageWarn
}
