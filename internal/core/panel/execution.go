package panelcore

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/evidence"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/provenance"
	"github.com/stainless-code/verdict/internal/readcommon"
)

const (
	fieldChecker          = "checker"
	fieldStatus           = "status"
	executionIDKey        = "execution_id"
	executionReviewSHA    = "review_sha256"
	executionVerification = "verification"
	executionHead         = "head_sha"
	executionDiffSHA      = "diff_sha256"
	executionPlanSHA      = "plan_sha256"
	twoFinders            = 2
	recordFile            = "record.json"
	postFile              = "post.json"
	fieldFinders          = "finders"
	launcherFile          = "launcher.json"
	statusComplete        = "complete"
)

// CodeQuote locates the checker evidence independently of the finding.
type CodeQuote struct {
	Path string `json:"path"`
	Side string `enum:"LEFT|RIGHT" json:"side"`
	Text string `json:"text"`
	Line int    `json:"line"       min:"1"`
}

func parseQuote(raw any) (CodeQuote, error) {
	data, err := json.Marshal(raw)
	if err != nil {
		return CodeQuote{}, bad("invalid checker quote")
	}
	var quote CodeQuote
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&quote); err != nil {
		return CodeQuote{}, bad("invalid checker quote")
	}
	if quote.Side != "RIGHT" && quote.Side != "LEFT" {
		return CodeQuote{}, bad("checker quote side must be RIGHT or LEFT")
	}
	return quote, nil
}

// Execution keeps eligibility derived from bound files out of agent input.
type Execution struct {
	Origins     map[string][]string
	Expected    map[string][]string
	Checked     map[string][]any
	Eligible    map[string]bool
	resume      *resumeCheck
	BlockingGap string
	// SpecGap names a point a reviewer calls not met that no confirmed finding
	// backs. It withholds the review like BlockingGap does.
	SpecGap    string
	ID         string
	dir, head  string
	receiptSHA string
	reviewSHA  string
	Gap        string
	// SpecPoints are all the points that SpecGap stands for.
	SpecPoints []string
	Completed  int
	Active     bool
	// CrossRequired records that the bundle captured two-finder mode.
	CrossRequired bool
	partial       bool
	oneFinder     bool
	finders       int
}

// CheckExecution prevents captured automatic work from becoming manual.
func CheckExecution(dir string, review *jq.Obj) *Execution {
	state := executionState(dir)
	captured, _ := readObject(dir, "run.json")
	state.readTopology(captured)
	rootReview, raw := readObject(dir, "review.json")
	state.reviewSHA = digestOf(raw)
	state.readReferences(captured, rootReview, review)
	state.readReceiptReference()
	if !state.liveCapture() || state.Gap != "" {
		return state
	}
	if review == nil {
		review = rootReview
	}
	if state.nothingToCheck(captured, rootReview, review) {
		return state
	}
	if !state.referencesMatch(captured, rootReview, review) {
		state.Gap = "execution reference stripped"
		return state
	}

	if !sameAggregate(rootReview, review) {
		state.Gap = "execution review differs from frozen union"
		return state
	}
	state.seal(state.checkFiles(dir, review, raw))
	return state
}

func (s *Execution) nothingToCheck(captured, rootReview, review *jq.Obj) bool {
	switch {
	case captured != nil && rootReview == nil && s.stopped():
		s.partial, s.Gap = true, gapNoReview
	case captured == nil || rootReview == nil || review == nil:
		s.Gap = "execution review or captured run missing"
	default:
		return false
	}
	return true
}

// digestOf is the digest of a file that was read, "" for one that is not there.
func digestOf(raw []byte) string {
	if raw == nil {
		return ""
	}
	return digest(raw)
}

func executionState(dir string) *Execution {
	state := &Execution{
		dir: dir, Eligible: make(map[string]bool), Expected: make(map[string][]string),
		Checked: make(map[string][]any), Origins: make(map[string][]string),
	}
	manifest, _ := readObject(dir, launcherFile)
	if id := jq.StrOf(readcommon.FieldOf(manifest, executionIDKey)); id != "" {
		state.ID = id
		state.Active = true
		state.captureFinders(twoFinders)
	}
	return state
}

func storedTwoFinders(dir string) bool {
	reviewed := readcommon.OpenBundle(dir).Reviewed()
	if reviewed == "" {
		return false
	}
	for _, name := range []string{recordFile, postFile} {
		doc, _ := readObject(dir, name)
		if receiptIdentity(doc) != reviewed {
			continue
		}
		if readcommon.FieldOf(readcommon.FieldOf(doc, executionVerification), fieldFinders) != nil {
			return true
		}
	}
	return false
}

func receiptIdentity(doc *jq.Obj) string {
	return readcommon.ReceiptIdentity(map[string]any{
		"head": readcommon.FieldOf(doc, "head"), "diff_sha256": readcommon.FieldOf(doc, executionDiffSHA),
		"reviewed": readcommon.FieldOf(doc, "reviewed"),
	})
}

func (s *Execution) captureFinders(count int) {
	s.finders = max(s.finders, count)
	s.CrossRequired = s.finders >= twoFinders
}

func (s *Execution) liveCapture() bool {
	if s.CrossRequired && !s.Active {
		s.Gap = "captured execution artifacts missing"
		return false
	}
	return s.Active
}

func (s *Execution) readReceiptReference() {
	if s.Active || s.oneFinder {
		return
	}
	receipt, _ := readObject(s.dir, filepath.Join(executionVerification, "verdicts.json"))
	if id := jq.StrOf(readcommon.FieldOf(receipt, executionIDKey)); id != "" {
		s.ID, s.Active = id, true
		s.captureFinders(twoFinders)
	}
}

func (s *Execution) readReferences(docs ...*jq.Obj) {
	for _, doc := range docs {
		s.readReference(doc)
	}
}

func (s *Execution) readReference(doc *jq.Obj) {
	if doc == nil || s.oneFinder {
		return
	}
	value, exists := doc.Get("execution")
	if !exists {
		return
	}
	s.Active = true
	s.captureFinders(twoFinders)
	id := jq.StrOf(readcommon.FieldOf(value, "id"))
	if jq.R(readcommon.FieldOf(value, fieldFinders)) != "2" {
		s.Gap = "execution requires two finders"
	}
	if id == "" || (s.ID != "" && s.ID != id) {
		s.Gap = "execution reference missing or inconsistent"
	}
	s.ID = id
}

func (s *Execution) referencesMatch(docs ...*jq.Obj) bool {
	for _, doc := range docs {
		value, _ := doc.Get("execution")
		if jq.StrOf(readcommon.FieldOf(value, "id")) != s.ID {
			return false
		}
	}
	return true
}

func readObject(dir, name string) (*jq.Obj, []byte) {
	raw, err := readArtifact(dir, name, maxReceiptBytes)
	if err != nil {
		return nil, nil
	}
	value, err := jq.DecodeOrdered(raw)
	if err != nil {
		return nil, nil
	}
	obj, ok := value.(*jq.Obj)
	if !ok {
		return nil, nil
	}
	return obj, raw
}

func readArtifact(dir, name string, limit int64) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, bad("execution bundle unreadable")
	}
	defer func() { _ = root.Close() }()
	file, err := readcommon.OpenNoBlockIn(root, name)
	if err != nil {
		return nil, bad("execution artifact missing")
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, bad("execution artifact is not a regular file")
	}
	raw, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(raw)) > limit {
		return nil, bad("execution artifact exceeds read limit")
	}
	return raw, nil
}

func digest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (s *Execution) readBound(dir string) (manifest, plan *jq.Obj, planRaw, diff []byte, gap string) {
	manifest, _ = readObject(dir, launcherFile)
	if manifest != nil {
		s.partial = readcommon.FieldOf(manifest, fieldStatus) != statusComplete
	}
	plan, planRaw = readObject(dir, filepath.Join(executionVerification, "plan.json"))
	diff, err := readArtifact(dir, "full.diff", coreexec.FetchOutputCap)
	if manifest == nil || err != nil {
		return nil, nil, nil, nil, "execution manifest or diff missing"
	}
	return manifest, plan, planRaw, diff, ""
}

func (s *Execution) checkFiles(dir string, review *jq.Obj, raw []byte) string {
	manifest, plan, planRaw, diff, gap := s.readBound(dir)
	if gap != "" {
		return gap
	}
	head := readcommon.OpenBundle(dir).Reviewed()
	s.head = head
	bindings := map[string]string{
		executionIDKey: s.ID, executionHead: head, executionDiffSHA: digest(diff),
		executionReviewSHA: digest(raw), executionPlanSHA: digest(planRaw),
	}
	if gap := s.manifestGap(manifest, plan, bindings); gap != "" {
		return gap
	}

	s.completedFinders(manifest)
	if gap := s.planExpectations(plan, Findings(review)); gap != "" {
		return gap
	}
	file, gap := s.boundReceipt(dir, head, bindings, Findings(review))
	if gap != "" {
		return gap
	}

	if gap = s.checkResults(plan, file, evidence.IndexDiff(diff), Findings(review)); gap != "" {
		return gap
	}
	s.blockingGap(Findings(review))
	s.specGap(review)
	if readcommon.FieldOf(manifest, fieldStatus) != statusComplete {
		return gapIncomplete
	}
	return ""
}

func (s *Execution) boundReceipt(dir, head string, bindings map[string]string, findings []any) (*File, string) {
	receipt, receiptRaw := readObject(dir, filepath.Join(executionVerification, "verdicts.json"))
	if receipt == nil {
		return nil, gapReceiptMissing
	}
	if gap := bindingGap(receipt, bindings); gap != "" {
		return nil, "execution panel " + gap
	}

	file, warnings, parseErr := Parse(receiptRaw, head, findings)
	if parseErr != nil || len(warnings) > 0 {
		return nil, "execution panel receipt invalid"
	}
	s.receiptSHA = digest(receiptRaw)
	return file, ""
}

func (s *Execution) manifestGap(manifest, plan *jq.Obj, bindings map[string]string) string {
	if plan == nil {
		bindings = maps.Clone(bindings)
		delete(bindings, executionPlanSHA)
	}
	if gap := bindingGap(manifest, bindings); gap != "" {
		return "execution manifest " + gap
	}
	if plan == nil {
		return gapPlanMissing
	}
	return ""
}

func bindingGap(doc *jq.Obj, bindings map[string]string) string {
	for _, key := range []string{executionIDKey, executionHead, executionDiffSHA, executionReviewSHA, executionPlanSHA} {
		want, named := bindings[key]
		if !named {
			continue
		}
		if want == "" || readcommon.FieldOf(doc, key) != want {
			return "binding mismatch: " + key
		}
	}
	return ""
}

func (s *Execution) blockingGap(findings []any) {
	for _, finding := range findings {
		sig := readcommon.ReviewSig(finding)
		status := readcommon.StatusOf(finding)
		blockingTier := core.GateRank(readcommon.FieldOf(finding, fieldSeverity)) <= core.TierRank("important")
		if (status == "" || status == readcommon.StatusOpen) && !s.Eligible[sig] && blockingTier {
			s.BlockingGap = "blocking cross check missing, unverified or contested"
		}
	}
}

func (s *Execution) checkResults(plan *jq.Obj, file *File, idx *evidence.DiffIndex, findings []any) string {
	expected, gap := expectedChecks(plan, findings)
	if gap != "" {
		return gap
	}

	if gap := s.initializeChecks(expected, findings); gap != "" {
		return gap
	}

	for _, result := range file.Results {
		if gap := s.acceptResult(expected, idx, &result); gap != "" {
			return gap
		}
	}

	s.missingChecks(expected)
	return ""
}

func (s *Execution) missingChecks(expected map[string]map[string]bool) {
	for sig, checks := range expected {
		if len(checks) > 0 {
			s.Eligible[sig] = false
		}
	}
}

func (s *Execution) acceptResult(expected map[string]map[string]bool, idx *evidence.DiffIndex, result *Result) string {
	checks := expected[result.Sig]
	if !checks[result.Checker] {
		return "execution received an unexpected checker or duplicate"
	}
	delete(checks, result.Checker)
	valid := checkResultQuote(idx, result)
	quoteStatus := "unverified"
	if valid {
		quoteStatus = "verified"
	}
	s.Checked[result.Sig] = append(s.Checked[result.Sig], jq.NewObj(fieldChecker, result.Checker,
		fieldVerdict, result.Verdict, "quote_status", quoteStatus, "evidence", result.Evidence, "quote", crossQuoteDocument(result.Quote)))
	if !valid || result.Verdict != confirmed {
		s.Eligible[result.Sig] = false
	}
	return ""
}

func (s *Execution) initializeChecks(expected map[string]map[string]bool, findings []any) string {
	if len(findings) > maxFindings {
		return "execution exceeds 100 findings"
	}
	for _, row := range findings {
		sig := jq.StrOf(readcommon.FieldOf(row, fieldSig))
		if len(expected[sig]) == 0 {
			return "execution plan omits a finding"
		}
		s.Eligible[sig] = true
		s.Expected[sig] = nil
		s.Origins[sig] = nil
		s.assignCheckers(sig, expected[sig])
		slices.Sort(s.Expected[sig])
		slices.Sort(s.Origins[sig])
	}
	return ""
}

func expectedChecks(plan *jq.Obj, findings []any) (map[string]map[string]bool, string) {
	expected := make(map[string]map[string]bool)
	rows, _ := plan.Get("checks")
	for _, row := range jq.Elements(rows) {
		sig := jq.StrOf(readcommon.FieldOf(row, fieldSig))
		origin := jq.StrOf(readcommon.FieldOf(row, "origin"))
		checker := jq.StrOf(readcommon.FieldOf(row, fieldChecker))
		if invalidPlannedCheck(origin, checker, sig, findings) {
			return nil, "execution plan contains an invalid or self check"
		}
		if expected[sig] == nil {
			expected[sig] = make(map[string]bool)
		}
		if expected[sig][checker] {
			return nil, "execution plan repeats a check"
		}
		expected[sig][checker] = true
	}
	return expected, ""
}

func invalidCheck(origin, checker string) bool {
	return !finder(origin) || !finder(checker) || origin == checker
}

func finder(id string) bool { return id == "finder-1" || id == "finder-2" }

func checkResultQuote(idx *evidence.DiffIndex, result *Result) bool {
	if result.Verdict == insufficient || result.Quote == nil {
		return false
	}
	q := result.Quote
	return evidence.MatchQuote(idx, evidence.QuoteRequest{Path: q.Path, Side: q.Side, Line: q.Line, Quote: q.Text}).Verified()
}

// Stamp discards agent-written cross standing and re-derives it from the
// bound artifacts.
func (s *Execution) Stamp(entries []any) {
	if !s.CrossRequired {
		clearCross(entries)
		return
	}
	if s.Active {
		s.refreshCapture()
	}
	entries = slices.DeleteFunc(slices.Clone(entries), s.Carried)
	for _, row := range entries {
		s.stampEntry(row)
	}
	s.blockingGap(entries)
}

// Carried reports a finding of an earlier round that this execution was never
// asked to check, because its reviewers did not report it. It keeps the cross
// standing of the round that found it, and its status: a finding nobody reports
// again is not a finding somebody fixed.
func (s *Execution) Carried(entry any) bool {
	if s == nil || !s.Active || s.Gap != "" {
		return false
	}
	_, planned := s.Expected[readcommon.ReviewSig(entry)]
	return !planned
}

func (s *Execution) stampEntry(row any) {
	entry, ok := row.(*jq.Obj)
	if !ok {
		return
	}
	prior, _ := entry.Get(executionVerification)
	verification, ok := prior.(*jq.Obj)
	if !ok {
		verification = jq.NewObj("quote", "unchecked")
	}
	sig := readcommon.ReviewSig(entry)
	checks := appendPriorChecks(s.Checked[sig], verification)
	if checks == nil {
		checks = []any{}
	}
	status := "pending"
	if s.Gap == "" && s.Eligible[sig] {
		status = "confirmed"
	}
	if hasRefutation(checks) {
		status = "contested"
	}
	cross := jq.NewObj(executionIDKey, s.ID, fieldStatus, status, "origins", checkerValues(s.Origins[sig]),
		"expected", checkerValues(s.Expected[sig]), "checks", checks)
	verification.Set("cross", cross)
	s.Eligible[sig] = EligibleCross(cross)
	entry.Set(executionVerification, verification)
}

// ExecutionEvidencePrefix identifies the execution gap in a stored receipt.
const ExecutionEvidencePrefix = "execution: "

// EvidenceProblem gives the execution gate the same error accounting as the
// rest of the evidence pass, even when the review contains no findings.
func (s *Execution) EvidenceProblem() *core.Problem {
	if !s.CrossRequired || (s.Gap == "" && s.BlockingGap == "" && s.SpecGap == "") {
		return nil
	}
	fix := "re-run the review to obtain complete cross checks"
	switch {
	case s.Incomplete():
		fix = s.resumeFix()
	case s.SpecOnly():
		fix = SpecFix
	}
	return &core.Problem{
		Path:    "$.execution",
		Code:    core.ProblemCodeExecutionIncomplete,
		Level:   core.ProblemLevelError,
		Message: s.gapMessage(),
		Fix:     fix,
	}
}

func (s *Execution) gapMessage() string {
	message := strings.TrimSpace(s.Gap + " " + s.BlockingGap)
	if message == "" || s.SpecGap == "" {
		return message + s.SpecGap
	}
	return message + "; " + s.SpecGap
}

// ReviewSHA is the digest of the review.json this execution was read with.
func (s *Execution) ReviewSHA() string {
	if s == nil {
		return ""
	}
	return s.reviewSHA
}

// ApplyEvidence refreshes the execution gap on a previously stored receipt.
func (s *Execution) ApplyEvidence(receipt *core.EvidenceReceipt) {
	if receipt == nil {
		return
	}
	problem := s.EvidenceProblem()
	settled := s.Active && receipt.ExecutionOnly != "" && receipt.ExecutionOnly == s.reviewSHA
	if problem == nil && !settled {
		return
	}
	receipt.Gaps = slices.DeleteFunc(receipt.Gaps, func(gap string) bool {
		return strings.HasPrefix(gap, ExecutionEvidencePrefix)
	})
	if problem == nil {
		receipt.Insufficient, receipt.ExecutionOnly = false, ""
		return
	}
	receipt.Insufficient = true
	receipt.Gaps = slices.Insert(receipt.Gaps, 0, ExecutionEvidencePrefix+problem.Message)
}

const (
	gapIncomplete     = "execution manifest is incomplete"
	gapPlanMissing    = "execution plan missing"
	gapReceiptMissing = "execution panel receipt missing"
	gapNoReview       = "the reviewers left no review.json"
)

// stopped reports a manifest that never became complete.
func (s *Execution) stopped() bool {
	manifest, _ := readObject(s.dir, launcherFile)
	return manifest != nil && readcommon.FieldOf(manifest, fieldStatus) != statusComplete
}

// NoReviewLeft refuses a bundle whose latest run had two reviewers and ended
// before either review was taken over, and names the way on. It is nil for a
// bundle that is only waiting for its first review.
func NoReviewLeft(dir string) *core.RefusalError {
	execution := CheckExecution(dir, nil)
	if execution.Gap != gapNoReview {
		return nil
	}
	ref := &core.RefusalError{Code: readcommon.CodeReviewUnfinished}
	drift, unreadable := execution.ResumeBlock()
	switch {
	case unreadable != "":
		ref.RestoreInput = unreadable
		ref.Message = core.Msgf("%s, and its run cannot be resumed: %s", execution.failed(), unreadable)
	case drift != "":
		ref.RunAgain = true
		ref.Message = core.Msgf("%s, and its run cannot be resumed: %s", execution.failed(), drift)
	default:
		ref.ResumeOffered = true
		ref.Message = core.Msgf("%s", execution.failed())
	}
	return ref
}

func (s *Execution) failed() string {
	manifest, _ := readObject(s.dir, launcherFile)
	rows, ok := readcommon.FieldOf(manifest, "failures").([]any)
	if !ok || len(rows) == 0 {
		return "the latest review did not finish: it is still running, or it was killed"
	}
	phases := make([]string, 0, len(rows))
	for _, row := range rows {
		phases = append(phases, core.Msgf("%s %s", jq.StrOf(readcommon.FieldOf(row, "phase")), jq.StrOf(readcommon.FieldOf(row, "code"))))
	}
	return "the latest review did not finish and left no review.json: " + strings.Join(phases, ", ")
}

// Incomplete reports whether a two-finder execution stopped before it
// finished with a gap `run --resume` repairs.
func (s *Execution) Incomplete() bool {
	return s != nil && s.CrossRequired && s.partial &&
		(s.Gap == gapIncomplete || s.Gap == gapPlanMissing || s.Gap == gapReceiptMissing || s.Gap == gapNoReview)
}

// ResumeSchema is the version of the launcher record's resume block this
// build writes and can continue.
const ResumeSchema = "3"

type resumeCheck struct{ drift, unreadable string }

// ResumeBlock reports what the bundle alone proves would stop `run --resume`;
// both are empty when nothing here does.
func (s *Execution) ResumeBlock() (drift, unreadable string) {
	if s == nil || s.dir == "" {
		return "", ""
	}
	if s.resume == nil {
		check := checkResume(s.dir)
		s.resume = &check
	}
	return s.resume.drift, s.resume.unreadable
}

func (s *Execution) resumeFix() string {
	drift, unreadable := s.ResumeBlock()
	switch {
	case unreadable != "":
		return "restore the input a resume reads (" + unreadable + "), then check the execution again"
	case drift != "":
		return "start a fresh execution without --resume (" + drift + ")"
	}
	return "continue the execution with run --resume"
}

const absentInput = "absent"

var sealedInputs = []struct{ file, key string }{
	{"full.diff", "full_diff_sha256"},
	{"run.json", "run_json_sha256"},
	{"context.txt", "context_txt_sha256"},
	{"threads.json", "threads_json_sha256"},
}

func checkResume(dir string) resumeCheck {
	manifest, _ := readObject(dir, launcherFile)
	if manifest == nil {
		return resumeCheck{unreadable: "launcher.json cannot be read"}
	}
	block, ok := readcommon.FieldOf(manifest, "resume").(*jq.Obj)
	if !ok || jq.StrOf(readcommon.FieldOf(block, "schema_version")) != ResumeSchema {
		return resumeCheck{drift: "the launcher record carries no resume fingerprint this build can verify"}
	}
	recorded := func(key string) string { return jq.StrOf(readcommon.FieldOf(block, key)) }
	bundled, problem := BundlePrompts(dir)
	if problem != "" {
		return resumeCheck{unreadable: problem}
	}
	if check := inputCheck(dir, recorded); check != (resumeCheck{}) {
		return check
	}
	return resumeCheck{drift: identityDrift(dir, bundled, recorded)}
}

func inputCheck(dir string, recorded func(string) string) resumeCheck {
	for _, input := range sealedInputs {
		now, err := sealedFileDigest(dir, input.file)
		if err != nil {
			return resumeCheck{unreadable: input.file + " cannot be read as a regular file"}
		}
		if now != recorded(input.key) {
			return resumeCheck{drift: input.file + " changed since the interrupted run"}
		}
	}
	return resumeCheck{}
}

// BundlePrompts is the prompts hash the bundle's receipt records, with both
// results empty when there is no receipt. problem names a receipt that is
// there and yields no hash.
func BundlePrompts(dir string) (hash, problem string) {
	digest, err := sealedFileDigest(dir, provenance.ReceiptFile)
	if err == nil && digest == absentInput {
		return "", ""
	}
	receipt, _ := readObject(dir, provenance.ReceiptFile)
	if err != nil || receipt == nil {
		return "", provenance.ReceiptFile + " cannot be read"
	}
	hash = jq.StrOf(readcommon.FieldOf(receipt, "prompts_hash"))
	if hash == "" {
		return "", provenance.ReceiptFile + " records no prompts_hash"
	}
	return hash, ""
}

func identityDrift(dir, bundled string, recorded func(string) string) string {
	binary := provenance.PromptsHash()
	switch {
	case cmp.Or(bundled, binary) != recorded("prompts_hash"):
		return "the bundle's prompts_hash changed since the interrupted run"
	case binary != recorded("binary_prompts_hash"):
		return "this binary's Procedure prompts differ from the interrupted run's"
	case readcommon.OpenBundle(dir).Reviewed() != recorded(executionHead):
		return "the reviewed head changed since the interrupted run"
	}
	return ""
}

func sealedFileDigest(dir, name string) (string, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", bad("execution bundle unreadable")
	}
	defer func() { _ = root.Close() }()
	if _, err := root.Lstat(name); errors.Is(readcommon.Missing(root, name, err), fs.ErrNotExist) {
		return absentInput, nil
	}
	file, err := readcommon.OpenRegularNoSymlinkIn(root, name)
	if err != nil {
		return "", bad("execution artifact unreadable")
	}
	defer func() { _ = file.Close() }()
	hash := sha256.New()
	read, err := io.Copy(hash, io.LimitReader(file, coreexec.FetchOutputCap+1))
	if err != nil || read > coreexec.FetchOutputCap {
		return "", bad("execution artifact unreadable")
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// Partial reports whether a two-finder execution's manifest stopped short of
// complete with a gap, resumable or not: its findings are unsettled either way.
func (s *Execution) Partial() bool {
	return s != nil && s.CrossRequired && s.partial && s.Gap != ""
}

// Problem is the bound execution failure exposed by readiness.
func (s *Execution) Problem() string {
	if !s.CrossRequired {
		return ""
	}
	if s.Gap != "" {
		return "execution: " + s.Gap
	}
	if s.BlockingGap != "" {
		return "execution: " + s.BlockingGap
	}
	if s.SpecGap != "" {
		return "execution: " + s.SpecGap
	}
	return ""
}

// SpecFix is what a person can do about a point a reviewer calls not met.
const SpecFix = "change the code so it meets the point, or correct the point in the issue, " +
	"then fetch, review and record again"

// SpecSplit is what a person can do about a point the reviewers disagree on.
const SpecSplit = "read the point and the code yourself: if the point is not met, change the code, " +
	"otherwise say it more clearly in the issue, then fetch, review and record again"

// SpecOnly reports a finished review held back by nothing but SpecGap.
func (s *Execution) SpecOnly() bool {
	return s != nil && s.CrossRequired && s.SpecGap != "" && s.Gap == "" && s.BlockingGap == ""
}

// EligibleCross requires completion and every assigned checker.
func EligibleCross(cross any) bool {
	if cross == nil {
		return true
	}
	if !completedCross(cross) {
		return false
	}
	expected := jq.Elements(readcommon.FieldOf(cross, "expected"))
	checks := jq.Elements(readcommon.FieldOf(cross, "checks"))
	if len(expected) == 0 || len(checks) != len(expected) {
		return false
	}
	seen := make(map[string]bool)
	for _, check := range checks {
		checker := jq.StrOf(readcommon.FieldOf(check, fieldChecker))
		if invalidCompletedCheck(seen, expected, check, checker) {
			return false
		}
		seen[checker] = true
	}
	return true
}

func confirmedQuote(check any) bool {
	return readcommon.FieldOf(check, fieldVerdict) == confirmed && readcommon.FieldOf(check, "quote_status") == "verified"
}

func checkerValues(values []string) []any {
	out := make([]any, len(values))
	for i, value := range values {
		out[i] = value
	}
	return out
}

func (s *Execution) specGap(review *jq.Obj) {
	rows, _ := review.Get("spec_checks")
	for _, row := range jq.Elements(rows) {
		if s.unbackedViolation(row) {
			s.SpecPoints = append(s.SpecPoints, jq.StrOf(readcommon.FieldOf(row, "item")))
		}
	}
	if len(s.SpecPoints) > 0 {
		s.SpecGap = "a reviewer says this point of the issue is not met: " + s.SpecPoints[0]
	}
}

func (s *Execution) unbackedViolation(row any) bool {
	return readcommon.FieldOf(row, fieldStatus) == "violated" && !s.Eligible[jq.StrOf(readcommon.FieldOf(row, "finding_sig"))]
}

func invalidCompletedCheck(seen map[string]bool, expected []any, check any, checker string) bool {
	return seen[checker] || !slices.Contains(expected, any(checker)) || !confirmedQuote(check)
}

func invalidPlannedCheck(origin, checker, sig string, findings []any) bool {
	return invalidCheck(origin, checker) || readcommon.ResolveSig(findings, sig) != sig
}

func aggregateVersion(review *jq.Obj) bool {
	return readcommon.FieldOf(review, "schema_version") == "2"
}

func appendPriorChecks(checks []any, verification *jq.Obj) []any {
	prior, _ := verification.Get("panel")
	for _, row := range jq.Elements(prior) {
		if readcommon.FieldOf(row, fieldVerdict) != refuted {
			continue
		}
		checks = append(checks, jq.NewObj(fieldChecker, readcommon.FieldOf(row, fieldChecker),
			fieldVerdict, refuted, "quote_status", "unverified", fieldEvidence, readcommon.FieldOf(row, fieldEvidence)))
	}
	return checks
}

func (s *Execution) seal(gap string) {
	s.Gap = gap
	if gap != "" {
		s.Eligible = make(map[string]bool)
		if gap != gapIncomplete {
			s.Checked = nil
		}
		s.SpecGap, s.SpecPoints = "", nil
	}
}

func sameAggregate(root, review *jq.Obj) bool {
	return sameReview(root, review) && aggregateVersion(root)
}

func crossQuoteDocument(quote *CodeQuote) any {
	if quote == nil {
		return nil
	}
	return jq.NewObj("path", quote.Path, "side", quote.Side, "line", quote.Line, "text", quote.Text)
}

func (s *Execution) planExpectations(plan *jq.Obj, findings []any) string {
	expected, gap := expectedChecks(plan, findings)
	if gap != "" {
		return gap
	}
	return s.initializeChecks(expected, findings)
}

func (s *Execution) assignCheckers(sig string, expected map[string]bool) {
	for checker := range expected {
		s.Expected[sig] = append(s.Expected[sig], checker)
		origin := "finder-1"
		if checker == origin {
			origin = "finder-2"
		}
		s.Origins[sig] = append(s.Origins[sig], origin)
	}
}

func completedCross(cross any) bool {
	return jq.StrOf(readcommon.FieldOf(cross, executionIDKey)) != "" && readcommon.FieldOf(cross, fieldStatus) == confirmed
}

func clearCross(entries []any) {
	for _, entry := range entries {
		verification, ok := readcommon.FieldOf(entry, executionVerification).(*jq.Obj)
		if ok {
			verification.Delete("cross")
		}
	}
}

func (s *Execution) readTopology(captured any) {
	count, _ := jq.IntOf(readcommon.FieldOf(captured, fieldFinders))
	switch {
	case count == twoFinders:
		s.Active = true
		s.captureFinders(count)
	case s.Active:
	case count == 1:
		s.oneFinder = true
		s.captureFinders(count)
	case storedTwoFinders(s.dir):
		s.captureFinders(twoFinders)
	case count == 0 && configuredFinders(captured) == 1:
		s.oneFinder = true
		s.captureFinders(1)
	default:
		s.captureFinders(count)
	}
}

func configuredFinders(captured any) int {
	defaults := readcommon.FieldOf(readcommon.FieldOf(captured, "resolved"), "defaults")
	count, _ := jq.IntOf(readcommon.FieldOf(readcommon.FieldOf(defaults, "values"), fieldFinders))
	return count
}

func (s *Execution) refreshCapture() {
	if s.Gap != "" {
		return
	}
	if readcommon.OpenBundle(s.dir).Reviewed() != s.head {
		s.seal("bundle head changed before applying cross checks")
		return
	}
	captured, _ := readObject(s.dir, "run.json")
	if jq.StrOf(readcommon.FieldOf(readcommon.FieldOf(captured, "execution"), "id")) != s.ID {
		s.seal("captured execution changed before applying cross checks")
		return
	}
	receipt, receiptRaw := readObject(s.dir, filepath.Join(executionVerification, "verdicts.json"))
	if receipt == nil || digest(receiptRaw) != s.receiptSHA {
		s.seal("execution panel receipt changed before applying cross checks")
	}
}
