// Package readycore is the ready verb's domain service: the readiness
// advisory over live PR state (checks, threads, draft/conflict,
// description). Advisory runs exit 0; --check exits 0 when the
// recommendation is review. All gh reads go through the injected
// commander; the probe stderr stages beside the bundle as an owner-only
// sidecar. internal/ready owns argv parsing, progress routing, envelope
// rendering, and exit mapping.
package readycore

import (
	"cmp"
	"context"
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/azure"
	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/approval"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	panelcore "github.com/stainless-code/verdict/internal/core/panel"
	postcore "github.com/stainless-code/verdict/internal/core/post"
	threadscore "github.com/stainless-code/verdict/internal/core/threads"
	verifycore "github.com/stainless-code/verdict/internal/core/verify"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/untrusted"
)

// Request carries the resolved ready invocation: the shared read runtime
// plus the --check gate flag. Check is the CLI's exit gate alone, so it stays
// out of the MCP tool schema (`json:"-"`): the MCP tool is the advisory read,
// like report, and cannot fail an exit.
type Request struct { //nolint:govet // field grouping documents the request surface
	core.ReadRequest
	WaitFor     string `enum:"build" json:"wait_for"`
	Timeout     string
	PollRuntime PollRuntime `json:"-"`
	Check       bool        `json:"-"`
	Filter      bool        `json:"-"`
	Warnings    []string
}

// Response carries the completed advisory: the envelope fields, the gate
// outcome, and the typed data profile. Human lines stream live through the
// runtime progress observer, so the response carries no rendered lines.
type Response struct { //nolint:govet // field grouping documents the response surface
	Repo       string
	Pr         string
	At         string
	Next       string
	Warnings   []string
	Data       *Data
	Ready      bool
	GateFailed bool // --check failed: the recommendation is not review
}

// Data is the ready verb's --json data profile. Field order is the published
// jq construction order.
type Data struct { //nolint:govet // field order is the published property order
	Wait             *WaitData
	Ready            bool
	Recommendation   string
	Blockers         []Blocker
	State            string
	Draft            bool
	Mergeable        string
	MergeState       string
	CI               CICounts
	ThreadsOpen      int
	DescriptionChars int
}

// Blocker is one readiness blocker with its recovery action.
type Blocker struct {
	Kind   string
	Detail string
	Action string
}

// CICounts is the live CI check tally.
type CICounts struct {
	Failing int
	Total   int
}

// Wire renders the profile in published wire order.
func (d *Data) Wire() *jq.Obj {
	blockers := make([]any, 0, len(d.Blockers))
	for _, b := range d.Blockers {
		blockers = append(blockers, jq.NewObj(
			"kind", b.Kind,
			"detail", b.Detail,
			"action", b.Action,
		))
	}
	out := jq.NewObj(
		"ready", d.Ready,
		"recommendation", d.Recommendation,
		"blockers", blockers,
		"state", d.State,
		"draft", d.Draft,
		keyMergeable, d.Mergeable,
		keyMergeState, d.MergeState,
		"ci", jq.NewObj("failing", d.CI.Failing, "total", d.CI.Total),
		"threads_open", d.ThreadsOpen,
		"description_chars", d.DescriptionChars,
	)
	if d.Wait != nil {
		out.Set("wait", d.Wait.Wire())
	}
	return out
}

type state struct {
	req          *Request
	policy       *config.ReadCompliance
	warnings     []string
	requiredGaps []string
	live         map[string]any
	azureLatest  azure.Iteration
	storeProblem string
	pr           string
	rec          string
	mergeable    string
	mergeState   string
	prState      string
	repo         string
	provider     string
	blockers     []Blocker
	threadsOpen  int
	bodyLen      int
	ciTotal      int
	ciFail       int
	ready        bool
	draft        bool
}

const (
	recWait   = "wait"
	recReview = "review"
)

// The blocker kinds the reviewer owes rather than the author.
const (
	kindProfileWork        = "profile-work"
	kindCompliancePending  = "compliance-pending"
	kindReviewInsufficient = "review-insufficient"
	kindComplianceUnknown  = "compliance-unknown"
	kindComplianceConflict = "compliance-conflict"
)

// kindStoreUnreadable is a findings store that exists but cannot be read.
// record and post refuse the same store, so neither the author nor the review
// can clear it: an operator restores or removes the file.
const kindStoreUnreadable = "store-unreadable"

const hashSep = "#"

const (
	mergeUnknown     = "UNKNOWN"
	mergeMergeable   = "MERGEABLE"
	mergeConflicting = "CONFLICTING"
	mergeClean       = "CLEAN"
	keyResolved      = "resolved"
	keyDeleted       = "deleted"
)

const newline = "\n"

const (
	commentOpen  = "<!--"
	commentClose = "-->"
)

func runNow(ctx context.Context, req *Request) (*Response, *core.RefusalError) {
	st := &state{
		req:      req,
		repo:     req.Repo,
		pr:       req.Pr,
		warnings: append([]string{}, req.Warnings...),
	}
	if err := ctx.Err(); err != nil {
		return nil, &core.RefusalError{Code: codeCanceled, Message: "canceled before ready completed"}
	}
	if ref := loadState(ctx, st); ref != nil {
		return nil, ref
	}
	return st.finish(), nil
}

func (st *state) warn(msg string) {
	st.warnings = append(st.warnings, msg)
	st.req.Warn(msg)
}

// human prints one line of the human surface. A blocker quotes a path, a
// clause, or a check name a stranger chose, and the envelope keeps those raw,
// so the fold lives here: a newline in a value cannot forge a second line.
func (st *state) human(line string) {
	if st.req.Runtime != nil {
		st.req.Human(untrusted.Line(line))
	}
}

func (st *state) diag(line string) {
	if st.req.Runtime != nil {
		st.req.Diag(line)
	}
}

func (st *state) withWarnings(ref *core.RefusalError) *core.RefusalError {
	ref.Warnings = st.warnings
	return ref
}

func (st *state) commander() core.Commander {
	var commander core.Commander
	if rt := st.runtime(); rt != nil {
		commander = rt.Commander
	}
	return commander
}

func (st *state) env() map[string]string {
	if rt := st.runtime(); rt != nil {
		return rt.Env
	}
	return nil
}

func (st *state) runtime() *core.Runtime {
	return st.req.Runtime
}

// finish builds the response. The --check gate follows the recommendation, not
// the blocker list: it guards the review, so a blocker only the review can
// clear (its own pending check, owed work) must not stop the review from
// running. Ready keeps its full meaning; a recommendation not set fails the
// gate.
func (st *state) finish() *Response {
	st.emitHuman()
	next := "nudge the author instead of reviewing"
	switch st.rec {
	case recReview:
		next = "fetch + review"
	case recWait:
		next = "hold the review — re-run ready later"
	}
	return &Response{
		Repo:       st.repo,
		Pr:         st.pr,
		At:         st.req.TimeUTC(),
		Next:       next,
		Warnings:   st.warnings,
		Data:       st.data(),
		Ready:      st.ready,
		GateFailed: st.req.Check && st.rec != recReview,
	}
}

func (st *state) data() *Data {
	return &Data{
		Ready:            st.ready,
		Recommendation:   st.rec,
		Blockers:         st.blockers,
		State:            st.prState,
		Draft:            st.draft,
		Mergeable:        st.mergeable,
		MergeState:       st.mergeState,
		CI:               CICounts{Failing: st.ciFail, Total: st.ciTotal},
		ThreadsOpen:      st.threadsOpen,
		DescriptionChars: st.bodyLen,
	}
}

func loadState(ctx context.Context, st *state) *core.RefusalError {
	dir, ref := readcommon.ResolveBundleDir(st.req.RepoRootPath(), st.pr)
	if ref != nil {
		return st.withWarnings(ref)
	}
	if isLocalDir(dir) {
		return st.withWarnings(&core.RefusalError{
			Code:    codeNoPRTarget,
			Message: "ready needs a PR bundle (fetch owner/repo N first); local bundles have no live checks to advise on",
		})
	}
	host, ref := st.readyHost(dir)
	if ref != nil {
		return ref
	}
	if !isRegular(dir + "/PR.json") {
		return st.withWarnings(&core.RefusalError{
			Code:    codeMissingBundle,
			Message: core.Msgf("missing %s/PR.json (run fetch %s %s first)", dir, st.repo, st.pr),
		})
	}
	if ref := host.live(ctx, st, dir); ref != nil {
		return ref
	}
	if err := host.checks(ctx, st); err != nil {
		st.blockers = append(st.blockers, unknownChecksBlocker(err))
	}
	if ref := liveThreads(ctx, st); ref != nil {
		return ref
	}
	loadPolicyCompliance(st, dir)
	computeReadiness(st)
	return nil
}

const providerGitHub = "github"

func isLocalDir(dir string) bool {
	return readcommon.IsLocalBundleDir(dir)
}

func isRegular(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular()
}

func githubLive(ctx context.Context, st *state, dir string) *core.RefusalError {
	stdout, stderr, ok := coreexec.Gh(ctx, st.commander(), "pr", "view", st.pr, "--repo", st.repo,
		"--json", "isDraft,mergeable,mergeStateStatus,body,state,headRefOid")
	writeErrFile(st, dir+"/.ready.err", stderr)
	if !ok {
		return st.withWarnings(&core.RefusalError{
			Code:    waitReadCode,
			Message: core.Msgf("could not read live PR state for %s"+hashSep+"%s: %s", st.repo, st.pr, firstLine(stderr)),
		})
	}
	doc, derr := jq.Decode([]byte(stdout))
	if derr != nil {
		st.live = map[string]any{}
	} else if m, ok := jq.AsMap(doc); ok {
		st.live = m
	} else {
		st.live = map[string]any{}
	}
	applyLive(st, dir)
	return nil
}

// applyLive folds the canonical live map into the advisory: the stale
// warning, the draft/mergeable/state reads, and the unknown-mergeability
// warning. Both hosts decode onto the same keys first, so this tail runs
// once for either provider.
func applyLive(st *state, dir string) {
	fetched := readcommon.PrField(dir, readyHeadSHA)
	liveHead := liveString(st.live, keyHeadRefOid)
	if fetched != "" && liveHead != "" && fetched != liveHead {
		st.warn("bundle stale (fetched " + readcommon.ShortSHA(fetched) + ", live " +
			readcommon.ShortSHA(liveHead) + ") — re-fetch before review, advice reads live")
	}
	st.draft = liveString(st.live, keyIsDraft) == "true"
	st.mergeable = liveOr(st.live, keyMergeable, mergeUnknown)
	st.mergeState = liveOr(st.live, keyMergeState, mergeUnknown)
	st.prState = liveOr(st.live, "state", mergeUnknown)
	st.bodyLen = bodyLength(liveBody(st.live))
	if st.mergeable == mergeUnknown && st.mergeState == mergeUnknown && !slices.ContainsFunc(st.blockers, signalUnknown) {
		st.warn("mergeability UNKNOWN (host still computing?) — conflict treated as absent, re-run ready if this persists")
	}
}

const probeStagePerm = 0o600

func writeErrFile(st *state, path, stderr string) {
	if err := atomic.WriteFileMode(path, []byte(stderr), probeStagePerm); err != nil {
		st.diag(core.Msgf("ready: could not stage probe stderr in %s: %s", path, err.Error()))
	}
}

func firstLine(s string) string {
	if len(s) > errHeadBytes {
		s = s[:errHeadBytes]
	}
	return strings.ReplaceAll(s, newline, " ")
}

const errHeadBytes = 200

func liveString(live map[string]any, key string) string {
	v, ok := live[key]
	if !ok || v == nil {
		return ""
	}
	return jq.R(v)
}

func liveOr(live map[string]any, key, dflt string) string {
	v, ok := live[key]
	if !ok || v == nil {
		return dflt
	}
	return jq.R(v)
}

func liveBody(live map[string]any) string {
	v, ok := live[keyBody]
	if !ok || v == nil {
		return ""
	}
	return jq.R(v)
}

func bodyLength(body string) int {
	var out strings.Builder
	inComment := false
	for line := range strings.SplitSeq(body, newline) {
		out.WriteString(stripComments(line, &inComment))
		out.WriteByte('\n')
	}
	return len(squeezeSpace(out.String()))
}

func stripComments(line string, inComment *bool) string {
	var kept strings.Builder
	rest := line
	for len(rest) > 0 {
		if *inComment {
			rest = skipCommentRest(rest, inComment)
			continue
		}
		rest = takePlainSegment(rest, inComment, &kept)
	}
	return kept.String()
}

func skipCommentRest(rest string, inComment *bool) string {
	if _, after, ok := strings.Cut(rest, commentClose); ok {
		*inComment = false
		return after
	}
	return ""
}

func takePlainSegment(rest string, inComment *bool, kept *strings.Builder) string {
	if before, after, ok := strings.Cut(rest, commentOpen); ok {
		kept.WriteString(before)
		*inComment = true
		return after
	}
	kept.WriteString(rest)
	return ""
}

func squeezeSpace(s string) string {
	var out strings.Builder
	out.Grow(len(s))
	inRun := false
	for i := range len(s) {
		if isSpaceByte(s[i]) {
			if !inRun {
				out.WriteByte(' ')
				inRun = true
			}
			continue
		}
		out.WriteByte(s[i])
		inRun = false
	}
	return out.String()
}

func isSpaceByte(c byte) bool {
	switch c {
	case ' ', '\t', '\n', '\v', '\f', '\r':
		return true
	default:
		return false
	}
}

// githubChecks tallies the head's checks. A read that did not answer is an
// error: it must never count as a head with no checks.
func githubChecks(ctx context.Context, st *state) error {
	stdout, stderr, ok := coreexec.Gh(ctx, st.commander(), "pr", "checks", st.pr, "--repo", st.repo,
		"--json", "bucket,name,state")
	if !ok && githubNoChecks(stderr) {
		return nil
	}
	list, read := checkRows(stdout)
	// gh exits non-zero over a failing or pending check, with the list written.
	if !read || !ok && len(list) == 0 {
		return unreadChecks(stderr)
	}
	failNames := []string{}
	for _, m := range list {
		failNames = countFailBucket(st, m, failNames)
	}
	st.ciTotal = len(list)
	appendCIFailing(st, failNames)
	return nil
}

// githubNoChecks is how gh says a head has no check at all, which it exits
// non-zero for.
func githubNoChecks(stderr string) bool {
	return strings.Contains(stderr, "no checks reported") || strings.Contains(stderr, "no required checks reported")
}

// ciReadError is a CI read the advisory cannot trust.
type ciReadError string

func (e ciReadError) Error() string { return string(e) }

func unreadChecks(stderr string) error {
	return ciReadError(cmp.Or(firstLine(stderr), "the host's answer is unreadable"))
}

func unknownChecksBlocker(err error) Blocker {
	return Blocker{
		Kind:   kindSignalUnknown,
		Detail: "could not read CI checks: " + err.Error(),
		Action: "restore the CI read (sign-in, permissions, rate limit), then re-run ready",
	}
}

// appendCIFailing records the failing-check blocker once the tally is
// final. Both hosts render the same kind, detail shape, and action.
func appendCIFailing(st *state, failNames []string) {
	if st.ciFail > 0 {
		st.blockers = append(st.blockers, Blocker{
			Kind:   "ci-failing",
			Detail: strconv.Itoa(st.ciFail) + " failing check(s): " + strings.Join(failNames, ", "),
			Action: "fix CI, then re-run ready",
		})
	}
}

func countFailBucket(st *state, m map[string]any, failNames []string) []string {
	bucket, ok := m["bucket"].(string)
	if !ok || bucket != "fail" {
		return failNames
	}
	st.ciFail++
	return append(failNames, checkName(m))
}

// checkRows reads one or more pages of check objects. Anything else is not a
// short list, it is no answer.
func checkRows(raw string) ([]map[string]any, bool) {
	docs, err := jq.DecodeSlurp(strings.NewReader(raw))
	if err != nil || len(docs) == 0 {
		return nil, false
	}
	var rows []map[string]any
	for _, doc := range docs {
		var ok bool
		if rows, ok = appendCheckPage(rows, doc); !ok {
			return nil, false
		}
	}
	return rows, true
}

func appendCheckPage(rows []map[string]any, doc any) ([]map[string]any, bool) {
	page, ok := doc.([]any)
	if !ok {
		return nil, false
	}
	for _, e := range page {
		m, ok := e.(map[string]any)
		if !ok {
			return nil, false
		}
		rows = append(rows, m)
	}
	return rows, true
}

func checkName(m map[string]any) string {
	v, ok := m["name"]
	if !ok || v == nil {
		return "null"
	}
	return jq.R(v)
}

// liveThreads counts the review threads through the read and the rule every
// gate shares.
func liveThreads(ctx context.Context, st *state) *core.RefusalError {
	threads, _, err := postcore.HostThreads(ctx, st.commander(), st.env(), st.provider, st.repo, st.pr)
	if err != nil {
		return st.withWarnings(&core.RefusalError{
			Code:    codeThreadsFailed,
			Message: core.Msgf("could not read live review threads for %s"+hashSep+"%s", st.repo, st.pr),
		})
	}
	open, unreadable := threadscore.OpenCount(threads)
	applyThreadCounts(st, open, unreadable)
	return nil
}

// applyThreadCounts folds an open/malformed thread tally into the
// advisory: the fail-closed warning and the open-threads blocker. Both
// hosts count first, so this tail runs once for either provider.
func applyThreadCounts(st *state, open, malformed int) {
	if malformed > 0 {
		st.warn(strconv.Itoa(malformed) + " live thread node(s) carry no readable resolution state " +
			"— counted as unresolved (fail-closed)")
	}
	st.threadsOpen = open
	if st.threadsOpen > 0 {
		st.blockers = append(st.blockers, Blocker{
			Kind:   "threads-open",
			Detail: strconv.Itoa(st.threadsOpen) + " unresolved thread(s)",
			Action: "address or resolve open threads, then re-run ready",
		})
	}
}

// loadPolicyCompliance evaluates captured requirements for the saved head:
// blockers fail readiness, pending or unverified work stays unknown, and an
// absent typed policy invents no blocker for legacy reads. It never appends
// an outcome or executes a command.
func loadPolicyCompliance(st *state, dir string) {
	execution := panelcore.CheckExecution(dir, nil)
	defer st.retainExecutionGap(execution)
	rs, ref := config.VerifyRunState(dir)
	if ref != nil {
		st.policy = &config.ReadCompliance{HasPolicy: true, Unverified: true}
		st.warn("compliance unknown: " + ref.Message)
		return
	}
	if rs == nil || rs.Resolved == nil {
		return
	}
	entries, err := readcommon.LoadFindings(dir)
	if problem := unreadableStore(err); problem != "" {
		st.policy = &config.ReadCompliance{HasPolicy: true, Unverified: true}
		st.storeProblem = problem
		st.warn("compliance unknown: " + problem)
		return
	}
	execution.Stamp(entries)
	st.retainCrossClause(execution, rs, dir, entries)
	comp := config.EvaluateReadCompliance(rs, readcommon.PrField(dir, readyHeadSHA), policyFindings(entries))
	if comp.HasPolicy {
		st.policy = &comp
		st.requiredGaps = requiredProfileGaps(st, dir)
	}
}

// unreadableStore says why a findings store could not be read. No store yet is
// no problem: nothing has been recorded, which is no findings, not unknown
// ones.
func unreadableStore(err error) string {
	if err == nil {
		return ""
	}
	ref, ok := errors.AsType[*core.RefusalError](err)
	switch {
	case !ok:
		return err.Error()
	case ref.Code == readcommon.CodeMissingFindings:
		return ""
	}
	return ref.Message
}

func (st *state) retainExecutionGap(execution *panelcore.Execution) {
	if gap := execution.Problem(); gap != "" {
		st.blockers = append(st.blockers, Blocker{
			Kind: kindReviewInsufficient, Detail: gap,
			Action: "complete the expected execution and cross checks",
		})
	}
}

const readyHeadSHA = "head_sha"

func (st *state) retainCrossClause(execution *panelcore.Execution, rs *config.RunState, dir string, entries []any) {
	rawCompliance := config.EvaluateReadCompliance(rs, readcommon.PrField(dir, readyHeadSHA), approval.Views(entries))
	if execution.Active && approval.UnbackedClauses(&rawCompliance, entries) {
		st.blockers = append(st.blockers, Blocker{
			Kind: kindReviewInsufficient, Detail: "block clause names an unresolved cross check",
			Action: "complete the assigned cross checks",
		})
	}
}

// requiredProfileGaps reads captured profile work readiness must reflect: a
// deep group without a current validation receipt, and a capped group without
// usable lens attestation. Reads never execute and never append outcomes.
func requiredProfileGaps(st *state, dir string) []string {
	if st.policy == nil || !st.policy.HasPolicy {
		return nil
	}
	rs, ref := config.VerifyRunState(dir)
	if ref != nil || rs == nil || rs.Resolved == nil {
		return nil
	}
	head := readcommon.PrField(dir, readyHeadSHA)
	var gaps []string
	for _, gap := range verifycore.DeepGaps(rs, dir, head, st.req.RepoRootPath()) {
		gaps = append(gaps, "required work: "+gap)
	}
	usage := config.ReadLensUsage(rs, dir)
	for _, violation := range usage.Violations() {
		gaps = append(gaps, "required lens evidence: "+violation.Detail)
	}
	return gaps
}

// policyFindings adapts stored entries to the compliance view.
// policyFindings adapts the stored findings to the compliance view, skipping
// entries whose quote standing is not verified: an unverified finding never
// blocks readiness, the same way it never blocks a post.
func policyFindings(entries []any) []config.FindingView {
	out := make([]config.FindingView, 0, len(entries))
	for _, entry := range entries {
		if !approval.Verified(entry) {
			continue
		}
		out = append(out, config.FindingView{
			Path:     jq.StrOf(readcommon.FieldOf(entry, "path")),
			Category: jq.StrOf(readcommon.FieldOf(entry, "category")),
			Severity: jq.StrOf(readcommon.FieldOf(entry, "severity")),
			Status:   jq.StrOf(readcommon.FieldOf(entry, "status")),
		})
	}
	return out
}

// unknownComplianceBlocker names what could not be read. A refused findings
// store carries its own refusal under its own kind, because neither re-fetching
// nor reviewing rebuilds it; a capture that does not verify is the fetch's to
// redo.
func unknownComplianceBlocker(storeProblem string) Blocker {
	if storeProblem != "" {
		return Blocker{
			Kind:   kindStoreUnreadable,
			Detail: storeProblem,
			Action: "restore or rebuild the findings store, then re-run ready",
		}
	}
	return Blocker{
		Kind:   kindComplianceUnknown,
		Detail: "captured provenance unavailable",
		Action: "re-fetch the bundle so captured requirements verify",
	}
}

func computeReadiness(st *state) {
	appendComplianceBlocker(st)
	appendDraftBlocker(st)
	appendConflictBlocker(st)
	appendDescriptionBlocker(st)
	st.ready = true
	st.rec = recReview
	if st.prState != stateOpen {
		st.ready = false
		st.rec = recWait
		return
	}
	if len(st.blockers) > 0 {
		st.ready = false
		switch {
		case st.draft:
			st.rec = recWait
		case authorOwned(st.blockers):
			st.rec = "nudge-author"
		case slices.ContainsFunc(st.blockers, nobodyOwned):
			st.rec = recWait
		}
	}
}

// reviewerKinds are the blockers only the review side can clear: owed review
// work, a capture to re-fetch, an exclusion to settle. Nudging the author over
// them points at the wrong person.
var reviewerKinds = []string{
	kindProfileWork, kindCompliancePending, kindReviewInsufficient, kindComplianceUnknown, kindComplianceConflict,
}

// nobodyKinds are the blockers neither the author nor the review can clear: a
// signal nobody could read, a findings store record and post refuse. The
// advice is to wait, so the --check gate fails before the review is spent.
var nobodyKinds = []string{kindSignalUnknown, kindStoreUnreadable}

// authorOwned reports whether any blocker is the author's to clear.
func authorOwned(blockers []Blocker) bool {
	return slices.ContainsFunc(blockers, func(b Blocker) bool {
		return !nobodyOwned(b) && !slices.Contains(reviewerKinds, b.Kind)
	})
}

func nobodyOwned(b Blocker) bool { return slices.Contains(nobodyKinds, b.Kind) }

func signalUnknown(b Blocker) bool { return b.Kind == kindSignalUnknown }

// appendComplianceBlocker makes the captured policy part of readiness: a
// blocking finding, pending required check, unverified capture, or unreadable
// store is a blocker, never a pass.
func appendComplianceBlocker(st *state) {
	comp := st.policy
	if comp == nil || !comp.HasPolicy {
		return
	}
	switch {
	case len(comp.Blockers) > 0:
		first := comp.Blockers[0]
		st.blockers = append(st.blockers, Blocker{
			Kind:   "compliance",
			Detail: strconv.Itoa(len(comp.Blockers)) + " blocking finding(s), first clause " + first.Clause,
			Action: "address or triage the blocking findings, then re-run ready",
		})
	case len(comp.Conflicts) > 0:
		first := comp.Conflicts[0]
		st.blockers = append(st.blockers, Blocker{
			Kind:   kindComplianceConflict,
			Detail: "required review withholds " + first.Path + " (rule " + first.Rule + ")",
			Action: "narrow or endorse the exclusion explicitly, or review the material without disclosure",
		})
	case comp.Unverified:
		st.blockers = append(st.blockers, unknownComplianceBlocker(st.storeProblem))
	case len(st.requiredGaps) > 0:
		st.blockers = append(st.blockers, Blocker{
			Kind:   kindProfileWork,
			Detail: st.requiredGaps[0],
			Action: "complete the required profile work for this capture, then re-run ready",
		})
	case len(comp.Pending) > 0:
		first := comp.Pending[0]
		st.blockers = append(st.blockers, Blocker{
			Kind:   kindCompliancePending,
			Detail: strconv.Itoa(len(comp.Pending)) + " required check(s) pending (first: " + first.Check + ")",
			Action: "complete the required checks for the saved head, then re-run ready",
		})
	}
}

func appendDraftBlocker(st *state) {
	if st.draft {
		st.blockers = append(st.blockers, Blocker{
			Kind:   "draft",
			Detail: "PR is still a draft",
			Action: "mark ready for review when done, then re-run ready",
		})
	}
}

func appendConflictBlocker(st *state) {
	if st.mergeable == mergeConflicting || st.mergeState == "DIRTY" {
		st.blockers = append(st.blockers, Blocker{
			Kind:   "conflict",
			Detail: "mergeable=" + st.mergeable + " mergeStateStatus=" + st.mergeState,
			Action: "rebase onto base and resolve conflicts, then re-run ready",
		})
	}
}

func appendDescriptionBlocker(st *state) {
	if st.bodyLen < descriptionThin {
		st.blockers = append(st.blockers, Blocker{
			Kind:   "description-thin",
			Detail: "description ~" + strconv.Itoa(st.bodyLen) + " chars (<50)",
			Action: "expand the description (what/why/testing), then re-run ready",
		})
	}
}

const descriptionThin = 50

const msgRecommendReview = "recommendation: review — fetch + review"

func (st *state) emitHuman() {
	if st.ready {
		st.human(core.Msgf("ready: yes — %s"+hashSep+"%s looks reviewable "+
			"(CI %d checks, 0 failing; %d open threads; mergeable %s; body %d chars)",
			st.repo, st.pr, st.ciTotal, st.threadsOpen, st.mergeable, st.bodyLen))
		st.human(msgRecommendReview)
		return
	}
	if st.prState != stateOpen {
		st.human(core.Msgf("ready: no — %s"+hashSep+"%s is %s, nothing to review", st.repo, st.pr, st.prState))
	} else {
		st.human(core.Msgf("ready: no — %s"+hashSep+"%s has "+
			"%s blocker(s):", st.repo, st.pr, strconv.Itoa(len(st.blockers))))
		for _, b := range st.blockers {
			st.human(core.Msgf("  - [%s] %s — action: %s", b.Kind, b.Detail, b.Action))
		}
	}
	switch st.rec {
	case recWait:
		st.human("recommendation: wait — hold the review, re-run ready later")
	case recReview:
		st.human(msgRecommendReview)
	default:
		st.human("recommendation: nudge-author — nudge the author instead of reviewing")
	}
}
