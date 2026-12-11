package verifycore

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/contenttree"
	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
)

const (
	codeBadGroupValidation = "bad-group-validation"
	codeNoRunBundle        = "no-run-bundle"
	codeUnknownGroup       = "unknown-group"
	codeHeadMismatch       = "head-mismatch"
	validationSchema       = "2"
)

const (
	receiptNamePrefix = "validation-"
	receiptSuffix     = ".json"
	receiptCap        = 64 << 10
	maxGroupIDLen     = 64
)

// RunGroup performs deep group-validation mode and records a receipt bound
// to the run, the group, and both heads.
func RunGroup(ctx context.Context, req *Request, dir, now string) (resp *Response, ref *core.RefusalError) {
	st := &state{req: req, warnings: append([]string{}, req.Warnings...)}
	if ref := sandboxFlagsRefusal(req); ref != nil {
		return nil, st.withWarnings(ref)
	}
	run, ref := st.prepareValidation(ctx, dir, req)
	if ref != nil {
		return nil, st.withWarnings(ref)
	}
	if ref := st.prepareEnv(dir, run.rs.BaseSHA); ref != nil {
		return nil, st.withWarnings(ref)
	}
	snap, ref := st.takeSnapshot(ctx, run.commander, run.root, run.timeout)
	if ref != nil {
		return nil, st.withWarnings(ref)
	}
	run.snap = snap
	defer func() { st.finishSnapshot(ctx, run.snap, ref) }()
	if resp, ref, done := st.replayStale(ctx, run.commander, dir, now, snap.content.Tree); done {
		return resp, ref
	}
	if snap.content.Tree != run.tree {
		return nil, st.withWarnings(otherContent(run, snap.content.Filtered))
	}
	run.workDir = snap.dir
	if ref := st.bindSandbox(ctx, run); ref != nil {
		return nil, st.withWarnings(ref)
	}
	return st.executeValidation(ctx, dir, now, req, run)
}

func (st *state) bindSandbox(ctx context.Context, run *validationRun) *core.RefusalError {
	sb, ref := st.sandboxed(ctx, run.commander, run.workDir, run.workDir)
	if ref != nil {
		return ref
	}
	run.sandbox = sb
	return nil
}

type validationRun struct {
	commander    core.Commander
	sandbox      *sandbox
	snap         *snapshot
	rs           *config.RunState
	group        config.PlanGroup
	receiptPath  string
	root         string
	reviewedHead string
	tree         string
	workDir      string
	git          contenttree.Git
	timeout      int
}

func (st *state) prepareValidation(ctx context.Context, dir string, req *Request) (*validationRun, *core.RefusalError) {
	run, ref := st.validationInputs(dir, req)
	if ref != nil {
		return nil, ref
	}
	run.git = contenttree.Git{Cmdr: run.commander, Root: run.root, Env: req.Environ}
	if ref := bindReviewedHead(ctx, run, dir); ref != nil {
		return nil, ref
	}
	return run, nil
}

func (st *state) validationInputs(dir string, req *Request) (*validationRun, *core.RefusalError) {
	if req.Group == "" || req.Command == "" {
		return nil, &core.RefusalError{Code: codeBadGroupValidation, Message: core.Msgf(
			"group validation needs both --group and --command (got group=%q command=%s); "+
				"neither keeps the patch verify path", req.Group, present(req.Command))}
	}
	run, ref := st.pinnedRun(dir, req)
	if ref != nil {
		return nil, ref
	}
	timeout, ref := validationTimeout(req.TimeoutRaw)
	if ref != nil {
		return nil, ref
	}
	if ref := Check(req.Command); ref != nil {
		return nil, ref
	}
	run.commander = st.commander()
	if run.commander == nil {
		return nil, failed(errors.New("no commander in runtime"))
	}
	run.timeout = timeout
	return run, nil
}

func (st *state) pinnedRun(dir string, req *Request) (*validationRun, *core.RefusalError) {
	root, ref := canonicalRoot(req.RepoRootPath())
	if ref != nil {
		return nil, ref
	}
	group, receiptPath, rs, ref := st.pinGroup(dir, req.Group)
	if ref != nil {
		return nil, ref
	}
	return &validationRun{group: group, receiptPath: receiptPath, rs: rs, root: root}, nil
}

func validationTimeout(raw string) (int, *core.RefusalError) {
	timeout, ok := parseTimeout(raw)
	if !ok {
		return 0, &core.RefusalError{Code: codeBadTimeout, Message: core.Msgf(
			"timeout must be a positive number of seconds, got '%s'", raw)}
	}
	return timeout, nil
}

func bindReviewedHead(ctx context.Context, run *validationRun, dir string) *core.RefusalError {
	reviewedHead := readcommon.OpenBundle(dir).Head()
	if reviewedHead == "" {
		return &core.RefusalError{Code: codeHeadMismatch, Message: core.Msgf(
			"bundle %s carries no reviewed head to bind validation to (re-fetch it)", dir)}
	}
	want, err := run.git.Commit(ctx, reviewedHead)
	if errors.Is(err, contenttree.ErrUnresolved) {
		return &core.RefusalError{Code: codeHeadMismatch, Message: core.Msgf(
			"the reviewed head %s is not in the local repository — fetch it, then validate",
			readcommon.ShortSHA(reviewedHead))}
	}
	if err != nil {
		return failed(err)
	}
	run.tree = want
	run.reviewedHead = reviewedHead
	return nil
}

func otherContent(run *validationRun, filtered []contenttree.Filtered) *core.RefusalError {
	if len(filtered) > 0 {
		return &core.RefusalError{Code: codeHeadMismatch, Message: core.Msgf(
			"the content at %s is not the reviewed commit %s's: %s — validation certifies the reviewed "+
				"content only", run.root, readcommon.ShortSHA(run.reviewedHead), filteredNote(filtered[0]))}
	}
	return &core.RefusalError{Code: codeHeadMismatch, Message: core.Msgf(
		"the content at %s is not the reviewed commit %s's — check out the reviewed head with no "+
			"other changes; validation certifies the reviewed content only", run.root, readcommon.ShortSHA(run.reviewedHead))}
}

func (st *state) executeValidation(ctx context.Context, dir, now string, req *Request,
	run *validationRun,
) (*Response, *core.RefusalError) {
	receipt := core.ValidationReceipt{
		SchemaVersion: validationSchema, Run: run.rs.Name, InputsSHA256: run.rs.InputsSHA256,
		Group: run.group.ID, ReviewedHead: run.reviewedHead, Tree: run.tree,
		RepoRoot: run.root, Command: req.Command, At: now, Sandboxed: run.sandbox.full(),
		SandboxMechanism: run.sandbox.name(), Shared: sharedRels(st.shared), EnvAllowlist: st.allowed,
	}
	st.notePosture(run.sandbox)
	bundle, ref := openBundle(dir)
	if ref != nil {
		st.releaseSandbox(run.sandbox)
		return nil, st.withWarnings(ref)
	}
	defer bundle.close()
	if ref := bundle.readyGroup(filepath.Base(run.receiptPath)); ref != nil {
		st.releaseSandbox(run.sandbox)
		return nil, st.withWarnings(ref)
	}
	st.human(core.Msgf("» group validation %s: %s in %s (timeout %ss)",
		run.group.ID, req.Command, run.root, req.TimeoutRaw))
	res, runRef := runCommand(ctx, run.commander, req.Command, run.timeout, commandDir(run.workDir, run.sandbox),
		st.childEnv(), run.sandbox)
	st.reportShares(run.sandbox)
	st.releaseSandbox(run.sandbox)
	st.removeSnapshot(ctx, run.snap)
	run.snap = nil
	if ref := bundle.unchanged(); ref != nil {
		return nil, st.withWarnings(ref)
	}
	st.applyExecution(ctx, req, &receipt, res, runRef)
	st.applyPostChecks(dir, run, &receipt)
	if ref := st.appendHistory(ctx, bundle, &core.VerifyRun{
		At: now, Group: receipt.Group, Command: receipt.Command, Tree: receipt.Tree,
		Status: runStatus(receipt.Passed), Rerun: req.replay != nil, Exit: new(receipt.Exit), TimedOut: receipt.TimedOut,
		Sandboxed: receipt.Sandboxed, SandboxMechanism: receipt.SandboxMechanism,
		SandboxUnixSockets: run.sandbox.unixSockets(), EnvAllowlist: receipt.EnvAllowlist, Shared: receipt.Shared,
	}); ref != nil {
		return nil, st.withWarnings(ref)
	}
	if ref := bundle.writeValidationReceipt(filepath.Base(run.receiptPath), &receipt); ref != nil {
		return nil, st.withWarnings(ref)
	}
	st.human(core.Msgf("» exit=%d timed_out=%t status=%s recorded into %s",
		receipt.Exit, receipt.TimedOut, receipt.Status, run.receiptPath))
	st.warnOutcomes(&receipt, runRef)
	return st.groupResponse(dir, run.receiptPath, &receipt), nil
}

func (st *state) warnOutcomes(receipt *core.ValidationReceipt, outcomes ...*core.RefusalError) {
	for _, outcome := range outcomes {
		if outcome != nil {
			st.warn(outcome.Message)
		}
	}
	if receipt.Status != statusPassed && receipt.Failure != "" {
		st.warn("group validation " + receipt.Status + ": " + receipt.Failure)
	}
}

func (st *state) applyExecution(ctx context.Context, req *Request,
	receipt *core.ValidationReceipt, res core.Result, runRef *core.RefusalError,
) {
	receipt.OutputTail = coreexec.TrimTail(lastBytes(sanitizeTail(res.Stdout+res.Stderr, req.Environ), tailCap))
	receipt.Exit = res.ExitCode
	receipt.TimedOut = res.TimedOut
	switch {
	case ctx.Err() != nil || (runRef != nil && res.TimedOut):
		receipt.Status = statusTimeout
		receipt.Failure = "the run was canceled or timed out before the outcome could be certified"
	case runRef != nil:
		receipt.Status = statusUnavailable
		receipt.Failure = runRef.Message
	}
}

func (st *state) applyPostChecks(dir string, run *validationRun, receipt *core.ValidationReceipt) {
	if ref := st.recheckCapture(dir, run.rs); ref != nil {
		receipt.Status = statusUnavailable
		receipt.Failure = ref.Message
	}
	classifyReceipt(receipt)
}

func classifyReceipt(receipt *core.ValidationReceipt) {
	if receipt.Status == "" {
		receipt.Status = statusFailed
		if receipt.Exit == 0 && !receipt.TimedOut {
			receipt.Status = statusPassed
		}
	}
	if receipt.Status == statusFailed && receipt.Failure == "" {
		receipt.Failure = fmt.Sprintf("the validation command exited %d", receipt.Exit)
	}
	receipt.Passed = receipt.Status == statusPassed
}

const (
	statusPassed      = "passed"
	statusFailed      = "failed"
	statusTimeout     = "timeout"
	statusUnavailable = "unavailable"
	statusStaleHead   = "stale-head"
)

func present(command string) string {
	if command == "" {
		return "missing"
	}
	return "set"
}

// CanonicalRoot is the shared physical-root resolution the deep gate uses.
func CanonicalRoot(root string) (string, *core.RefusalError) { return canonicalRoot(root) }

func canonicalRoot(root string) (string, *core.RefusalError) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", failed(err)
	}
	physical, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", &core.RefusalError{Code: codeVerifyFailed, Message: core.Msgf(
			"could not canonicalize reviewed root %s: %v (no unverified-root fallback)", root, err)}
	}
	return physical, nil
}

func (st *state) recheckCapture(dir string, pinned *config.RunState) *core.RefusalError {
	after, ref := config.VerifyRunState(dir)
	if ref != nil {
		return ref
	}
	if after == nil || after.Name != pinned.Name || after.InputsSHA256 != pinned.InputsSHA256 {
		return &core.RefusalError{Code: codeVerifyFailed, Message: core.Msgf(
			"the run capture changed while the command ran (run %q inputs %s → %s) — command is not evidence for it",
			pinned.Name, readcommon.ShortSHA(pinned.InputsSHA256), readcommon.ShortSHA(afterInputs(after)))}
	}
	return nil
}

func afterInputs(rs *config.RunState) string {
	if rs == nil {
		return ""
	}
	return rs.InputsSHA256
}

func (st *state) pinGroup(dir, groupID string) (config.PlanGroup, string, *config.RunState, *core.RefusalError) {
	rs, ref := config.VerifyRunState(dir)
	if ref != nil {
		return config.PlanGroup{}, "", nil, ref
	}
	if ref := verifiedRun(rs, dir); ref != nil {
		return config.PlanGroup{}, "", nil, ref
	}
	group, path, ref := findPinnedGroup(rs, dir, groupID)
	if ref != nil {
		return config.PlanGroup{}, "", nil, ref
	}
	return group, path, rs, nil
}

func verifiedRun(rs *config.RunState, dir string) *core.RefusalError {
	if rs == nil || rs.Resolved == nil {
		return &core.RefusalError{Code: codeNoRunBundle, Message: core.Msgf(
			"bundle %s has no verified run.json (re-fetch it before deep validation)", dir)}
	}
	return nil
}

func findPinnedGroup(rs *config.RunState, dir, groupID string) (config.PlanGroup, string, *core.RefusalError) {
	groups := rs.Resolved.Plan.Groups
	for i := range groups {
		if groups[i].ID != groupID {
			continue
		}
		path, ok := receiptPath(dir, groupID)
		if !ok {
			return config.PlanGroup{}, "", &core.RefusalError{Code: codeBadGroupValidation, Message: core.Msgf(
				"group id %q cannot name a confined receipt file", groupID)}
		}
		return groups[i], path, nil
	}
	ids := make([]string, 0, len(groups))
	for i := range groups {
		ids = append(ids, groups[i].ID)
	}
	slices.Sort(ids)
	return config.PlanGroup{}, "", &core.RefusalError{Code: codeUnknownGroup, Message: core.Msgf(
		"run %s has no plan group %q (groups: %v)", rs.Name, groupID, ids)}
}

func receiptPath(dir, groupID string) (string, bool) {
	if groupID == "" || len(groupID) > maxGroupIDLen {
		return "", false
	}
	for _, r := range groupID {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-':
		default:
			return "", false
		}
	}
	return filepath.Join(dir, receiptNamePrefix+groupID+receiptSuffix), true
}

func (b *bundleHandle) writeValidationReceipt(name string, receipt *core.ValidationReceipt) *core.RefusalError {
	if ref := b.unchanged(); ref != nil {
		return ref
	}
	raw, err := jq.MarshalIndent(receipt, "", "  ")
	if err != nil {
		return failed(err)
	}
	if err := atomic.WriteFileIn(b.root, name, append(raw, '\n')); err != nil {
		return &core.RefusalError{Code: codeVerifyFailed, Message: core.Msgf("could not write %s/%s: %v", b.dir, name, err)}
	}
	return nil
}

// ReadValidationReceipt loads one group receipt with strict capped parsing;
// an absent file reports found false.
func ReadValidationReceipt(dir, groupID string) (core.ValidationReceipt, bool, *core.RefusalError) {
	path, ok := receiptPath(dir, groupID)
	if !ok {
		return core.ValidationReceipt{}, false, &core.RefusalError{
			Code:    codeBadGroupValidation,
			Message: core.Msgf("group id %q cannot name a confined receipt file", groupID),
		}
	}
	if _, statErr := os.Stat(path); statErr != nil {
		if os.IsNotExist(statErr) {
			return core.ValidationReceipt{}, false, nil
		}
		return core.ValidationReceipt{}, false, failed(statErr)
	}
	raw, err := jq.CappedFile(path, receiptCap)
	if err != nil {
		return core.ValidationReceipt{}, false, failed(err)
	}
	var receipt core.ValidationReceipt
	if problem := decodeStrict(raw, &receipt); problem != "" {
		return core.ValidationReceipt{}, false, &core.RefusalError{
			Code:    codeVerifyFailed,
			Message: core.Msgf("validation receipt %s is unreadable (%s); re-run the group validation", path, problem),
		}
	}
	if receipt.SchemaVersion != validationSchema {
		return core.ValidationReceipt{}, false, &core.RefusalError{
			Code:    codeVerifyFailed,
			Message: core.Msgf("validation receipt %s has schema_version %q, want %s", path, receipt.SchemaVersion, validationSchema),
		}
	}
	return receipt, true, nil
}

// ReceiptCurrent reports whether the receipt certifies this exact run,
// group, and head.
func ReceiptCurrent(r *core.ValidationReceipt, run, inputsSHA, group, head string) bool {
	return r.Passed && r.Status == statusPassed && r.Exit == 0 && !r.TimedOut &&
		r.ReviewedHead != "" && r.Tree != "" &&
		r.Run == run && r.InputsSHA256 == inputsSHA &&
		r.Group == group && r.ReviewedHead == head
}

func (st *state) groupResponse(dir, receiptPath string, receipt *core.ValidationReceipt) *Response {
	next := "validation failed or unavailable — fix it, or report the failure; do not claim a pass"
	if receipt.Passed {
		next = "validation holds for this group and head — the receipt is recorded"
	}
	return &Response{
		Repo: st.req.Repo,
		Pr:   st.req.Pr,
		At:   receipt.At,
		Data: &core.VerifyData{
			Exit: receipt.Exit, TimedOut: receipt.TimedOut, OutputTail: receipt.OutputTail,
			Group: receipt.Group, Head: receipt.ReviewedHead, Tree: receipt.Tree, Receipt: receiptPath,
			Sandboxed: receipt.Sandboxed, SandboxMechanism: receipt.SandboxMechanism, Shared: receipt.Shared,
			Status: runStatus(receipt.Passed),
		},
		Warnings: st.warnings,
		Next:     next,
		Exit:     receipt.Exit,
		TimedOut: receipt.TimedOut,
		Tail:     receipt.OutputTail,
		PatchDir: dir,
		differs:  st.differs,
	}
}

// DeepGaps describes each deep plan group's validation standing for a
// read-only surface.
func DeepGaps(rs *config.RunState, dir, head, root string) []string {
	if rs == nil || rs.Resolved == nil {
		return nil
	}
	canon, ref := canonicalRoot(root)
	if ref != nil {
		return []string{"deep validation: " + ref.Message}
	}
	gaps := make([]string, 0, len(rs.Resolved.Plan.Groups))
	for i := range rs.Resolved.Plan.Groups {
		if line, ok := deepGap(rs, dir, canon, head, &rs.Resolved.Plan.Groups[i]); ok {
			gaps = append(gaps, line)
		}
	}
	return gaps
}

func deepGap(rs *config.RunState, dir, root, head string, group *config.PlanGroup) (string, bool) {
	if group.Depth != "deep" {
		return "", false
	}
	receipt, found, ref := ReadValidationReceipt(dir, group.ID)
	state := validationState(&receipt, found, ref, rs, group.ID, head, root)
	if state == statusPassed {
		return "", false
	}
	return "deep validation " + state + " for " + groupDesc(group) + ": " +
		validationGapDetail(state, &receipt, ref, group.ID), true
}

func groupDesc(group *config.PlanGroup) string {
	if group.Label == "" {
		return group.ID
	}
	return group.Label + " (id " + group.ID + ")"
}

func validationState(r *core.ValidationReceipt, found bool, ref *core.RefusalError, rs *config.RunState, group, head, root string) string {
	switch {
	case ref != nil:
		return "unreadable"
	case !found:
		return "pending"
	case ReceiptCurrent(r, rs.Name, rs.InputsSHA256, group, head) && r.RepoRoot == root:
		return statusPassed
	case r.ReviewedHead != head:
		return "stale"
	case r.Run != rs.Name || r.InputsSHA256 != rs.InputsSHA256 || r.RepoRoot != root:
		return "stale"
	case r.Status == statusPassed:
		return "contradictory"
	}
	return r.Status
}

func validationGapDetail(state string, r *core.ValidationReceipt, ref *core.RefusalError, group string) string {
	switch state {
	case "unreadable":
		return "receipt unreadable — " + ref.Message
	case "pending":
		return "no validation receipt — run verify --group " + group + " --command <cmd> at the reviewed head"
	}
	return "receipt records " + r.Status + " for head " + readcommon.ShortSHA(r.ReviewedHead) +
		"; not current evidence — re-run verify --group " + group + " --command <cmd>"
}
