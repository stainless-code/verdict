package run

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/coverage"
	recordcore "github.com/stainless-code/verdict/internal/core/record"
	"github.com/stainless-code/verdict/internal/core/repair"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/storepath"
)

const (
	codeRepairExhausted  = "repair-exhausted"
	codeRoundsPathUnsafe = "rounds-path-unsafe"
	maxRoundReviewBytes  = 32 << 20
	quoteVerified        = "verified"
)

// MinRounds and MaxRounds bound --rounds.
const (
	MinRounds     = 1
	MaxRounds     = 5
	defaultRounds = 2
)

func (st *state) rounds() (int, *core.RefusalError) {
	raw := st.req.RoundsRaw
	if raw == "" {
		raw = strconv.Itoa(defaultRounds)
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < MinRounds || n > MaxRounds || !digits(raw) {
		return 0, st.refuse(codeBadFlags, fmt.Sprintf("run --rounds must be %d-%d, got '%s'",
			MinRounds, MaxRounds, st.req.RoundsRaw))
	}
	return n, nil
}

func (st *state) repairLoop(ctx context.Context, args *launchArgs, n int) (*core.RunResponse, *core.RefusalError) {
	bin, ref := st.resolve(&args.def)
	if ref != nil {
		return nil, ref
	}
	started := st.now()
	rec := st.launchRecord(args, bin, started)
	argv, argSecrets := st.displayArgv(args)
	rec.Argv = argv
	if ref := st.clearRoundFiles(args); ref != nil {
		return nil, ref
	}
	rep := &core.RunRepair{Rounds: n, Attempts: []core.RunAttempt{}}
	var in roundState
	var last roundOutcome
	for k := 1; k <= n; k++ {
		// The launch record's mtime is this round's freshness baseline: it
		// comes from the same filesystem clock, at the same granularity, as the
		// artifact's mtime. A process clock runs ahead of a whole-second
		// filesystem's stamps and refuses a review the agent did write.
		launched, writeRef := writeLauncher(args.dir+"/"+launcherFile, rec)
		if writeRef != nil {
			return nil, writeRef
		}
		last = st.repairRound(ctx, args, rec, rep, started, launched, in, k, n, argSecrets)
		if last.stop {
			return last.resp, last.ref
		}
		in = last.next
	}
	resp, ref := st.repairRefusal(args, rec, rep, started, &last, argSecrets)
	return resp, ref
}

type roundState struct {
	asked    map[string]bool
	prior    []byte
	unlisted repair.Unlisted
}

type roundOutcome struct {
	resp       *core.RunResponse
	ref        *core.RefusalError
	review     []byte
	spawn      spawned
	art        artifactState
	next       roundState
	check      recordcore.CheckResult
	work       recordcore.CheckResult
	noProgress bool
	stop       bool
}

func (st *state) repairRound(ctx context.Context, args *launchArgs, rec *launcher, rep *core.RunRepair,
	started, launched time.Time, in roundState, k, n int, argSecrets []string,
) roundOutcome {
	if ref := args.checkpoint(); ref != nil {
		return roundOutcome{stop: true, ref: ref}
	}
	prompt := st.roundPrompt(args, rep, in, k, n)
	st.human(core.Msgf("» round %d/%d: %s (timeout %ds)", k, n, strings.Join(rec.Argv, " "), args.timeout))
	if ref := st.admitNext(ctx, args); ref != nil {
		return roundOutcome{stop: true, ref: unrepaired(ref, args, rep)}
	}
	roundStarted := st.now()
	spawn, ref, spawnErr := st.spawnForFile(ctx, args, rec, prompt, launched)
	if ref != nil {
		return roundOutcome{stop: true, ref: ref}
	}
	roundRes := spawn.res
	wallS := st.now().Sub(roundStarted).Seconds()
	st.writeRoundOut(args, k, roundRes)
	roundArt := inspectArtifact(args.abs, launched)
	if ref := st.verdict(ctx, args, spawn, spawnErr, roundArt); ref != nil {
		st.writeCrashRoundReview(args, k)
		return st.stopped(args, rec, rep, started, spawn, roundArt, ref, argSecrets)
	}
	review, readRef := readRoundReview(args, roundRes)
	if readRef != nil {
		return st.stopped(args, rec, rep, started, spawn, roundArt, readRef, argSecrets)
	}
	check, checkRef := args.checkReview(review)
	if checkRef != nil {
		return st.stopped(args, rec, rep, started, spawn, roundArt, checkRef, argSecrets)
	}
	return st.checkedRound(args, rec, rep, started, spawn, roundArt, in, &roundBytes{
		review: review, check: check, prompt: prompt, wallS: wallS,
	}, k, argSecrets)
}

type roundBytes struct {
	prompt string
	review []byte
	check  recordcore.CheckResult
	wallS  float64
}

func (st *state) checkedRound(args *launchArgs, rec *launcher, rep *core.RunRepair,
	started time.Time, spawn spawned, art artifactState, in roundState, out *roundBytes, k int,
	argSecrets []string,
) roundOutcome {
	effective, settled := repair.Settle(out.check, in.asked)
	st.writeRoundFiles(args, k, out.review, out.check)
	rep.Attempts = append(rep.Attempts, core.RunAttempt{
		Round:        k,
		PromptSHA256: shaHex([]byte(out.prompt)),
		ReviewSHA256: shaHex(out.review),
		Evidence:     evidenceSummary(effective, settled),
		CheckOK:      publishable(effective),
		Problems:     repair.Problems(effective),
		Truncated:    repair.Omitted(effective),
		WallS:        out.wallS,
	})
	next := roundState{
		prior: out.review, asked: repair.RepairableQuotes(effective, settled), unlisted: repair.UnlistedOf(effective),
	}
	last := roundOutcome{review: out.review, spawn: spawn, art: art, next: next, check: out.check, work: effective}
	if k > 1 && bytes.Equal(out.review, in.prior) {
		last.noProgress, last.stop = true, true
		last.resp, last.ref = st.repairRefusal(args, rec, rep, started, &last, argSecrets)
		return last
	}
	if !repair.Valid(effective) {
		return last
	}
	if ref := repair.InsufficientRefusal(out.check, ""); ref != nil {
		return st.stopped(args, rec, rep, started, spawn, art, ref, argSecrets)
	}
	st.publishRound(rep, k)
	last.stop = true
	last.resp, last.ref, last.review = st.roundSucceeded(args, rec, rep, started, spawn, art, out.review, argSecrets)
	return last
}

// unrepaired adds to a refusal of the next round what that round was for.
func unrepaired(ref *core.RefusalError, args *launchArgs, rep *core.RunRepair) *core.RefusalError {
	if len(rep.Attempts) == 0 {
		return ref
	}
	problems := rep.Attempts[len(rep.Attempts)-1].Problems
	rows := errorRows(problems, rep.Attempts[len(rep.Attempts)-1].Truncated)
	if rows == "" {
		return ref
	}
	more := *ref
	more.Message = core.Msgf("%s\nstill to repair in %s: %s", core.Trusted(ref.Message), args.artifact, rows)
	return &more
}

func (st *state) publishRound(rep *core.RunRepair, k int) {
	rep.RoundsToValid = k
	rep.FinalValid = true
}

func (st *state) roundPrompt(args *launchArgs, rep *core.RunRepair, in roundState, k, n int) string {
	if k == 1 {
		return args.prompt
	}
	return repair.RoundPrompt(args.prompt, repair.Nonce(), in.prior, k, n,
		rep.Attempts[len(rep.Attempts)-1].Problems, in.unlisted, args.artifact)
}

func (st *state) stopped(args *launchArgs, rec *launcher, rep *core.RunRepair,
	started time.Time, spawn spawned, art artifactState, ref *core.RefusalError, argSecrets []string,
) roundOutcome {
	resp, ref, spawn, art := st.roundFailed(args, rec, rep, started, spawn, art, ref, argSecrets)
	return roundOutcome{resp: resp, ref: ref, spawn: spawn, art: art, stop: true}
}

func evidenceSummary(check recordcore.CheckResult, settled []string) *core.RunEvidence {
	if check.Evidence == nil {
		return nil
	}
	ev := check.Evidence.Receipt
	if ev == nil {
		return nil
	}
	return &core.RunEvidence{
		Settled:      settled,
		QuoteGaps:    unverifiedQuotes(ev.Quotes),
		ReceiptGaps:  ev.Receipts.Total - ev.Receipts.Covered,
		SpecGaps:     ev.Spec.Total - ev.Spec.Covered,
		Errors:       check.Evidence.Errors,
		Insufficient: ev.Insufficient,
	}
}

func publishable(check recordcore.CheckResult) bool {
	ev := check.Evidence
	return repair.Valid(check) && (ev == nil || ev.Receipt == nil || !ev.Receipt.Insufficient)
}

func unverifiedQuotes(quotes []core.EvidenceQuote) int {
	n := 0
	for i := range quotes {
		if quotes[i].Status != quoteVerified {
			n++
		}
	}
	return n
}

func (st *state) maybeSalvage(ctx context.Context, args *launchArgs, rec *launcher, out spawned, spawnErr error) {
	rec.Salvaged = false
	if st.drainDigest != "" || !salvageAllowed(ctx, out, spawnErr) {
		return
	}
	rec.Salvaged = st.salvageReview(args, st.agentText(out))
}

func (st *state) roundSucceeded(args *launchArgs, rec *launcher, rep *core.RunRepair,
	started time.Time, spawn spawned, art artifactState, review []byte, argSecrets []string,
) (*core.RunResponse, *core.RefusalError, []byte) {
	ended := st.now()
	if writeRef := st.recordOutcome(rec, args.dir, ended, started, spawn, art, rep, argSecrets); writeRef != nil {
		return st.refused(writeRef, spawn.res, ended), writeRef, nil
	}
	return st.response(args, rec, spawn.res, art, started, ended, rep), nil, review
}

func (st *state) roundFailed(args *launchArgs, rec *launcher, rep *core.RunRepair,
	started time.Time, spawn spawned, art artifactState, ref *core.RefusalError, argSecrets []string,
) (*core.RunResponse, *core.RefusalError, spawned, artifactState) {
	ended := st.now()
	if writeRef := st.recordOutcome(rec, args.dir, ended, started, spawn, art, rep, argSecrets); writeRef != nil {
		st.warn(writeRef.Message)
	}
	return st.refused(ref, spawn.res, ended), ref, spawn, art
}

func (st *state) repairRefusal(args *launchArgs, rec *launcher, rep *core.RunRepair,
	started time.Time, last *roundOutcome, argSecrets []string,
) (*core.RunResponse, *core.RefusalError) {
	attempt := core.RunAttempt{}
	if len(rep.Attempts) > 0 {
		attempt = rep.Attempts[len(rep.Attempts)-1]
	}
	note := ""
	if last.noProgress {
		note = fmt.Sprintf("repair stopped after round %d/%d: review.json is byte-identical to round %d (no progress)",
			attempt.Round, rep.Rounds, attempt.Round-1)
	}
	check := withoutCoverage(last.check)
	attempt.Problems = withoutCoverageProblems(attempt.Problems)
	owed := withoutCoverage(last.work).Errors
	ref := neverValidRefusal(&attempt, last.check, check, rep.Rounds, last.noProgress, note)
	if ref != nil && args.coverageSoft && ref.Code == coverage.CodeIncomplete {
		st.handOff(args.finder, &attempt, owed, note)
		resp, okRef, _ := st.roundSucceeded(args, rec, rep, started, last.spawn, last.art, last.review, argSecrets)
		return resp, okRef
	}
	if ref != nil {
		ended := st.now()
		if writeRef := st.recordOutcome(rec, args.dir, ended, started, last.spawn, last.art, rep, argSecrets); writeRef != nil {
			st.warn(writeRef.Message)
		}
		return st.refused(ref, last.spawn.res, ended), ref
	}
	st.handOff(args.finder, &attempt, owed, note)
	resp, okRef, _ := st.roundSucceeded(args, rec, rep, started, last.spawn, last.art, last.review, argSecrets)
	return resp, okRef
}

const handOffRowCap = 3

func (st *state) handOff(finder string, attempt *core.RunAttempt, owed int, note string) {
	rows := handOffRows(attempt.Problems, owed)
	if rows == "" {
		return
	}
	lead := "the last repair round left no valid review"
	if note != "" {
		lead = note
	}
	if finder != "" {
		st.warn(core.Msgf("%s: %s; handing the review to the union: %s", finder, lead, rows))
		return
	}
	st.warn(core.Msgf("%s; handing the review off: %s — record records the review and withholds approval",
		lead, rows))
}

func handOffRows(problems []core.Problem, total int) string {
	rows := make([]string, 0, handOffRowCap)
	for i := range problems {
		if len(rows) < handOffRowCap && problems[i].Level == core.ProblemLevelError {
			rows = append(rows, problems[i].Path+": "+problems[i].Message)
		}
	}
	out := strings.Join(rows, "; ")
	if more := total - len(rows); len(rows) > 0 && more > 0 {
		out += fmt.Sprintf("; +%d more", more)
	}
	return out
}

// errorRows names the errors among problems. left is how many more the check
// did not keep. Some of those can be warnings, so they are told apart.
func errorRows(problems []core.Problem, left int) string {
	total := 0
	for i := range problems {
		if problems[i].Level == core.ProblemLevelError {
			total++
		}
	}
	rows := handOffRows(problems, total)
	if rows != "" && left > 0 {
		rows += fmt.Sprintf("; %d more problem(s) not listed", left)
	}
	return rows
}

func neverValidRefusal(attempt *core.RunAttempt, produced, check recordcore.CheckResult,
	rounds int, noProgress bool, note string,
) *core.RefusalError {
	if ref := coverageRefusal(produced, note); ref != nil {
		return ref
	}
	if ref := shapeRefusal(attempt, check, rounds, noProgress, note); ref != nil {
		return ref
	}
	if ref := repair.InsufficientRefusal(check, note); ref != nil {
		return ref
	}
	return coverageGapRefusal(produced, note)
}

func shapeRefusal(attempt *core.RunAttempt, check recordcore.CheckResult, rounds int, noProgress bool, note string) *core.RefusalError {
	errorCount := check.ShapeErrors()
	if errorCount == 0 {
		return nil
	}
	if noProgress {
		return &core.RefusalError{
			Code:              codeRepairExhausted,
			Message:           core.Msgf("%s with %d error(s) — fix every error, then re-run", note, errorCount),
			Problems:          attempt.Problems,
			ProblemsTruncated: attempt.Truncated,
		}
	}
	return &core.RefusalError{
		Code: recordcore.CodeBadReviewInput,
		Message: core.Msgf("repair exhausted after %d round(s): review.json still has %d error(s) — "+
			"fix every error, then re-run", rounds, errorCount),
		Problems:          attempt.Problems,
		ProblemsTruncated: attempt.Truncated,
	}
}

func readRoundReview(args *launchArgs, res *core.Result) ([]byte, *core.RefusalError) {
	f, err := openNoFollow(args.bundleRoot(), args.abs)
	if err != nil {
		return nil, &core.RefusalError{
			Code:    codeNoArtifact,
			Message: core.Msgf("%s is unreadable after exit %d: %v", args.artifact, res.ExitCode, err),
		}
	}
	defer func() { _ = f.Close() }()
	if fi, statErr := f.Stat(); statErr == nil && fi.Size() > maxRoundReviewBytes {
		return nil, &core.RefusalError{
			Code:    codeNoArtifact,
			Message: core.Msgf("%s exceeds the 32 MiB agent-input cap after exit %d", args.artifact, res.ExitCode),
		}
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxRoundReviewBytes+1))
	if err != nil {
		return nil, &core.RefusalError{
			Code:    codeNoArtifact,
			Message: core.Msgf("%s is unreadable after exit %d: %v", args.artifact, res.ExitCode, err),
		}
	}
	if len(raw) > maxRoundReviewBytes {
		return nil, &core.RefusalError{
			Code:    codeNoArtifact,
			Message: core.Msgf("%s exceeds the 32 MiB agent-input cap after exit %d", args.artifact, res.ExitCode),
		}
	}
	return raw, nil
}

// ReadDir, Remove, and MkdirAll all follow a symlink, so a stale-file sweep
// would delete, and the writers would write, files outside the bundle.
func (st *state) roundsPath(args *launchArgs) (string, *core.RefusalError) {
	rounded := filepath.Join(args.dir, roundsDir)
	shown := args.bundle + "/" + roundsDir
	fi, err := os.Lstat(rounded)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return rounded, nil
	case err != nil:
		return "", st.refuse(codeRoundsPathUnsafe, fmt.Sprintf(
			"cannot inspect %s: %v — fix its permissions or remove it, then re-run", shown, err))
	case !fi.IsDir():
		kind := "is not a directory"
		if fi.Mode()&os.ModeSymlink != 0 {
			kind = "is a symlink"
		}
		return "", st.refuse(codeRoundsPathUnsafe, fmt.Sprintf(
			"%s %s, so round evidence would land outside the bundle — remove it, then re-run", shown, kind))
	}
	return rounded, nil
}

func (st *state) roundTarget(args *launchArgs, k int) (string, bool) {
	rounded, ref := st.roundsPath(args)
	if ref != nil {
		st.warn(ref.Message)
		return "", false
	}
	if err := storepath.MkdirAll(rounded, roundsDirMode); err != nil {
		st.warn(fmt.Sprintf("could not keep round-%d evidence: %v", k, err))
		return "", false
	}
	return rounded, true
}

func roundEvidenceFile(name string) bool {
	num, ext, ok := strings.Cut(name, ".")
	if !ok || len(num) != 2 || !digits(num) {
		return false
	}
	return ext == "out" || ext == "review.json" || ext == "check.json" || ext == "evidence.json"
}

func (st *state) clearRoundFiles(args *launchArgs) *core.RefusalError {
	rounded, ref := st.roundsPath(args)
	if ref != nil {
		return ref
	}
	st.removeRoundEvidence(rounded)
	return nil
}

func (st *state) removeRoundEvidence(rounded string) {
	entries, err := os.ReadDir(rounded)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !roundEvidenceFile(e.Name()) {
			continue
		}
		if err := storepath.Remove(filepath.Join(rounded, e.Name())); err != nil {
			st.warn(fmt.Sprintf("could not clear stale round file %s: %v", e.Name(), err))
			return
		}
	}
}

func (st *state) writeRoundOut(args *launchArgs, k int, res *core.Result) {
	if res == nil {
		return
	}
	rounded, ok := st.roundTarget(args, k)
	if !ok {
		return
	}
	if err := atomic.WriteFileMode(filepath.Join(rounded, fmt.Sprintf("%02d.out", k)),
		[]byte(res.Stdout+res.Stderr), roundEvidenceMode); err != nil {
		st.warn(fmt.Sprintf("could not keep round-%d output: %v", k, err))
	}
}

// A regular file can become a FIFO between a stat and the open, and opening a
// FIFO blocks until a writer appears.
func crashReviewBytes(root, path string) ([]byte, bool) {
	f, err := openNoFollow(root, path)
	if err != nil {
		return nil, false
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > maxRoundReviewBytes {
		return nil, false
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxRoundReviewBytes+1))
	if err != nil || len(raw) > maxRoundReviewBytes {
		return nil, false
	}
	return raw, true
}

func openNoFollow(root, path string) (*os.File, error) {
	rel, err := filepath.Rel(root, path)
	if err != nil || !filepath.IsLocal(rel) {
		return nil, jq.NewErrf("artifact %s is not under the bundle %s", path, root)
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		return nil, jq.Sealed("open bundle", err)
	}
	defer func() { _ = dir.Close() }()
	f, err := readcommon.OpenRegularNoSymlinkIn(dir, filepath.ToSlash(rel))
	if err != nil {
		return nil, jq.Sealed("open artifact", err)
	}
	return f, nil
}

func (a *launchArgs) bundleRoot() string {
	if a.target.evidence != "" {
		return a.target.evidence
	}
	return a.dir
}

func (st *state) writeCrashRoundReview(args *launchArgs, k int) {
	raw, ok := crashReviewBytes(args.bundleRoot(), args.abs)
	if !ok {
		return
	}
	rounded, ok := st.roundTarget(args, k)
	if !ok {
		return
	}
	if err := atomic.WriteFileMode(filepath.Join(rounded, fmt.Sprintf("%02d.review.json", k)),
		raw, roundEvidenceMode); err != nil {
		st.warn(fmt.Sprintf("could not keep round-%d review bytes: %v", k, err))
	}
}

func (st *state) writeRoundFiles(args *launchArgs, k int, review []byte, check recordcore.CheckResult) {
	rounded, ok := st.roundTarget(args, k)
	if !ok {
		return
	}
	base := filepath.Join(rounded, fmt.Sprintf("%02d", k))
	if err := atomic.WriteFileMode(base+".review.json", review, roundEvidenceMode); err != nil {
		st.warn(fmt.Sprintf("could not keep round-%d review bytes: %v", k, err))
	}
	raw, err := jq.MarshalIndent(check, "", "  ")
	if err != nil {
		st.warn(fmt.Sprintf("could not render the round-%d check: %v", k, err))
		return
	}
	if err := atomic.WriteFileMode(base+".check.json", raw, roundEvidenceMode); err != nil {
		st.warn(fmt.Sprintf("could not keep the round-%d check: %v", k, err))
	}
	st.writeRoundEvidence(base, evidenceReceiptOf(check), k)
}

func evidenceReceiptOf(check recordcore.CheckResult) *core.EvidenceReceipt {
	if check.Evidence == nil {
		return nil
	}
	return check.Evidence.Receipt
}

func (st *state) writeRoundEvidence(base string, receipt *core.EvidenceReceipt, k int) {
	if receipt == nil {
		return
	}
	raw, err := jq.MarshalIndent(receipt, "", "  ")
	if err != nil {
		st.warn(fmt.Sprintf("could not render the round-%d evidence: %v", k, err))
		return
	}
	if err := atomic.WriteFileMode(base+".evidence.json", raw, roundEvidenceMode); err != nil {
		st.warn(fmt.Sprintf("could not keep the round-%d evidence: %v", k, err))
	}
}

func shaHex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
