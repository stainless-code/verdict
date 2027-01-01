package run

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	panelcore "github.com/stainless-code/verdict/internal/core/panel"
	recordcore "github.com/stainless-code/verdict/internal/core/record"
	"github.com/stainless-code/verdict/internal/core/repair"
	"github.com/stainless-code/verdict/internal/evidence"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/noblock"
	"github.com/stainless-code/verdict/internal/readcommon"
)

type coordinator struct {
	st            *state
	base          *launchArgs
	snapshot      executionSnapshot
	resume        *resumePlan
	fingerprint   resumeFingerprint
	record        *jq.Obj
	review        *jq.Obj
	plan          *jq.Obj
	binding       *jq.Obj
	response      *core.RunResponse
	causes        map[string]*core.RefusalError
	resumeBlocked *core.RefusalError
	dir           string
	source        string
	id            string
	reviews       []*jq.Obj
	failures      []any
	snapMu        sync.RWMutex
	rounds        int
	resumable     bool
}

func (c *coordinator) check() *core.RefusalError {
	if c.st != nil {
		defer c.st.meter.holdBooks()()
	}
	c.snapMu.RLock()
	defer c.snapMu.RUnlock()
	return c.snapshot.check(c.dir)
}

func (c *coordinator) bind(names ...string) *core.RefusalError {
	c.snapMu.Lock()
	defer c.snapMu.Unlock()
	return c.snapshot.bind(c.dir, names...)
}

func (c *coordinator) bindPhase(name string) *core.RefusalError {
	c.snapMu.Lock()
	defer c.snapMu.Unlock()
	return c.snapshot.bindPhase(c.dir, name)
}

func (c *coordinator) artifacts() executionSnapshot {
	c.snapMu.RLock()
	defer c.snapMu.RUnlock()
	return c.snapshot
}

// TwoFinders opts into the coordinator without changing the public CLI.
func TwoFinders(ctx context.Context, req *core.RunRequest) (*core.RunResponse, *core.RefusalError) {
	return execute(ctx, &state{req: req, twoFinders: true, warnings: append([]string{}, req.Warnings...)})
}

func (st *state) coordinate(ctx context.Context, base *launchArgs, rounds int) (*core.RunResponse, *core.RefusalError) {
	c := &coordinator{
		st: st, base: base, dir: base.target.evidence, id: repair.Nonce(), rounds: rounds,
		reviews: make([]*jq.Obj, finderCount), failures: []any{},
	}
	ref := c.run(ctx)
	st.settleExecution(context.WithoutCancel(ctx), c.dir)
	c.resumableCancel(ref)
	c.executionResponse()
	if ref == nil {
		ref = c.executionRefusal()
	}
	c.settleExit(ref)
	return c.response, ref
}

func (c *coordinator) resumableCancel(ref *core.RefusalError) {
	if ref == nil || ref.Code != codeCanceled || c.record == nil {
		return
	}
	blocked := c.checkCanceledResume()
	if blocked == nil {
		c.resumable = true
		return
	}
	carryBlocked(ref, blocked)
	ref.Message = core.Msgf("%s\n%s", core.Trusted(ref.Message), core.Trusted(blocked.Message))
}

func carryBlocked(ref, blocked *core.RefusalError) {
	if blocked == nil {
		return
	}
	ref.RestoreInput = blocked.RestoreInput
	ref.ResumeBlocked = blocked.RestoreInput == ""
}

func (c *coordinator) checkCanceledResume() *core.RefusalError {
	captured, ref := readFinderCapture(c.dir)
	if ref != nil {
		return ref
	}
	st := *c.st
	if st.budget != nil {
		budget := *st.budget
		st.budget = &budget
	}
	probe := coordinator{st: &st, base: c.base, dir: c.dir, reviews: make([]*jq.Obj, finderCount)}
	_, ref = probe.planResume(captured)
	return ref
}

func (c *coordinator) settleExit(ref *core.RefusalError) {
	if c.response != nil && (ref == nil || ref.Code != codeAgentFailed) {
		c.response.Exit = 0
	}
}

func (c *coordinator) run(ctx context.Context) *core.RefusalError {
	if ref := c.initialize(ctx); ref != nil {
		return ref
	}
	if ref := c.runDiscovery(ctx); ref != nil {
		return ref
	}
	if ref := c.freeze(); ref != nil {
		return ref
	}
	if ref := c.runCross(ctx); ref != nil {
		return ref
	}
	return c.finish()
}

func (c *coordinator) initialize(ctx context.Context) *core.RefusalError {
	captured, ref := readFinderCapture(c.dir)
	if ref != nil {
		return ref
	}
	if captured == nil {
		return c.st.refuse(codeMissingBundle, "two finders require a captured run")
	}
	if ref := c.start(ctx, captured); ref != nil {
		return ref
	}
	c.snapshot, ref = captureSnapshot(c.dir)
	if ref != nil {
		return ref
	}
	return c.seedSealed()
}

func (c *coordinator) start(ctx context.Context, captured *config.RunState) *core.RefusalError {
	if c.st.req.Resume {
		return c.startResume(ctx, captured)
	}
	if ref := c.captureExecution(captured); ref != nil {
		return ref
	}
	return c.st.authorizeSpend(ctx, c.dir, c.rounds)
}

func (c *coordinator) startResume(ctx context.Context, captured *config.RunState) *core.RefusalError {
	plan, ref := c.planResume(captured)
	if ref != nil {
		return ref
	}
	c.resume = plan
	if plan.launchesPlanned() {
		if ref := c.st.authorizeSpend(ctx, c.dir, c.rounds); ref != nil {
			return ref
		}
	}
	return c.captureResumed()
}

var sessionFlags = []string{"--resume", "--continue", "--session", "--session-id", "-r"}

func resumeArguments(def *agentcatalog.Launch, args []string) bool {
	for _, arg := range args {
		name, _, _ := strings.Cut(arg, "=")
		if slices.Contains(sessionFlags, name) || slices.Contains(def.ResumeArgs, name) {
			return true
		}
	}
	return false
}

func finderPhase(index int) string { return fmt.Sprintf("x-finder-%d", index+1) }

func (c *coordinator) openPhase(name string) (string, *core.RefusalError) {
	return phaseDirectory(c.dir, name, c.resume != nil)
}

func (c *coordinator) prepareDiscovery() ([]*launchArgs, *core.RefusalError) {
	args := make([]*launchArgs, finderCount)
	for i := range finderCount {
		arg, ref := c.prepareFinder(i)
		if ref != nil {
			return nil, ref
		}
		args[i] = arg
	}
	if ref := c.check(); ref != nil {
		return nil, ref
	}
	return args, nil
}

func (c *coordinator) prepareFinder(index int) (*launchArgs, *core.RefusalError) {
	output, ref := c.openPhase(finderPhase(index))
	if ref != nil {
		return nil, ref
	}
	if c.reusedFinder(index) {
		return nil, c.reuseDiscovery(index)
	}
	if c.resume != nil {
		if ref := c.clearStaleArtifact(finderPhase(index), reviewFile); ref != nil {
			return nil, ref
		}
	}
	return c.discoveryArgs(output, index)
}

func (c *coordinator) reusedFinder(index int) bool {
	return c.resume != nil && c.resume.reusableFinder(index)
}

func (c *coordinator) reuseDiscovery(index int) *core.RefusalError {
	if ref := c.sealedBytes(c.resume.finderBytes[index], filepath.Join(finderPhase(index), reviewFile)); ref != nil {
		return ref
	}
	c.reviews[index] = discoveryObject(c.resume.finderBytes[index])
	return c.bindPhase(finderPhase(index))
}

type discoveryOutcome struct {
	ref      *core.RefusalError
	cause    *core.RefusalError
	response *core.RunResponse
	review   *jq.Obj
	worker   *state
	failure  string
	fatal    bool
}

func (c *coordinator) discoverPhase(ctx context.Context, index int, args *launchArgs, worker *state,
	cancel context.CancelFunc,
) discoveryOutcome {
	out := discoveryOutcome{worker: worker}
	name := finderPhase(index)
	out.response, out.ref = worker.invoke(ctx, args, c.rounds)
	if drift := c.phaseEnded(ctx); drift != nil {
		out.ref, out.fatal = drift, true
		cancel()
		return out
	}
	if out.ref != nil {
		out.failure, out.cause, out.ref = out.ref.Code, out.ref, nil
	}
	out.review = readDiscovery(args.bundleRoot(), args.abs)
	if out.review == nil && out.failure == "" {
		out.failure = codeNoArtifact
	}
	if bindRef := c.bindPhase(name); bindRef != nil {
		out.ref, out.fatal = bindRef, true
		cancel()
	}
	return out
}

func readDiscovery(root, path string) *jq.Obj {
	raw, ok := crashReviewBytes(root, path)
	if !ok {
		return nil
	}
	return discoveryObject(raw)
}

func discoveryObject(raw []byte) *jq.Obj {
	normalized, _ := recordcore.NormalizeReview(raw)
	value, err := jq.DecodeOrdered(normalized)
	if err != nil {
		return nil
	}
	obj, ok := value.(*jq.Obj)
	if !ok {
		return nil
	}
	return obj
}

func (c *coordinator) phaseEnded(ctx context.Context) *core.RefusalError {
	if ctx.Err() != nil {
		return c.st.refuse(codeCanceled, msgCanceled)
	}
	return c.check()
}

func (c *coordinator) failed(phase, code string) {
	c.failures = append(c.failures, jq.NewObj(keyPhase, phase, "code", code))
}

func (c *coordinator) resolveFailure(phase, code string, cause *core.RefusalError) {
	delete(c.causes, phase)
	if cause != nil {
		if c.causes == nil {
			c.causes = map[string]*core.RefusalError{}
		}
		c.causes[phase] = cause
	}
	kept := make([]any, 0, len(c.failures)+1)
	for _, row := range c.failures {
		if jq.StrOf(readcommon.FieldOf(row, keyPhase)) != phase {
			kept = append(kept, row)
		}
	}
	c.failures = kept
	if code != "" {
		c.failed(phase, code)
	}
}

func (c *coordinator) deriveUnion() *core.RefusalError {
	diff, err := noblock.ReadFile(filepath.Join(c.dir, "full.diff"))
	if err != nil {
		return c.st.refuse(codeMissingBundle, "diff missing")
	}
	var unionErr error
	c.review, c.plan, unionErr = discoveryUnion(c.id, diff, c.reviews)
	if unionErr != nil {
		return c.st.refuse(codeBadFlags, unionErr.Error())
	}
	head := readcommon.OpenBundle(c.dir).Reviewed()
	c.plan.Set("schema_version", "2")
	c.plan.Set("execution_id", c.id)
	c.plan.Set("head_sha", head)
	c.plan.Set("diff_sha256", shaHex(diff))
	c.plan.Set("review_sha256", shaHex(coordinatorBytes(c.review)))
	c.binding = jq.NewObj("schema_version", "2", "execution_id", c.id, "head_sha", head,
		"diff_sha256", shaHex(diff), "review_sha256", shaHex(coordinatorBytes(c.review)),
		"plan_sha256", shaHex(coordinatorBytes(c.plan)), "results", []any{})
	return nil
}

func (c *coordinator) freeze() *core.RefusalError {
	if ref := c.deriveUnion(); ref != nil {
		return ref
	}
	if ref := c.unionCoverageRefusal(); ref != nil {
		return ref
	}
	if _, ref := c.openPhase(verificationDir); ref != nil {
		return ref
	}
	if ref := writeCoordinator(c.dir, reviewFile, c.review); ref != nil {
		return ref
	}
	// A single reviewer may have left this. The execution says from here on
	// whether the review counts.
	if err := readcommon.ClearUnfinished(c.dir); err != nil {
		return c.st.refuse(codeRecordFailed, err.Error())
	}
	planPath := filepath.Join(verificationDir, "plan.json")
	if ref := writeCoordinator(c.dir, planPath, c.plan); ref != nil {
		return ref
	}
	return c.bind(reviewFile, planPath)
}

func (c *coordinator) finish() *core.RefusalError {
	if ref := c.dedupe(); ref != nil {
		return ref
	}
	if ref := writeCoordinator(c.dir, filepath.Join(verificationDir, "verdicts.json"), c.binding); ref != nil {
		return ref
	}
	manifest := cloneUnionRow(c.binding)
	manifest.Set(keyFinders, finderCount)
	manifest.Set(keyFinderSource, c.source)
	setManifestBudget(manifest, c.st.budget)
	manifest.Set("results", nil)
	manifest.Set(keyFailures, c.failures)
	manifest.Set("artifacts", c.artifacts())
	manifest.Set("profiles", []any{
		jq.NewObj("finder", "finder-1", "profile", "contract-first"),
		jq.NewObj("finder", "finder-2", "profile", "behavior-first"),
	})
	status := statusComplete
	if len(c.failures) > 0 {
		status = statusPartial
	}
	manifest.Set(keyStatus, status)
	if ref := c.check(); ref != nil {
		return ref
	}
	manifest.Set(resumeRecordKey, c.resumeRecord(true))
	if ref := writeCoordinator(c.dir, launcherFile, manifest); ref != nil {
		return ref
	}
	return c.validateAggregate()
}

func setManifestBudget(manifest *jq.Obj, recorded *core.ReviewBudget) {
	if recorded == nil {
		return
	}
	manifest.Set("budget", core.Wire(recorded))
}

func (c *coordinator) causeLines() string {
	if len(c.failures) == 0 {
		return ""
	}
	phases := make([]string, 0, len(c.failures))
	for _, row := range c.failures {
		phase := jq.StrOf(readcommon.FieldOf(row, keyPhase))
		if cause := c.causes[phase]; cause != nil {
			phases = append(phases, phase+" "+cause.Code+": "+cause.Message+namedProblems(cause))
		} else {
			phases = append(phases, phase+" "+jq.StrOf(readcommon.FieldOf(row, "code")))
		}
	}
	recovery := "; continue it with --resume: the phases that passed are reused and only the failed ones launch again"
	if !c.resumable && c.resumeBlocked != nil {
		recovery = "; " + c.resumeBlocked.Message
	} else if !c.resumable {
		recovery = "; it cannot be resumed, so re-run without --resume to start a fresh execution"
	}
	return "; failed: " + strings.Join(phases, "; ") + recovery
}

// namedProblems is what is wrong with a reviewer's answer. One reviewer alone
// has it listed below the message. Beside another one, only the message is
// shown.
func namedProblems(cause *core.RefusalError) string {
	total := 0
	for i := range cause.Problems {
		if cause.Problems[i].Level == core.ProblemLevelError {
			total++
		}
	}
	rows := handOffRows(cause.Problems, total)
	if rows == "" {
		return ""
	}
	return " (" + rows + ")"
}

func (c *coordinator) settleResumable(execution *panelcore.Execution) {
	if execution.Incomplete() {
		c.resumeOffer()
		return
	}
	c.resumable = false
}

func (c *coordinator) resumeOffer() {
	blocked := c.checkCanceledResume()
	c.resumable = blocked == nil
	c.resumeBlocked = blocked
}

func (c *coordinator) executionGap(execution *panelcore.Execution) *core.RefusalError {
	if execution.Problem() == "" || execution.SpecOnly() {
		return nil
	}
	c.settleResumable(execution)
	ref := c.st.refuse("review-insufficient", execution.Problem()+c.causeLines())
	ref.ReviewersUnfinished = len(c.failures) > 0
	carryBlocked(ref, c.resumeBlocked)
	return ref
}

func (c *coordinator) validateAggregate() *core.RefusalError {
	execution := panelcore.CheckExecution(c.dir, nil)
	if ref := c.executionGap(execution); ref != nil {
		return ref
	}
	raw := coordinatorBytes(c.review)
	check, ref := repair.Check(c.dir, raw)
	if ref != nil {
		return ref
	}
	if c.st.req.RequireCoverage {
		check = withCoverage(c.dir, raw, check)
	}
	if ref := coverageRefusal(check, ""); ref != nil {
		return ref
	}
	check = withoutCoverage(check)
	if ref := recordcore.ReviewRefusal(check, false); ref != nil {
		return ref
	}
	if ref := unexplained(execution, check); ref != nil {
		return ref
	}
	c.warnSpec(execution.SpecPoints)
	c.aggregateResponse()
	return nil
}

// unexplained refuses a review with a gap, unless all its errors are points
// that a reviewer calls violated or unmet. Beside an error of any other kind,
// or one that the list had no room for, it still ends the run.
func unexplained(execution *panelcore.Execution, check recordcore.CheckResult) *core.RefusalError {
	ref := repair.InsufficientRefusal(check, "")
	if ref == nil || !execution.SpecOnly() {
		return ref
	}
	problems, violated := repair.Problems(check), execution.EvidenceProblem()
	isViolated := func(p core.Problem) bool { return p.Code == violated.Code && p.Message == violated.Message }
	points := slices.DeleteFunc(slices.Clone(problems), func(p core.Problem) bool {
		return p.Level != core.ProblemLevelError || !isViolated(p) && p.Code != core.ProblemCodeSpecCheckUnmet
	})
	if len(points) == check.Errors && slices.ContainsFunc(points, isViolated) {
		return nil
	}
	return ref
}

// warnSpec hands a finished review on. A point that a reviewer calls violated
// is what the review found, not a fault of the run: an exit of 1 here would
// keep it from being posted. The no is the gate's, which reads the same point.
func (c *coordinator) warnSpec(violated []string) {
	if len(violated) == 0 {
		return
	}
	points := c.openPoints(violated)
	for _, point := range points[:min(len(points), shownPoints)] {
		c.st.warn(core.Msgf("a reviewer says this point of the issue is not met: %s — the review is complete, but gate "+
			"and post --approve say no to this change; %s", point, panelcore.SpecFix))
	}
	if more := len(points) - shownPoints; more > 0 {
		c.st.warn(core.Msgf("%d more points of the issue are called not met, see spec_checks in review.json", more))
	}
}

// openPoints are violated and the points called unmet, in the order of the
// review.
func (c *coordinator) openPoints(violated []string) []string {
	var points []string
	rows, _ := c.review.Get(unionSpecChecks)
	for _, row := range jq.Elements(rows) {
		point := jq.StrOf(readcommon.FieldOf(row, "item"))
		open := readcommon.FieldOf(row, "status") == evidence.SpecStatusUnmet || slices.Contains(violated, point)
		if open && !slices.Contains(points, point) {
			points = append(points, point)
		}
	}
	return points
}

const shownPoints = 10

func (c *coordinator) runDiscovery(ctx context.Context) *core.RefusalError {
	args, ref := c.prepareDiscovery()
	if ref != nil {
		return ref
	}
	c.st.shareCost(args)
	progress := &syncProgress{}
	workers := make([]*state, finderCount)
	skipped := make([]bool, finderCount)
	for i := range finderCount {
		workers[i] = c.st.phaseState(progress)
		skipped[i] = args[i] == nil
	}
	outcomes := make([]discoveryOutcome, finderCount)
	phaseCtx, phaseCancel := context.WithCancel(ctx)
	defer phaseCancel()
	var wg sync.WaitGroup
	for i := range finderCount {
		if skipped[i] {
			continue
		}
		wg.Go(func() {
			outcomes[i] = c.discoverPhase(phaseCtx, i, args[i], workers[i], phaseCancel)
		})
	}
	wg.Wait()
	return c.mergeDiscovery(ctx, outcomes, skipped)
}

func (c *coordinator) mergeDiscovery(ctx context.Context, outcomes []discoveryOutcome,
	skipped []bool,
) *core.RefusalError {
	for i := range outcomes {
		c.st.replay(outcomes[i].worker)
	}
	if ref := canceledRefusal(ctx, c.st); ref != nil {
		return mergeFatal(ref, c.persistFinished(outcomes, skipped))
	}
	fatal := c.recordDiscoveries(outcomes, skipped)
	if fatal != nil {
		return fatal
	}
	return c.check()
}

func (c *coordinator) persistFinished(outcomes []discoveryOutcome, skipped []bool) *core.RefusalError {
	for i := range outcomes {
		if skipped[i] || outcomes[i].fatal {
			continue
		}
		c.reviews[i] = outcomes[i].review
		c.resolveFailure(finderPhase(i), outcomes[i].failure, outcomes[i].cause)
	}
	return c.persistProgress()
}

func (c *coordinator) recordDiscoveries(outcomes []discoveryOutcome, skipped []bool) *core.RefusalError {
	var fatal *core.RefusalError
	for i := range outcomes {
		if skipped[i] {
			continue
		}
		fatal = mergeFatal(fatal, outcomes[i].ref)
		c.reviews[i] = outcomes[i].review
		c.resolveFailure(finderPhase(i), outcomes[i].failure, outcomes[i].cause)
		if outcomes[i].response != nil {
			c.response = outcomes[i].response
		}
	}
	if ref := c.persistProgress(); ref != nil {
		return ref
	}
	if fatal == nil {
		fatal = c.allFindersFailed(outcomes, skipped)
	}
	return fatal
}

func (c *coordinator) allFindersFailed(outcomes []discoveryOutcome, skipped []bool) *core.RefusalError {
	var failed []int
	for i := range outcomes {
		if skipped[i] || !agentFailure(outcomes[i].failure) {
			return nil
		}
		failed = append(failed, i)
	}
	if len(failed) == 0 {
		return nil
	}
	lead := leadFailure(outcomes, failed)
	lines := make([]string, 0, len(failed))
	for _, i := range failed {
		cause := finderCause(&outcomes[i])
		lines = append(lines, finderPhase(i)+" "+cause.Code+": "+cause.Message)
	}
	c.response = outcomes[lead].response
	cause := finderCause(&outcomes[lead])
	return &core.RefusalError{
		Code:              cause.Code,
		Message:           core.Msgf("every finder failed:\n%s", core.Trusted(strings.Join(lines, "\n"))),
		AgentUsageLimited: cause.AgentUsageLimited,
		SnapshotTimedOut:  cause.SnapshotTimedOut,
	}
}

func agentFailure(code string) bool {
	switch code {
	case codeAgentFailed, codeAgentTimeout, codeAgentSpawnFailed, codeAgentMissing, codeAgentMismatch,
		codeNoArtifact, codeSeedPathUnsafe, codeReviewSandboxUnavailable, codeRunCostLimit:
		return true
	}
	return false
}

func leadFailure(outcomes []discoveryOutcome, failed []int) int {
	for _, i := range failed {
		if outcomes[i].failure != codeNoArtifact {
			return i
		}
	}
	return failed[0]
}

func finderCause(out *discoveryOutcome) *core.RefusalError {
	if out.cause != nil {
		return out.cause
	}
	return &core.RefusalError{Code: out.failure, Message: "the finder left no readable review"}
}

func canceledRefusal(ctx context.Context, st *state) *core.RefusalError {
	if ctx.Err() == nil {
		return nil
	}
	return st.refuse(codeCanceled, msgCanceled)
}

func mergeFatal(current, next *core.RefusalError) *core.RefusalError {
	if next == nil {
		return current
	}
	if current == nil || (current.Code == codeCanceled && next.Code != codeCanceled) {
		return next
	}
	return current
}

func (c *coordinator) captureExecution(captured *config.RunState) *core.RefusalError {
	_, source, ref := c.st.finderPolicy(captured)
	if ref != nil {
		return ref
	}
	c.source = source
	captured.Finders = finderCount
	captured.FinderSource = source
	captured.Execution = &core.ExecutionReference{ID: c.id, Finders: finderCount}
	if err := config.WriteRunState(c.dir, captured); err != nil {
		return c.st.refuse(codeRecordFailed, fmt.Sprintf("capture execution: %v", err))
	}
	fingerprint, ref := c.fingerprintNow(captured, c.source)
	if ref != nil {
		return ref
	}
	c.fingerprint = fingerprint
	manifest := jq.NewObj("schema_version", "2", keyExecutionID, c.id, keyStatus, statusInProgress,
		keyFinders, finderCount, keyFinderSource, c.source)
	setManifestBudget(manifest, c.st.budget)
	manifest.Set(keyFailures, c.failures)
	return c.publish(manifest)
}

func (c *coordinator) captureResumed() *core.RefusalError {
	manifest := c.resume.manifest.Clone()
	c.failures = priorFailures(manifest)
	manifest.Set(keyFailures, c.failures)
	manifest.Set(keyExecutionID, c.id)
	manifest.Set(keyStatus, statusInProgress)
	manifest.Set(keyFinders, finderCount)
	manifest.Set(keyFinderSource, c.source)
	return c.publish(manifest)
}

func (c *coordinator) publish(manifest *jq.Obj) *core.RefusalError {
	manifest.Set(resumeRecordKey, c.resumeRecord(false))
	if ref := writeCoordinator(c.dir, launcherFile, manifest); ref != nil {
		return ref
	}
	c.record = manifest
	return nil
}

func (c *coordinator) persistProgress() *core.RefusalError {
	if c.record == nil {
		return nil
	}
	c.record.Set("artifacts", c.artifacts())
	c.record.Set(keyFailures, c.failures)
	return c.publish(c.record)
}

func (c *coordinator) discoveryArgs(output string, index int) (*launchArgs, *core.RefusalError) {
	procedure, ref := finderProcedure(c.dir, c.st.display(c.dir), c.st.display(filepath.Join(output, reviewFile)), index)
	if ref != nil {
		return nil, ref
	}
	if err := atomic.WriteFileMode(filepath.Join(output, "procedure.md"), procedure, roundEvidenceMode); err != nil {
		return nil, c.st.refuse(codeRecordFailed, fmt.Sprintf("write finder procedure: %v", err))
	}
	target := launchTarget{
		evidence: c.dir, output: output, procedure: filepath.Join(output, "procedure.md"),
		artifact: reviewFile, checker: recordcore.CheckDiscovery,
	}
	if ref := c.bind(filepath.Join(filepath.Base(output), "procedure.md")); ref != nil {
		return nil, ref
	}
	args, ref := c.st.argsForTarget(&c.base.def, c.base.timeout, target)
	if ref == nil {
		args.guard = c.checkpoint(output)
		args.coverageSoft = args.coverage
		args.finder = finderPhase(index)
	}
	return args, ref
}

func (c *coordinator) aggregateResponse() {
	if c.response == nil || c.response.Data == nil {
		return
	}
	c.response.Next = c.st.next(c.dir)
	c.response.Data.Artifact = readcommon.DisplayPath(c.st.req.RepoRootPath(), filepath.Join(c.dir, reviewFile))
	c.response.Data.Record = readcommon.DisplayPath(c.st.req.RepoRootPath(), filepath.Join(c.dir, launcherFile))
}

func (c *coordinator) checkpoint(output string) func() *core.RefusalError {
	return func() *core.RefusalError {
		if ref := c.check(); ref != nil {
			return ref
		}
		return rejectPhaseLinks(output)
	}
}

func (c *coordinator) executionResponse() {
	if c.snapshot == nil {
		return
	}
	if c.response == nil {
		c.response = &core.RunResponse{Repo: c.st.req.Repo, Pr: c.st.req.Pr, At: core.NowUTC(c.st.now())}
	}
	if c.response.Data == nil {
		argv, _ := c.st.displayArgv(c.base)
		c.response.Data = &core.RunData{
			Agent: c.base.def.Name, Binary: c.base.bin, Argv: argv,
			Bundle: readcommon.DisplayPath(c.st.req.RepoRootPath(), c.dir), Timeout: c.base.timeout,
			Budget: c.st.budget,
		}
	}
	counts, status := c.executionCounts()
	failures := make([]core.RunPhaseFailure, 0, len(c.failures))
	for _, row := range c.failures {
		failures = append(failures, core.RunPhaseFailure{
			Phase: jq.StrOf(readcommon.FieldOf(row, keyPhase)), Code: jq.StrOf(readcommon.FieldOf(row, "code")),
		})
	}
	c.response.Data.Execution = &core.RunExecution{
		ID: c.id, Status: status,
		Counts: counts, Failures: failures,
	}
	c.response.Data.Resume = c.resumeData()
	c.response.Resumable = c.resumable
	c.aggregateResponse()
}

func (c *coordinator) executionCounts() (*core.FinderSummary, string) {
	summary := panelcore.CheckExecution(c.dir, nil).Attach(nil)
	if summary == nil {
		c.failed("execution", codeRecordFailed)
		return nil, statusPartial
	}
	status := readcommon.JSONStr(filepath.Join(c.dir, launcherFile), keyStatus)
	if status == "" {
		return summary.Finders, statusPartial
	}
	return summary.Finders, status
}

func (c *coordinator) executionRefusal() *core.RefusalError {
	if c.response == nil || c.response.Data == nil || c.response.Data.Execution == nil ||
		c.response.Data.Execution.Counts != nil {
		return nil
	}
	return c.st.refuse(codeRecordFailed, "the bundle recorded no execution: launcher.json carries no execution id "+
		"and run.json names no execution — the launch died before it recorded one; re-run the launch")
}
