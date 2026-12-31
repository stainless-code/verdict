package postcore

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/controls"
	"github.com/stainless-code/verdict/internal/core"
	packcore "github.com/stainless-code/verdict/internal/core/pack"
	panelcore "github.com/stainless-code/verdict/internal/core/panel"
	recordcore "github.com/stainless-code/verdict/internal/core/record"
	"github.com/stainless-code/verdict/internal/diagram"
	"github.com/stainless-code/verdict/internal/forgejo"
	"github.com/stainless-code/verdict/internal/identity"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/provenance"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/untrusted"
)

const (
	eventApprove       = "APPROVE"
	codeApproveBlocked = "approve-blocked"
)

// Commander is the exec seam every post spawn goes through. The production
// implementation is [exec.Runner].
type Commander interface {
	Run(ctx context.Context, cmd *core.Command) (core.Result, error)
}

// CodePostFailed is the typed refusal for every post-internal failure.
const CodePostFailed = codePostFailed

// CodePostContentChanged is the typed refusal for a real post whose settled
// content is not the digest the caller pinned ([Request.PinnedContentHash]).
const CodePostContentChanged = codePostContentChanged

const codeCanceled = "canceled"

const msgCanceledPost = "canceled before post completed"

// Run executes `post <owner/repo> <pr>`. It never writes stdout/stderr or
// exits; the envelope inputs come back in the response for the adapter to
// render.
func Run(ctx context.Context, req *Request) (*Response, *core.RefusalError) {
	st := &state{warnings: append([]string{}, req.Warnings...)}
	st.req = st.calls.around(req)
	st.flags = req.Flags
	resp, ref := st.run(ctx)
	if ref != nil && st.calls.stopped {
		ref.ContextStopped = true
	}
	return resp, ref
}

func (st *state) run(ctx context.Context) (*Response, *core.RefusalError) {
	if err := ctx.Err(); err != nil {
		return nil, st.withWarnings(&core.RefusalError{Code: codeCanceled, Message: msgCanceledPost})
	}
	if ref := st.checkApproveFlag(); ref != nil {
		return nil, st.withWarnings(ref)
	}
	if ref := st.checkSummaryFlag(); ref != nil {
		return nil, st.withWarnings(ref)
	}
	release, ref := st.openBundle(ctx)
	if ref != nil {
		return nil, st.withWarnings(ref)
	}
	defer release()
	ctx, ref = st.pinBundleHost(ctx)
	if ref != nil {
		return nil, st.withWarnings(ref)
	}
	if ref := st.prepare(ctx); ref != nil {
		return nil, st.withWarnings(ref)
	}
	if ref := st.runGates(ctx); ref != nil {
		return nil, st.withWarnings(ref)
	}
	st.loadStateProvenance()
	return st.publish(ctx)
}

func (st *state) runGates(ctx context.Context) *core.RefusalError {
	if ref := st.loadRunPolicy(); ref != nil {
		return ref
	}
	st.recordHeadFact()
	for _, gate := range []func(context.Context) *core.RefusalError{
		func(context.Context) *core.RefusalError { return st.complianceGate() },
		func(context.Context) *core.RefusalError { return st.bindRequiredGate() },
		st.bindGate, st.recheckGate,
	} {
		if ref := gate(ctx); ref != nil {
			return ref
		}
	}
	return nil
}

func (st *state) checkApproveFlag() *core.RefusalError {
	if ref := st.validateFloor(); ref != nil {
		return ref
	}
	if st.flags.Approve == approveTrue || st.flags.Approve == approveFalse {
		return nil
	}
	return &core.RefusalError{Code: "bad-approve", Message: core.Msgf(msgBadApprove, st.flags.Approve)}
}

func (st *state) checkSummaryFlag() *core.RefusalError {
	switch st.flags.Summary {
	case "", summaryOff, summaryComment:
		return nil
	default:
		return &core.RefusalError{Code: "bad-flags", Message: core.Msgf(msgBadSummary, st.flags.Summary)}
	}
}

func (st *state) summaryMode() string {
	if st.flags.Summary == "" {
		return summaryOff
	}
	return st.flags.Summary
}

type state struct { //nolint:govet // field grouping documents the post run state
	req               *Request
	calls             stopWatch
	warnings          []string
	flags             Flags
	provenanceReceipt *core.ProvenanceReceipt
	review            *jq.Obj
	reviewRaw         []byte
	merged            recordcore.MergeResult
	event             string
	liveSHA           string
	remoteInline      []map[string]any
	previousHead      string
	phash             string
	postedHash        string
	marked            string
	dir               string
	body              string
	banners           []string
	commitID          string
	fetchedSHA        string
	payload           string
	payloads          []string
	extraParts        []string
	live              []liveReview
	findingsFile      string
	now               string
	retryAt           string
	controls          *controls.Snapshot
	comments          []any
	diagram           diagram.Status
	bundle            *readcommon.Bundle
	embedded          int
	driftStale        bool
	liveLoaded        bool
	identity          *identity.Identity
	forced            []core.ForcedPost
	unknownThreads    int
	withheld          []core.WithheldCapability
	policy            *runPolicy
	recorded          *core.ApprovalReceipt
	secretShapes      []string
	judgedShapes      []string
	me                string
	meErr             error
	meLoaded          bool
	inlineLinks       []summaryInlineLink
	summary           *core.PostSummary
}

func (st *state) withWarnings(ref *core.RefusalError) *core.RefusalError {
	ref.Warnings = st.warnings
	return ref
}

func (st *state) store() *readcommon.Bundle {
	if st.bundle == nil {
		st.bundle = readcommon.OpenBundle(st.dir)
	}
	return st.bundle
}

func (st *state) provider() string {
	if prov, present := st.store().ProviderMarker(); present {
		return prov
	}
	return providerGitHub
}

func (st *state) warn(msg string) {
	st.warnings = append(st.warnings, msg)
	st.req.Warn(msg)
}

func (st *state) human(line string) {
	if st.req != nil && st.req.Runtime != nil {
		st.req.Human(line)
	}
}

func (st *state) commander() (Commander, *core.RefusalError) {
	var rt *core.Runtime
	if st.req != nil {
		rt = st.req.Runtime
	}
	if rt == nil || rt.Commander == nil {
		return nil, st.withWarnings(&core.RefusalError{
			Code: CodePostFailed, Message: "post failed: no commander in runtime",
		})
	}
	cmdr, ok := rt.Commander.(Commander)
	if !ok || cmdr == nil {
		return nil, st.withWarnings(&core.RefusalError{
			Code: CodePostFailed, Message: "post failed: no commander in runtime",
		})
	}
	return cmdr, nil
}

type stopWatch struct {
	inner   core.Commander
	stopped bool
}

func (w *stopWatch) around(req *Request) *Request {
	if req.Runtime == nil || req.Commander == nil {
		return req
	}
	watched, rt := *req, *req.Runtime
	w.inner, rt.Commander = rt.Commander, w
	watched.Runtime = &rt
	return &watched
}

func (w *stopWatch) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	res, err := w.inner.Run(ctx, cmd)
	if res.Stopped || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		w.stopped = true
	}
	return res, err //nolint:wrapcheck // a pass-through of the injected commander
}

func (w *stopWatch) SimulatesProcesses() bool { return !core.StartsHostProcesses(w.inner) }

func (st *state) mergeRuntime() core.Runtime {
	var rt core.Runtime
	if st.req.Runtime != nil {
		rt = *st.req.Runtime
	}
	rt.Progress = warnCollector{inner: rt.Progress, warnings: &st.warnings}
	return rt
}

type warnCollector struct {
	inner    core.Progress
	warnings *[]string
}

func (w warnCollector) Human(line string) {
	if w.inner != nil {
		w.inner.Human(line)
	}
}

func (w warnCollector) Warn(msg string) {
	*w.warnings = append(*w.warnings, msg)
	if w.inner != nil {
		w.inner.Warn(msg)
	}
}

func (w warnCollector) Diag(line string) {
	if w.inner != nil {
		w.inner.Diag(line)
	}
}

func refusalOrFailed(err error) *core.RefusalError {
	if ref, ok := errors.AsType[*core.RefusalError](err); ok {
		return ref
	}
	return &core.RefusalError{Code: codePostFailed, Message: core.Msgf("post failed: %v", err)}
}

func (st *state) pinBundleHost(ctx context.Context) (context.Context, *core.RefusalError) {
	host, target := st.store().Host(), core.HostOf(ctx)
	if host != "" && target != "" && target != host {
		return ctx, hostMismatch("the target is on %s, but this bundle was fetched from %s, so its review belongs "+
			"to that host's pull request; fetch the target again, or pass the target on %s", target, host, host)
	}
	host = cmp.Or(host, target)
	if ref := st.hostRefusal(host); ref != nil {
		return ctx, ref
	}
	return core.WithHost(ctx, host), nil
}

func (st *state) hostRefusal(host string) *core.RefusalError {
	provider := st.provider()
	cliHost := provider == providerGitHub || provider == providerGitLab
	switch {
	case provider == providerGitLab && strings.Contains(host, ":"):
		return core.GlabDefaultConflict(host, func(name string) string { return st.env()[name] })
	case cliHost && strings.Contains(host, ":"):
		return hostMismatch("this bundle is on %s, but gh's --hostname never takes a port, so no call can be pinned "+
			"to that host and post refuses even for a typed pair; publish the review from the host's web "+
			"interface, or serve the host on its default port and re-fetch", host)
	case cliHost && host == "" && !st.flags.DryRun:
		return hostMismatch("this bundle records no review URL and the target names no host, so post cannot tell " +
			"which host the review belongs on and would write it to the CLI's default host; " +
			"re-fetch the target, or pass it as a pull request URL")
	case provider == providerForgejo:
		return forgejoHostRefusal(host, core.EnvHostAuthority(st.env()[forgejo.EnvHost]))
	}
	return nil
}

func forgejoHostRefusal(host, configured string) *core.RefusalError {
	if host == "" || configured == "" || configured == host {
		return nil
	}
	return hostMismatch("this bundle is on %s, but FORGEJO_HOST names %s and every Forgejo call goes there "+
		"with FORGEJO_TOKEN; set FORGEJO_HOST and FORGEJO_TOKEN for %s", host, configured, host)
}

func hostMismatch(format string, a ...any) *core.RefusalError {
	return &core.RefusalError{Code: core.CodeHostMismatch, Message: core.Msgf(format, a...)}
}

// openBundle keeps a fetch out until the review is posted: what goes to the
// host must be about the change that was read. A dry run sends nothing and
// takes no lock.
func (st *state) openBundle(ctx context.Context) (release func(), ref *core.RefusalError) {
	st.dir, ref = readcommon.ResolveWritableBundleDir(st.req.RepoRootPath(), st.req.Pr)
	if ref != nil {
		return nil, ref
	}
	release, ref = func() {}, readcommon.FetchUnfinished(st.req.RepoRootPath(), st.dir)
	if !st.flags.DryRun {
		release, ref = readcommon.HoldBundle(ctx, st.req.RepoRootPath(), st.dir)
	}
	if ref != nil {
		return nil, ref
	}
	if ref := st.checkBundle(); ref != nil {
		release()
		return nil, ref
	}
	return release, nil
}

func (st *state) prepare(ctx context.Context) *core.RefusalError {
	st.event = eventComment
	if ref := st.hostAuthGate(); ref != nil {
		return ref
	}
	if ref := st.loadReview(); ref != nil {
		return ref
	}
	if ref := st.secretScanGate(); ref != nil {
		return ref
	}
	st.commitID = st.store().Head()

	st.checkDrift(ctx)
	if ref := st.checkRecordFresh(); ref != nil {
		return ref
	}
	if err := recordcore.EnsureHunksSnapshot(st.mergeRuntime(), st.dir); err != nil {
		return refusalOrFailed(err)
	}
	st.now = st.req.TimeUTC()
	st.findingsFile = st.dir + "/findings.json"
	if st.flags.DryRun {
		st.findingsFile = st.dir + "/findings.dryrun.json"
	}
	if ref := st.merge(ctx); ref != nil {
		return ref
	}
	return st.settledSecretGate()
}

func (st *state) publish(ctx context.Context) (*Response, *core.RefusalError) {
	st.finalizeBody()
	st.preflight()
	st.buildPayloads()
	if ref := st.pinnedContentGate(); ref != nil {
		return nil, st.withWarnings(ref)
	}
	st.eventLine()
	if st.flags.DryRun {
		return st.dryRunResponse(ctx)
	}
	if st.req.JSONMode {
		st.human("dry-run flag missing with --json on a real post is allowed; envelope follows the post")
	}
	st.collectIdentity(ctx)
	if ref := st.refreshRemote(ctx); ref != nil {
		return nil, st.withWarnings(ref)
	}
	if ref := st.remoteDiff(); ref != nil {
		return nil, st.withWarnings(ref)
	}
	return st.submit(ctx)
}

func (st *state) pinnedContentGate() *core.RefusalError {
	pinned := st.req.PinnedContentHash
	if st.flags.DryRun || pinned == "" || pinned == st.postedHash {
		return nil
	}
	return &core.RefusalError{Code: codePostContentChanged, Message: core.Msgf(msgPostContentChanged, pinned, st.postedHash)}
}

func (st *state) checkBundle() *core.RefusalError {
	if strings.HasPrefix(st.req.Pr, localPrefix) {
		return &core.RefusalError{Code: "no-pr-target", Message: msgNoPRTarget}
	}
	if prov := st.provider(); !core.CapabilitiesFor(prov).Post {
		return &core.RefusalError{Code: codeProviderUnimplemented, Message: core.Msgf(msgProviderUnimplemented, prov)}
	}
	if !readcommon.IsDir(st.dir) {
		return &core.RefusalError{Code: codeMissingBundle, Message: core.Msgf(msgMissingBundlePost, st.dir, st.req.Repo, st.req.Pr)}
	}
	if ref := st.missingReview(); ref != nil {
		return ref
	}
	if !exists(st.dir + "/full.diff") {
		return &core.RefusalError{Code: codeMissingDiff, Message: core.Msgf(msgMissingDiffPost, st.dir)}
	}
	if err := recordcore.EnsureStore(st.dir); err != nil {
		return refusalOrFailed(err)
	}
	switch prState := st.store().State(); prState {
	case "":
		st.warn("PR state unknown (re-fetch to record it) — proceeding")
	case statusOpen:
	default:
		return &core.RefusalError{Code: "pr-not-open", Message: core.Msgf(msgPRNotOpen, prState)}
	}
	return st.gateControls()
}

func (st *state) gateControls() *core.RefusalError {
	snap, ref := controls.Gate(st.dir, readcommon.BundleBase(st.dir, st.store()))
	st.controls = snap
	if ref != nil {
		return ref
	}
	return packcore.CheckLock(snap)
}

func (st *state) missingReview() *core.RefusalError {
	if ref := st.unfinishedReview(readcommon.ReviewUnfinished(st.dir), nil); ref != nil {
		return ref
	}
	if exists(st.flags.ReviewFile) {
		return nil
	}
	if left := panelcore.NoReviewLeft(st.dir); left != nil && recordcore.InBundle(st.dir, st.flags.ReviewFile) {
		return left
	}
	return readcommon.NameEarlierReview(&core.RefusalError{
		Code: codeMissingReviewFile, Message: core.Msgf(msgReviewMissing, st.flags.ReviewFile),
		RunAgain: recordcore.InBundle(st.dir, st.flags.ReviewFile) && panelcore.CheckExecution(st.dir, nil).Active,
	}, st.req.RepoRootPath(), st.dir)
}

// unfinishedReview refuses a file of a bundle whose reviewer did not finish.
// It also refuses a copy of its review, which raw is once it was read.
func (st *state) unfinishedReview(unfinished *readcommon.Unfinished, raw []byte) *core.RefusalError {
	if unfinished == nil || !recordcore.InBundle(st.dir, st.flags.ReviewFile) && !recordcore.SameReview(st.dir, raw) {
		return nil
	}
	return unfinished.Refusal(st.req.RepoRootPath(), st.dir)
}

func (st *state) loadReview() *core.RefusalError {
	var review *jq.Obj
	var raw []byte
	var err error
	mark := readcommon.UnfinishedAround(st.dir, func() { review, raw, err = recordcore.LoadReview(st.dir, st.flags.ReviewFile) })
	if ref := st.unfinishedReview(mark, raw); ref != nil {
		return ref
	}
	if err != nil {
		return refusalOrFailed(err)
	}
	st.review, st.reviewRaw = review, raw
	readcommon.WarnContextSources(st.dir, review, st.warn)
	return nil
}

func (st *state) checkDrift(ctx context.Context) {
	st.fetchedSHA = st.store().Head()
	live, err := st.readLiveSHA(ctx)
	if err != nil {
		live = ""
	}
	st.liveSHA = live
	if live != "" && st.fetchedSHA != "" && live != st.fetchedSHA {
		st.driftStale = true
		fetched, liveShort := readcommon.ShortSHA(st.fetchedSHA), readcommon.ShortSHA(live)
		st.warn(fmt.Sprintf(msgDriftMoved, fetched, liveShort, st.req.Repo, st.req.Pr, fetched))
		st.banners = append(st.banners, fmt.Sprintf(msgDriftNote, untrusted.CodeSpan(fetched),
			untrusted.CodeSpan(liveShort), st.deltaFetch()))
	} else if live == "" {
		st.warn("live SHA lookup failed — proceeding on fetched hunks")
	}
}

func (st *state) deltaFetch() string {
	return untrusted.CodeSpan(fmt.Sprintf("verdict fetch %s %s --base-sha %s",
		st.req.Repo, st.req.Pr, readcommon.ShortSHA(st.fetchedSHA)))
}

func (st *state) commanderOrNil() Commander {
	var rt *core.Runtime
	if st.req != nil {
		rt = st.req.Runtime
	}
	if rt == nil || rt.Commander == nil {
		return nil
	}
	cmdr, ok := rt.Commander.(Commander)
	if !ok {
		return nil
	}
	return cmdr
}

func (st *state) readLiveSHA(ctx context.Context) (string, error) {
	_, reader, _ := hostFor(st.provider())
	return reader.liveSHA(ctx, st.commanderOrNil(), st.env(), st.req.Repo, st.req.Pr)
}

func (st *state) selfLogin(ctx context.Context) (string, error) {
	_, reader, _ := hostFor(st.provider())
	self, err := reader.selfLogin(ctx, st.commanderOrNil(), st.env())
	return self.Login, err
}

func (st *state) recheck(ctx context.Context) (int, string, error) {
	return recheckThreads(ctx, st.commanderOrNil(), st.env(), st.provider(), st.req.Repo, st.req.Pr, st.dir)
}

func (st *state) hostAuthGate() *core.RefusalError {
	_, reader, _ := hostFor(st.provider())
	return reader.auth(st.env())
}

func (st *state) env() map[string]string {
	if st.req != nil && st.req.Runtime != nil {
		return st.req.Env
	}
	return nil
}

func (st *state) applyApprovedFlag() {
	if st.flags.Approve == approveFalse && st.merged.Approval != nil && st.merged.Approval.Approved {
		st.flags.Approve = approveTrue
	}
}

func (st *state) merge(ctx context.Context) *core.RefusalError {
	caps := core.CapabilitiesFor(st.provider())
	rt := st.mergeRuntime()
	rs, ref := config.VerifyRunState(st.dir)
	if ref != nil {
		return ref
	}
	res, err := recordcore.Merge(ctx, &rt, &recordcore.MergeParams{
		Dir: st.dir, Prov: st.provider(),
		HeadFull: st.commitID,
		Review:   st.review, ReviewRaw: st.reviewRaw,
		Root: st.req.RootPath(), RepoRoot: st.req.RepoRootPath(),
		Banners: st.banners,
		DryRun:  st.flags.DryRun, FindingsFile: st.findingsFile, NoPersist: st.req.NoPersist,
		Effective: st.req.Effective, Forces: st.req.Forces,
		Repo: st.req.Repo, Pr: st.req.Pr, Cmd: "post", Controls: st.controls,
		RequireCoverage: st.flags.RequireCoverage,
		Run:             rs, MinSeverity: st.flags.MinSeverity,
		RequireRigor:    st.req.RequireRigor,
		BodyOnlyAnchors: !caps.InlineAnchors,
	})
	if err != nil {
		return refusalOrFailed(err)
	}
	st.merged, st.body, st.diagram = res, res.Body, res.Diagram
	st.recordAnchorGap(caps, res.NMoved)
	st.adoptStoredApproval()
	st.applyApprovedFlag()
	return st.rigorGate()
}

func (st *state) bindGate(ctx context.Context) *core.RefusalError {
	if st.unbound() {
		return nil
	}
	if st.flags.RequestChanges {
		st.event = st.applyVerdictGap(eventRequestChanges)
	} else if st.flags.Approve == approveTrue {
		if ref := st.approveGate(); ref != nil {
			return ref
		}
	}
	if st.event == eventComment {
		return nil
	}
	return st.authorGate(ctx)
}

type verdictLoss struct {
	capability string
	message    string
	posted     string
}

func verdictGap(caps core.HostCapabilities, event string) verdictLoss {
	switch event {
	case eventRequestChanges:
		if !caps.RequestChanges {
			return verdictLoss{capability: core.CapabilityRequestChanges, message: msgNoChangesEvent, posted: eventRequestChanges}
		}
	case eventApprove:
		if !caps.Approve {
			return verdictLoss{capability: core.CapabilityApprove, message: msgNoApproveEvent, posted: eventComment}
		}
	}
	return verdictLoss{posted: event}
}

func (st *state) applyVerdictGap(event string) string {
	caps := core.CapabilitiesFor(st.provider())
	loss := verdictGap(caps, event)
	if loss.capability == "" {
		return loss.posted
	}
	st.warn(fmt.Sprintf(loss.message, hostLabel(st.provider())))
	st.withhold(caps, loss.capability, event)
	return loss.posted
}

func (st *state) withhold(caps core.HostCapabilities, capability, requestedEvent string) {
	reason := caps.ReasonFor(capability)
	if reason == "" {
		return
	}
	for _, recorded := range st.withheld {
		if recorded.Capability == capability {
			return
		}
	}
	st.withheld = append(st.withheld, core.WithheldCapability{
		Capability: capability, Reason: reason, RequestedEvent: requestedEvent,
	})
}

func (st *state) recordAnchorGap(caps core.HostCapabilities, moved int) {
	if caps.InlineAnchors || moved == 0 {
		return
	}
	st.warn(fmt.Sprintf(msgNoInlineAnchors, hostLabel(st.provider()), moved))
	st.withhold(caps, core.CapabilityInlineAnchors, "")
}

func (st *state) unbound() bool {
	wantBind := st.flags.Approve == approveTrue || st.flags.RequestChanges
	if wantBind && !st.flags.Bind {
		st.warn("binding verdict downgraded to COMMENT (pass --bind to bind)")
	}
	return !wantBind || !st.flags.Bind
}

func (st *state) approveGate() *core.RefusalError {
	if st.applyVerdictGap(eventApprove) == eventComment {
		return nil
	}
	nOpen := recordcore.CountStatus(st.merged.Entries, statusOpen)
	nDeferred := recordcore.CountStatus(st.merged.Entries, "deferred")
	if nOpen+nDeferred > 0 && !st.flags.Force {
		return &core.RefusalError{Code: codeApproveBlocked, Message: core.Msgf(msgApproveBlocked, nOpen, nDeferred)}
	}
	if ref := st.approvalBlockers(); ref != nil {
		return ref
	}
	if !st.driftStale {
		st.event = eventApprove
		return nil
	}
	st.downgradeStale()
	return nil
}

func (st *state) approvalBlockers() *core.RefusalError {
	for _, gate := range []func() *core.RefusalError{
		st.evidenceGate, st.specGate, st.coverageGate,
		st.privacyConflictGate, st.deepValidationGate, st.lensApprovalGate, st.headGate,
	} {
		if ref := gate(); ref != nil {
			return ref
		}
	}
	return nil
}

func (st *state) downgradeStale() {
	st.warn(fmt.Sprintf(msgStaleDowngrade, readcommon.ShortSHA(st.fetchedSHA), readcommon.ShortSHA(st.liveSHA),
		st.req.Repo, st.req.Pr, readcommon.ShortSHA(st.fetchedSHA)))
	note := fmt.Sprintf(msgStaleNote, st.deltaFetch())
	st.banners = append([]string{note}, st.banners...)
	st.event = eventComment
}

func (st *state) authorGate(ctx context.Context) *core.RefusalError {
	author := st.store().Author()
	me, rerr := st.cachedSelfLogin(ctx)
	if rerr != nil {
		me = ""
	}
	switch {
	case author != "" && me != "" && author == me:
		st.warn("self-authored PR — binding verdict downgraded to COMMENT")
		st.event = eventComment
	case me == "":
		st.warn(fmt.Sprintf("could not verify PR authorship — proceeding, %s may refuse a self-verdict", hostLabel(st.provider())))
	}
	return nil
}

func (st *state) recheckGate(ctx context.Context) *core.RefusalError {
	if st.requiresCheck(config.CheckNoLiveThreads) {
		return st.liveThreadsGate(ctx)
	}
	return st.legacyRecheckGate(ctx)
}

func (st *state) liveThreadsGate(ctx context.Context) *core.RefusalError {
	count, reason, readable := st.liveThreads(ctx)
	st.observeLiveThreads(count, readable, reason)
	if st.event != "APPROVE" {
		return nil
	}
	return st.unmetRefusal(config.CheckNoLiveThreads, msgHintThreads)
}

func (st *state) liveThreads(ctx context.Context) (int, string, bool) {
	count, reason, err := st.recheck(ctx)
	if err != nil {
		if reason == "" {
			reason = err.Error()
		}
		return 0, reason, false
	}
	return count, "", true
}

func (st *state) legacyRecheckGate(ctx context.Context) *core.RefusalError {
	if st.event != "APPROVE" || st.flags.DryRun {
		return nil
	}
	liveOpen, downgraded := st.probeRecheck(ctx)
	if downgraded {
		return nil
	}
	storedOpen := recordcore.CountStatus(st.merged.Entries, statusOpen)
	blocked := liveOpen > storedOpen
	if blocked && !st.flags.Force {
		nOpen := storedOpen
		return &core.RefusalError{Code: codeApproveBlocked, Message: core.Msgf(msgApproveBlockedLive, liveOpen, nOpen, liveOpen-nOpen)}
	}
	if blocked {
		st.unknownThreads = liveOpen - storedOpen
	}
	return nil
}

func (st *state) probeRecheck(ctx context.Context) (int, bool) {
	liveOpen, reason, err := st.recheck(ctx)
	if err == nil {
		return liveOpen, false
	}
	st.warn("live thread recheck unreachable — downgrading to COMMENT (posting on local findings only)")
	note := "> ⚠️ Note: live thread recheck unreachable (" + untrusted.InlineProse(reason) +
		"); posting as COMMENT instead of " + eventApprove + "."
	st.banners = append([]string{note}, st.banners...)
	st.event = eventComment
	return 0, true
}

func (st *state) preflight() {
	res := st.merged
	nOpen := recordcore.CountStatus(res.Entries, statusOpen)
	nDeferred := recordcore.CountStatus(res.Entries, "deferred")
	nAddressed := recordcore.CountStatus(res.Entries, "addressed")
	nTerminal := recordcore.CountStatus(res.Entries, "wont-fix") + recordcore.CountStatus(res.Entries, "false-positive")
	commit := readcommon.ShortSHA(st.commitID)
	st.human(core.Msgf("preflight: body=%s (%d chars) | anchors: %d inline, %d moved | "+
		"findings: %d open, %d deferred, %d addressed, %d terminal | hunks indexed: %d | event=%s sha=%s",
		res.Marker, len(st.body), res.NKept, res.NMoved, nOpen, nDeferred, nAddressed, nTerminal, res.HunkN, st.event, commit))
	switch {
	case nOpen > 0 && readcommon.ShortSHA(st.commitID) != "":
		st.human(core.Msgf("next: address open threads, then fetch --base-sha %s for the delta", readcommon.ShortSHA(st.commitID)))
	case nOpen > 0:
		st.human("next: address open threads")
	default:
		st.human("next: none open — nothing to address")
	}
}

func (st *state) eventLine() {
	resolved := 0
	if rv, ok := st.review.Get("resolved"); ok {
		resolved = len(jq.Elements(rv))
	}
	st.human(core.Msgf("» event=%s inline=%d embedded=%d resolved_count=%d",
		st.event, st.merged.NKept, st.embedded, resolved))
}

func (st *state) duplicateGuard() *core.RefusalError {
	if ref := st.duplicateRefusal(); ref != nil {
		if st.flags.Force {
			st.forceBypass(ref.Code, nil, nil, nil)
			return nil
		}
		return ref
	}
	return nil
}

func (st *state) runGuards(ctx context.Context) *core.RefusalError {
	if st.flags.DryRun {
		return nil
	}
	if ref := st.finalizerGuard(); ref != nil {
		return ref
	}
	return st.patchGuard(ctx)
}

func (st *state) identityCommander() core.Commander {
	var rt *core.Runtime
	if st.req != nil {
		rt = st.req.Runtime
	}
	if rt == nil {
		return nil
	}
	return rt.Commander
}

func (st *state) duplicateRefusal() *core.RefusalError {
	if exists(st.dir + "/.posted_" + st.phash) {
		return duplicatePayloadRefusal()
	}
	return st.liveDuplicatePayload()
}

func (st *state) finalizerGuard() *core.RefusalError {
	if st.commitID == "" {
		return nil
	}
	if ref, bypass := st.sameSHARefusal(); ref != nil {
		if st.flags.Force {
			st.forced = append(st.forced, bypass)
			return nil
		}
		return ref
	}
	return nil
}

func (st *state) sameSHARefusal() (*core.RefusalError, core.ForcedPost) {
	if exists(st.dir + "/post.json") {
		storedHead, readable := st.store().PostedHead()
		switch {
		case !readable:
			st.warn("post record unreadable — proceeding, will refresh it on success")
		case storedHead == "":
			st.warn("post record carries no head — proceeding, will refresh it on success")
		case storedHead == st.commitID:
			storedAt := st.postedAt()
			return &core.RefusalError{Code: codeAlreadyPosted, Message: core.Msgf(msgAlreadyPosted,
					readcommon.ShortSHA(st.commitID), storedAt, st.req.Repo, st.req.Pr,
					readcommon.ShortSHA(storedHead))},
				core.ForcedPost{Reason: codeAlreadyPosted, PreviousHead: &storedHead}
		}
	}
	if ref := st.liveAlreadyPosted(); ref != nil {
		head := st.commitID
		return ref, core.ForcedPost{Reason: codeAlreadyPosted, PreviousHead: &head}
	}
	return nil, core.ForcedPost{}
}

func (st *state) forceBypass(code string, patchID, prevBundle, prevHead *string) {
	st.forced = append(st.forced, core.ForcedPost{Reason: code, PatchID: patchID, PreviousBundle: prevBundle, PreviousHead: prevHead})
}

func (st *state) patchGuard(ctx context.Context) *core.RefusalError {
	if st.flags.DryRun {
		return nil
	}
	cur, ok := identity.Verify(ctx, st.identityCommander(), st.dir,
		st.commitID, readcommon.BundleBase(st.dir, st.store()))
	if !ok {
		st.warn("patch identity unavailable — dedupe by SHA only")
		return nil
	}
	if cur.PatchID == nil {
		return nil
	}
	st.identity = cur
	match := scanPatchSiblings(st.dir, cur)
	if match == nil {
		return nil
	}
	if st.flags.Force {
		st.forceBypass("already-reviewed-patch", cur.PatchID, &match.bundle, &match.head)
		return nil
	}
	return &core.RefusalError{Code: "already-reviewed-patch", Message: core.Msgf(
		"already-reviewed-patch: patch %s was posted from %s at head %s (%s) — "+
			"refusing a duplicate review of the same change (pass --force to post again)",
		*cur.PatchID, filepath.ToSlash(filepath.Join(filepath.Dir(st.dir), match.bundle)),
		readcommon.ShortSHA(match.head), match.postedAt)}
}

type patchSibling struct {
	bundle   string
	head     string
	postedAt string
}

func scanPatchSiblings(dir string, cur *identity.Identity) *patchSibling {
	parent := filepath.Dir(dir)
	entries, err := os.ReadDir(parent)
	if err != nil {
		return nil
	}
	self := filepath.Base(dir)
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == self {
			continue
		}
		if sib := siblingMatch(parent, dir, entry.Name(), cur); sib != nil {
			return sib
		}
	}
	return nil
}

func siblingMatch(parent, current, bundle string, cur *identity.Identity) *patchSibling {
	sibDir := parent + "/" + bundle
	store := readcommon.OpenBundle(sibDir)
	patch, kind, ok := identity.CompletedPatch(store.PostMap())
	if !ok {
		return nil
	}
	claim := &identity.Identity{PatchID: &patch, PatchIDKind: kind}
	if !identity.Match(cur, claim) {
		return nil
	}
	if !readcommon.SameRepo(current, sibDir) {
		return nil
	}
	head, _ := store.PostedHead()
	at, present := store.PostedAt()
	if !present {
		at = unknownTime
	}
	return &patchSibling{bundle: bundle, head: head, postedAt: at}
}

func (st *state) postedAt() string {
	at, present := st.store().PostedAt()
	if !present {
		return unknownTime
	}
	return at
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func (st *state) collectIdentity(ctx context.Context) {
	if _, err := os.Lstat(st.dir + "/identity.json"); errors.Is(err, os.ErrNotExist) {
		return
	}
	current, ok := identity.Verify(ctx, st.identityCommander(), st.dir, st.commitID, readcommon.BundleBase(st.dir, st.store()))
	if !ok {
		st.warn("patch identity unavailable — provenance omitted")
		return
	}
	if current.PatchID != nil {
		st.identity = current
	}
}

func (st *state) loadStateProvenance() {
	rec, exists, err := provenance.ReadReceipt(st.dir)
	if err == nil && exists {
		st.provenanceReceipt = rec
		return
	}
	if !st.flags.Provenance {
		return
	}
	if err != nil {
		st.warn(fmt.Sprintf("provenance receipt malformed (%v) — degrading cleanly", err))
	} else {
		st.warn("provenance receipt absent (" + provenance.ReceiptFile + " not found in bundle)")
	}
	st.provenanceReceipt = provenance.EmptyReceipt()
}

func (st *state) applyProvenance(data *core.PostData) {
	if !st.flags.Provenance {
		return
	}
	truncated := provenance.MergeTruncated(st.provenanceReceipt, readcommon.BundleTruncation(st.dir))
	data.ProvenanceEnabled = true
	data.ProvenanceReceipt = st.provenanceReceipt
	data.ProvenanceTruncated = truncated
}

func (st *state) printProvenanceTable() {
	if !st.flags.Provenance || st.req.JSONMode {
		return
	}
	truncated := provenance.MergeTruncated(st.provenanceReceipt, readcommon.BundleTruncation(st.dir))
	for _, line := range provenance.FormatTable(st.provenanceReceipt, truncated) {
		st.human(core.Msgf("%s", line))
	}
}
