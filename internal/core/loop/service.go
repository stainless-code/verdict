// Package loopcore is the self-review loop's domain service: bounded rounds of
// fetch-local, review, record, and gate, with an agent fix phase between a
// failed gate and the next round. It never publishes; the agent's fixes land
// in the working tree only.
package loopcore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"math/big"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/reviewflow"
	runcore "github.com/stainless-code/verdict/internal/core/run"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/spend"
	"github.com/stainless-code/verdict/internal/storepath"
)

const (
	verbName         = "verdict"
	codeBadFlags     = "bad-flags"
	codeCanceled     = "canceled"
	msgCanceled      = "canceled before loop completed"
	codeAgentFailed  = "agent-failed"
	codeAgentTimeout = "agent-timeout"

	codeBudgetUnknown      = "budget-unknown"
	codeBudgetUnpriceable  = "budget-unpriceable"
	codeSpendCapped        = "spend-capped"
	codeSandboxUnavailable = "sandbox-unavailable"
	maxRounds              = 20
	reviewAttempts         = 2
	findersOne             = "1"
	gateCoverage           = "require"
	gateLive               = "skip"
	verifyCapS             = 300
	namePrefix             = "loop-"
	localPrefix            = "local-"
	idHashLen              = 6
	stampLayout            = "20060102T150405Z"
	patchFile              = "patch.json"
	fixCostFile            = "fix-cost.json"
	findingsFile           = "findings.json"
	summaryFile            = "summary.json"
	dirMode                = 0o755
	fileMode               = 0o644
	floatBits              = 64
	statusOpen             = "open"
)

const defaultFixPrompt = "Self-review loop — fix phase. A review of this working tree is " +
	"recorded in the findings file named below: fix every finding whose status is \"open\". " +
	"Edit the working tree only — do not commit, stage, push, or open a pull request, and " +
	"change nothing under .verdict/ except the patch.json and fix-cost.json named below. " +
	"To prove a fix, write that patch.json as {\"verifyCmd\": \"<one command that exercises " +
	"the fix>\"}: the loop runs `verdict verify` on it after you exit and keeps the receipt. " +
	"Before you exit, report your own spend for this fix as {\"est_usd\": <dollars>} in the " +
	"fix-cost.json named below; the loop reads it when your CLI's own output carries no cost. " +
	"The next round fetches the working tree again and reviews your fixes from scratch."

// Request is one loop invocation, resolved by the adapter.
type Request struct { //nolint:govet // field grouping documents the request surface
	// Flow carries what every composed service shares.
	Flow *reviewflow.Flow
	// RepoRoot is the reviewed checkout the agent works in.
	RepoRoot string
	// Repo is the owner/repo the bundles are recorded under.
	Repo  string
	Agent string
	// MaxRounds is the round ceiling (>= 1).
	MaxRounds int
	// Timeout is the wall-clock limit every phase and spawn shares.
	Timeout time.Duration
	// MaxCostUSD is the exact decimal ceiling on the summed round costs; ""
	// sets none.
	MaxCostUSD string
	// Output is the new receipts directory; "" writes under .verdict/loop.
	Output string
	// FixPrompt replaces the built-in fix instructions when non-empty.
	FixPrompt string
	// AgentArgs is the operator's `--` tail, which takes only the agent's
	// model flag.
	AgentArgs []string
	// MaxSeverity is the gate's --max-severity.
	MaxSeverity string
	// Print renders the plan and spawns nothing.
	Print bool
	// VerifySandboxNetworkOnly and VerifyNoSandbox opt the verify step out of
	// its full sandbox; they are mutually exclusive.
	VerifySandboxNetworkOnly bool
	VerifyNoSandbox          bool
	// AllowUnsandboxedReview runs the review step without verdict's OS
	// sandbox.
	AllowUnsandboxedReview bool
	// AllowAgentTooling is run's --allow-agent-tooling for the review step.
	AllowAgentTooling bool
	// AllowAgentShell is run's --allow-agent-shell for the review step.
	AllowAgentShell bool
}

// Response carries the loop outcome for the adapter.
type Response struct {
	At       string
	Data     *Data
	Next     string
	Warnings []string
}

type loop struct { //nolint:govet // request first: the service reads one invocation
	req      *Request
	ph       phases
	started  time.Time
	deadline time.Time
	runID    string
	output   string
	spent    *big.Rat
	known    bool
	blind    *Refusal
	data     *Data
	warnings []string
}

// Run executes `loop <owner/repo> --agent <name> [limits]`.
func Run(ctx context.Context, req *Request) (*Response, *core.RefusalError) {
	return run(ctx, req, &flowPhases{req: req})
}

func (lp *loop) follow(ph phases) {
	lp.ph = ph
	if flow, ok := ph.(*flowPhases); ok {
		flow.spentOut = lp.spentOut
	}
}

// spentOut answers a launch inside a round: the check between two rounds
// comes too late for the repair of a review that already took the ceiling.
func (lp *loop) spentOut(spent spend.MTD) *core.RefusalError {
	if lp.overCostWith(spent) {
		return &core.RefusalError{Code: codeSpendCapped, Message: core.Msgf("the launches so far reached --max-cost-usd %s, "+
			"so the agent was not started again", lp.req.MaxCostUSD)}
	}
	if blind := lp.unmeasurable(len(lp.data.Rounds)+1, spent); blind != nil {
		return &core.RefusalError{Code: blind.Code, Message: core.Msgf("%s", core.Trusted(blind.Message))}
	}
	return nil
}

func run(ctx context.Context, req *Request, ph phases) (*Response, *core.RefusalError) {
	if ref := validate(req); ref != nil {
		return nil, ref
	}
	lp := newLoop(req)
	lp.follow(ph)
	if req.VerifyNoSandbox {
		lp.warn("--no-sandbox: verify runs the fix agent's own command unsandboxed, as you")
	}
	plan, ref := lp.plan(ctx)
	if ref != nil {
		return nil, ref
	}
	prices := runcore.Prices(req.Flow.Env)
	req.Flow.Prices = &prices
	if ref := lp.refuseUnpriceable(); ref != nil {
		return nil, ref
	}
	lp.data.Plan = plan
	if req.Print {
		lp.data.Stop = StopPlanned
		return lp.response(), nil
	}
	if ref := lp.createOutput(); ref != nil {
		return nil, ref
	}
	lp.rounds(ctx)
	lp.data.ElapsedMS = lp.now().Sub(lp.started).Milliseconds()
	lp.data.CostUSD = lp.costTotal()
	if ref := lp.writeReceipt(summaryFile, lp.data); ref != nil {
		return nil, ref
	}
	return lp.response(), nil
}

func validate(req *Request) *core.RefusalError {
	switch {
	case req.Flow == nil || req.Flow.Runtime == nil:
		return &core.RefusalError{Code: codeBadFlags, Message: "loop needs a runtime"}
	case req.Agent == "":
		return &core.RefusalError{Code: codeBadFlags, Message: "loop needs --agent <name> (any name from " +
			"`verdict run`'s agent table or your settings.json agents)"}
	case req.MaxRounds < 1 || req.MaxRounds > maxRounds:
		return &core.RefusalError{Code: codeBadFlags, Message: core.Msgf(
			"--max-rounds must be a whole number from 1 to %d", maxRounds)}
	case req.Timeout <= 0:
		return &core.RefusalError{Code: codeBadFlags, Message: "--timeout must be a positive duration"}
	case req.VerifyNoSandbox && req.VerifySandboxNetworkOnly:
		return &core.RefusalError{Code: codeBadFlags, Message: "--no-sandbox and --sandbox-network-only are " +
			"mutually exclusive (pick one posture for the verify step)"}
	case req.MaxCostUSD != "" && !positiveDecimal(req.MaxCostUSD):
		return &core.RefusalError{Code: codeBadFlags, Message: core.Msgf(
			"--max-cost-usd must be a positive dollar amount, got '%s'", req.MaxCostUSD)}
	}
	return validateGate(req)
}

func validateGate(req *Request) *core.RefusalError {
	if !slices.Contains(maxSeverities, req.MaxSeverity) {
		return &core.RefusalError{Code: codeBadFlags, Message: core.Msgf(
			"--max-severity must be critical, important, or informational, got '%s'", req.MaxSeverity)}
	}
	if bad, ok, allowed := runcore.LoopArgs(req.Agent, req.Flow.Agents, req.AgentArgs); !ok {
		want := "no agent arguments for " + req.Agent
		if len(allowed) > 0 {
			want = "only " + strings.Join(allowed, ", ") + " <value>"
		}
		return &core.RefusalError{Code: codeBadFlags, Message: core.Msgf("loop's agent arguments take %s, "+
			"got '%s': they also reach the review of untrusted content, so anything that could decide the "+
			"agent's tools or permissions is refused", want, bad)}
	}
	return nil
}

func positiveDecimal(s string) bool {
	if !spend.ValidLimit(s) {
		return false
	}
	v, err := strconv.ParseFloat(s, floatBits)
	return err == nil && v > 0 && !math.IsInf(v, 0)
}

func newLoop(req *Request) *loop {
	started := time.Now()
	if req.Flow.Now != nil {
		started = req.Flow.Now()
	}
	output := req.Output
	if output == "" {
		output = filepath.Join(req.RepoRoot, config.VerdictDir, config.LoopDirName, started.UTC().Format(stampLayout))
	}
	data := &Data{
		Agent:       req.Agent,
		MaxRounds:   req.MaxRounds,
		MaxSeverity: req.MaxSeverity,
		TimeoutS:    int(math.Ceil(req.Timeout.Seconds())),
		MaxCostUSD:  decimalNumber(req.MaxCostUSD),
		Rounds:      []Round{},
		Plan:        []PlanStep{},
	}
	return &loop{
		req:      req,
		started:  started,
		deadline: started.Add(req.Timeout),
		runID:    runID(started, output),
		output:   output,
		spent:    new(big.Rat),
		data:     data,
	}
}

func runID(started time.Time, output string) string {
	sum := sha256.Sum256([]byte(output))
	return strings.ToLower(started.UTC().Format(stampLayout)) + "-" + hex.EncodeToString(sum[:])[:idHashLen]
}

func (lp *loop) now() time.Time {
	if lp.req.Flow.Now == nil {
		return time.Now()
	}
	return lp.req.Flow.Now()
}

func (lp *loop) createOutput() *core.RefusalError {
	if lp.req.Output == "" {
		if err := config.NewLayout(lp.req.RepoRoot).EnsureLoopDir(); err != nil {
			return &core.RefusalError{Code: codeBadFlags, Message: core.Msgf("cannot create the folder of the receipts: %v", err)}
		}
	}
	if err := storepath.MkdirAll(filepath.Dir(lp.output), dirMode); err != nil {
		return &core.RefusalError{Code: codeBadFlags, Message: core.Msgf(
			"cannot create the receipts directory's parent: %v", err)}
	}
	if err := storepath.Mkdir(lp.output, dirMode); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return &core.RefusalError{Code: codeBadFlags, Message: core.Msgf("--output %s"+
				" already exists — pass a new directory for each loop", lp.output)}
		}
		return &core.RefusalError{Code: codeBadFlags, Message: core.Msgf("cannot create %s: %v", lp.output, err)}
	}
	lp.data.Output = &lp.output
	return nil
}

func (lp *loop) rounds(ctx context.Context) {
	for n := 1; ; n++ {
		if stop, ref := lp.budgetStop(ctx); stop != "" {
			lp.stop(stop, ref)
			return
		}
		rd := &Round{
			Round: n, Bundle: localPrefix + lp.name(n), StartedAt: core.NowUTC(lp.now()), OpenSigs: []string{},
		}
		stop, ref := lp.round(ctx, rd)
		rd.EndedAt = core.NowUTC(lp.now())
		rd.CostUSD = lp.roundCost(rd)
		stop, ref = lp.unreadPass(stop, ref)
		rd.Refusal = ref
		lp.data.Rounds = append(lp.data.Rounds, *rd)
		if wref := lp.writeReceipt(fmt.Sprintf("round-%d.json", n), rd); wref != nil {
			lp.warn(wref.Message)
		}
		if stop != "" {
			lp.stop(stop, ref)
			return
		}
	}
}

func (lp *loop) budgetStop(ctx context.Context) (string, *Refusal) {
	switch {
	case ctx.Err() != nil:
		return StopRefused, canceledRefusal()
	case !lp.now().Before(lp.deadline):
		return StopTimeout, nil
	case lp.overCost():
		return StopCostBudget, nil
	case lp.blind != nil:
		return StopCostBudget, lp.blind
	}
	return "", nil
}

func (lp *loop) unreadPass(stop string, ref *Refusal) (string, *Refusal) {
	if stop == StopPass && lp.blind != nil && lp.blind.Code == readcommon.CodeSpendUnreadable {
		return StopCostBudget, lp.blind
	}
	return stop, ref
}

func (lp *loop) stop(reason string, ref *Refusal) {
	lp.data.Stop = reason
	lp.data.Passed = reason == StopPass
	lp.data.Refusal = ref
}

func (lp *loop) round(ctx context.Context, rd *Round) (string, *Refusal) {
	dctx, cancel := context.WithTimeout(ctx, lp.deadline.Sub(lp.now()))
	defer cancel()
	b := lp.bundle(rd.Round)
	warnings, ref := lp.ph.fetch(dctx, lp.name(rd.Round))
	lp.warnAll(warnings)
	if ref != nil {
		return lp.refused(ctx, ref)
	}
	dir := filepath.Join(readcommon.StateDir(lp.req.RepoRoot), rd.Bundle)
	if stop, ref := lp.review(ctx, dctx, rd.Round, b, dir); stop != "" {
		return stop, ref
	}
	recorded, warnings, ref := lp.ph.record(dctx, b)
	lp.warnAll(warnings)
	if ref != nil {
		return lp.refused(ctx, ref)
	}
	lp.observe(rd, recorded)
	passed, warnings, ref := lp.ph.gate(dctx, b)
	lp.warnAll(warnings)
	if ref != nil {
		return lp.refused(ctx, ref)
	}
	rd.Gate = &passed
	if passed {
		return lp.passed(ctx)
	}
	if stop, ref := lp.afterFailedGate(rd, dir); stop != "" {
		return stop, ref
	}
	return lp.fix(ctx, dctx, rd, b, dir)
}

func (lp *loop) passed(ctx context.Context) (string, *Refusal) {
	if ctx.Err() != nil {
		return StopRefused, canceledRefusal()
	}
	return StopPass, nil
}

func (lp *loop) refused(ctx context.Context, ref *core.RefusalError) (string, *Refusal) {
	switch {
	case ctx.Err() != nil && ref.Code == codeCanceled:
		return StopRefused, asRefusal(ref)
	case ctx.Err() != nil:
		return StopRefused, canceledRefusal()
	case ref.Code == codeCanceled:
		return StopTimeout, asRefusal(ref)
	}
	return refusalStop(ref), asRefusal(ref)
}

func (lp *loop) afterFailedGate(rd *Round, dir string) (string, *Refusal) {
	if lp.noProgress(rd) {
		return StopNoProgress, nil
	}
	if rd.Round >= lp.req.MaxRounds {
		return StopMaxRounds, nil
	}
	if !lp.now().Before(lp.deadline) {
		return StopTimeout, nil
	}
	pending := lp.ph.cost(dir)
	if lp.overCostWith(pending) {
		return StopCostBudget, nil
	}
	if blind := lp.unmeasurable(rd.Round, pending); blind != nil {
		return StopCostBudget, blind
	}
	return "", nil
}

func (lp *loop) refuseUnpriceable() *core.RefusalError {
	if lp.req.MaxCostUSD == "" {
		return nil
	}
	req := lp.req.Flow.RunRequest(lp.bundle(1), reviewflow.Launch{Agent: lp.req.Agent}, nil)
	req.PassThrough = lp.req.AgentArgs
	why := runcore.Unpriceable(req, lp.req.Flow.Agents)
	if why == "" {
		return nil
	}
	return &core.RefusalError{Code: codeBudgetUnpriceable, Message: core.Msgf("%s — --max-cost-usd %s cannot be "+
		"enforced, so the loop refuses before any spawn: %s", why, lp.req.MaxCostUSD,
		runcore.UnpriceableFix(req, lp.req.Flow.Agents, "bound the loop with --max-rounds and --timeout"))}
}

func (lp *loop) unmeasurable(n int, spent spend.MTD) *Refusal {
	switch {
	case lp.req.MaxCostUSD == "":
		return nil
	case len(spent.Unreadable) > 0:
		return asRefusal(readcommon.SpendUnreadable(spent.Unreadable...))
	case spent.UnknownCount == 0:
		return nil
	}
	return &Refusal{Code: codeBudgetUnknown, Message: core.Msgf("round %d's spend could not be measured "+
		"(an agent spawn reported no cost) — --max-cost-usd %s cannot be enforced, so the loop stopped "+
		"before spending more", n, lp.req.MaxCostUSD)}
}

func (lp *loop) noProgress(rd *Round) bool {
	if len(lp.data.Rounds) == 0 || rd.Open == nil {
		return false
	}
	prev := lp.data.Rounds[len(lp.data.Rounds)-1]
	if prev.Open == nil {
		return false
	}
	for _, sig := range prev.OpenSigs {
		if !slices.Contains(rd.OpenSigs, sig) {
			return false
		}
	}
	return true
}

func (lp *loop) review(
	ctx, dctx context.Context, n int, b *reviewflow.Bundle, dir string,
) (string, *Refusal) {
	left, ok := lp.secondsLeft()
	if !ok {
		return StopTimeout, nil
	}
	launch := reviewflow.Launch{
		Agent: lp.req.Agent, FindersRaw: findersOne,
		TimeoutRaw:      strconv.Itoa(max(1, int(math.Ceil(left/reviewAttempts)))),
		RoundsRaw:       strconv.Itoa(reviewAttempts),
		RequireCoverage: true,
	}
	warnings, ref := lp.ph.review(dctx, b, launch, dir, lp.name(n)+"-review")
	lp.warnAll(warnings)
	if ref != nil {
		return lp.refused(ctx, ref)
	}
	return "", nil
}

func (lp *loop) admit(
	ctx, dctx context.Context, b *reviewflow.Bundle, launch reviewflow.Launch, dir, launchID string,
) (string, *Refusal) {
	warnings, ref := lp.ph.authorize(dctx, b, launch, dir, launchID)
	lp.warnAll(warnings)
	if ref == nil {
		return "", nil
	}
	return lp.refused(ctx, ref)
}

func (lp *loop) fix(ctx, dctx context.Context, rd *Round, b *reviewflow.Bundle, dir string) (string, *Refusal) {
	timeout, ok := lp.remaining(0)
	if !ok {
		return StopTimeout, nil
	}
	launch := reviewflow.Launch{Agent: lp.req.Agent, TimeoutRaw: timeout}
	launchID := lp.name(rd.Round) + "-fix"
	if stop, ref := lp.admit(ctx, dctx, b, launch, dir, launchID); stop != "" {
		return stop, ref
	}
	rd.Fix = &Fix{}
	if ref := lp.ph.fix(dctx, b, launch, lp.fixDirective(rd.Round, dir), dir, launchID); ref != nil {
		return lp.refused(ctx, ref)
	}
	if !lp.ph.declared(dir) {
		return "", nil
	}
	return lp.verifyFix(ctx, dctx, rd, b)
}

func (r *Request) fixArgs() []string {
	return slices.Concat(runcore.EditArgs(r.Agent, r.Flow.Agents), r.AgentArgs)
}

var maxSeverities = []string{"critical", "important", "informational"}

func (lp *loop) verifyFix(ctx, dctx context.Context, rd *Round, b *reviewflow.Bundle) (string, *Refusal) {
	timeout, ok := lp.remaining(verifyCapS)
	if !ok {
		rd.Fix.Verify = &Verify{Refusal: &Refusal{Code: codeAgentTimeout, Message: "no time left under --timeout to run verify"}}
		return "", nil
	}
	verify, warnings := lp.ph.verify(dctx, b, timeout)
	lp.warnAll(warnings)
	rd.Fix.Verify = verify
	if verify.Refusal != nil && verify.Refusal.Code == codeSandboxUnavailable {
		return StopRefused, &Refusal{Code: codeSandboxUnavailable, Message: core.Msgf("%s; loop runs verify "+
			"sandboxed by default — pass --sandbox-network-only or --no-sandbox to opt out",
			core.Trusted(verify.Refusal.Message))}
	}
	if (verify.Refusal != nil && verify.Refusal.Code == codeCanceled) || dctx.Err() != nil {
		return lp.refused(ctx, &core.RefusalError{Code: codeCanceled, Message: core.Msgf("%s", core.Trusted(verifyCanceled(verify)))})
	}
	return "", nil
}

func verifyCanceled(v *Verify) string {
	if v.Refusal != nil && v.Refusal.Message != "" {
		return v.Refusal.Message
	}
	return msgCanceled
}

func canceledRefusal() *Refusal {
	return &Refusal{Code: codeCanceled, Message: msgCanceled}
}

func (lp *loop) fixDirective(n int, dir string) string {
	instructions := strings.TrimSpace(lp.req.FixPrompt)
	if instructions == "" {
		instructions = defaultFixPrompt
	}
	return instructions + "\n\n" + fmt.Sprintf("Round %d of at most %d.\nFindings file: %s\nBundle: %s\n"+
		"fix-cost.json: %s\npatch.json: %s", n, lp.req.MaxRounds, filepath.Join(dir, findingsFile), dir,
		filepath.Join(dir, fixCostFile), filepath.Join(dir, patchFile))
}

func (lp *loop) remaining(limit int) (string, bool) {
	left, ok := lp.secondsLeft()
	if !ok {
		return "", false
	}
	secs := int(math.Ceil(left))
	if limit > 0 && secs > limit {
		secs = limit
	}
	return strconv.Itoa(secs), true
}

func (lp *loop) secondsLeft() (float64, bool) {
	left := lp.deadline.Sub(lp.now())
	return left.Seconds(), left > 0
}

func (lp *loop) observe(rd *Round, data *core.RecordData) {
	if data == nil {
		return
	}
	open := data.Findings.Open
	rd.Open = &open
	for i := range data.Items {
		if data.Items[i].Status == statusOpen && data.Items[i].Sig != "" {
			rd.OpenSigs = append(rd.OpenSigs, data.Items[i].Sig)
		}
	}
}

func (lp *loop) roundCost(rd *Round) *float64 {
	dir := filepath.Join(readcommon.StateDir(lp.req.RepoRoot), rd.Bundle)
	mtd := lp.ph.cost(dir)
	if blind := lp.unmeasurable(rd.Round, mtd); blind != nil {
		lp.blind = blind
	}
	if lp.req.MaxCostUSD == "" && mtd.UnknownCount > 0 {
		lp.warn(fmt.Sprintf("round %d's spend could not be fully measured (an agent spawn reported "+
			"no cost) — it counts as unknown toward the monthly spend ceiling", rd.Round))
	}
	for _, err := range mtd.Unreadable {
		lp.warn(fmt.Sprintf("round %d's spend is incomplete: %v", rd.Round, err))
	}
	if mtd.KnownUSD == "" {
		return nil
	}
	if rat, ok := new(big.Rat).SetString(mtd.KnownUSD); ok {
		lp.spent.Add(lp.spent, rat)
		lp.known = true
	}
	return decimalNumber(mtd.KnownUSD)
}

func (lp *loop) overCost() bool {
	return lp.overCostWith(spend.MTD{})
}

func (lp *loop) overCostWith(pending spend.MTD) bool {
	if lp.req.MaxCostUSD == "" {
		return false
	}
	total := new(big.Rat).Set(lp.spent)
	if rat, ok := new(big.Rat).SetString(pending.KnownUSD); ok && pending.KnownUSD != "" {
		total.Add(total, rat)
	}
	return !spend.Exceeds(lp.req.MaxCostUSD, spend.FormatRat(total))
}

func (lp *loop) costTotal() *float64 {
	if !lp.known {
		return nil
	}
	return decimalNumber(spend.FormatRat(lp.spent))
}

func (lp *loop) bundle(n int) *reviewflow.Bundle {
	return &reviewflow.Bundle{Dir: lp.req.RepoRoot, Repo: lp.req.Repo, Pr: localPrefix + lp.name(n)}
}

func (lp *loop) name(n int) string {
	return fmt.Sprintf("%s%s-%d", namePrefix, lp.runID, n)
}

func (lp *loop) writeReceipt(name string, v any) *core.RefusalError {
	body := jq.PrettyOrdered(core.Wire(v))
	if err := atomic.WriteFileMode(filepath.Join(lp.output, name), []byte(body), fileMode); err != nil {
		return &core.RefusalError{Code: "record-failed", Message: core.Msgf("cannot write %s: %v", name, err)}
	}
	return nil
}

func (lp *loop) warn(msg string) {
	lp.warnings = append(lp.warnings, msg)
	lp.req.Flow.Warn(msg)
}

func (lp *loop) warnAll(msgs []string) {
	for _, msg := range msgs {
		if !slices.Contains(lp.warnings, msg) {
			lp.warnings = append(lp.warnings, msg)
		}
	}
}

func (lp *loop) response() *Response {
	return &Response{
		At:       core.NowUTC(lp.now()),
		Data:     lp.data,
		Next:     next(lp.data),
		Warnings: lp.warnings,
	}
}

func next(d *Data) string {
	switch d.Stop {
	case StopPlanned:
		return "re-run without --print to start the loop"
	case StopPass:
		return "none — the last round's gate passed; open the pull request"
	case StopMaxRounds, StopNoProgress:
		return "read the last round's open findings, fix or triage them, then run the loop again"
	case StopTimeout, StopCostBudget:
		return "raise the limit the stop names, or fix the open findings by hand"
	}
	return "resolve the refusal in summary.json, then run the loop again"
}

func refusalStop(ref *core.RefusalError) string {
	switch ref.Code {
	case codeAgentFailed:
		return StopAgentFailed
	case codeAgentTimeout:
		return StopTimeout
	case codeSpendCapped, codeBudgetUnknown:
		return StopCostBudget
	}
	return StopRefused
}

func asRefusal(ref *core.RefusalError) *Refusal {
	if ref == nil {
		return nil
	}
	out := &Refusal{Code: ref.Code, Message: core.Msgf("%s", core.Trusted(ref.Message))}
	if ref.AgentUsageLimited || ref.SnapshotTimedOut {
		out.Hint = core.VerbRefusalHint("loop", ref)
	}
	return out
}

func decimalNumber(s string) *float64 {
	if s == "" {
		return nil
	}
	v, err := strconv.ParseFloat(s, floatBits)
	if err != nil {
		return nil
	}
	return &v
}
