package run

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	panelcore "github.com/stainless-code/verdict/internal/core/panel"
	recordcore "github.com/stainless-code/verdict/internal/core/record"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/noblock"
	"github.com/stainless-code/verdict/internal/provenance"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/storepath"
)

const (
	codeCannotResume = "cannot-resume"
	codeResumeDrift  = "resume-drift"
)

const (
	resumeSchema      = panelcore.ResumeSchema
	resumeRecordKey   = "resume"
	unionPhase        = "union"
	statusInProgress  = "in-progress"
	statusComplete    = "complete"
	statusPartial     = "partial"
	keyFullDiffSHA256 = "full_diff_sha256"
	keyRunJSONSHA256  = "run_json_sha256"
	keyInputsSHA256   = "inputs_sha256"
	keyConfigSHA256   = "config_sha256"
	keyPromptsHash    = "prompts_hash"
	keyBinaryPrompts  = "binary_prompts_hash"
	keyHeadSHA        = "head_sha"
	keyAgent          = "agent"
	keyAgentSource    = "agent_source"
	keyFinders        = "finders"
	keyFinderSource   = "finder_source"
	keyRequireCov     = "require_coverage"
	keyFingerprint    = "fingerprint"
	keyContextTXT     = "context_txt_sha256"
	keyThreadsJSON    = "threads_json_sha256"
	keyLaunchDef      = "launch_def_sha256"
	keyPassThrough    = "pass_through_sha256"
)

const (
	resumeArtifactCap    int64 = 4 << 20
	maxResumeRecordBytes int64 = 8 << 20
)

const (
	keyExecutionID = "execution_id"
	keyFailures    = "failures"
	keyStatus      = "status"
	keyPhase       = "phase"
)

type resumeFingerprint struct { //nolint:govet // field order is the published property order
	Fingerprint       string `json:"fingerprint"`
	FullDiffSHA256    string `json:"full_diff_sha256"`
	RunJSONSHA256     string `json:"run_json_sha256"`
	InputsSHA256      string `json:"inputs_sha256"`
	ConfigSHA256      string `json:"config_sha256"`
	PromptsHash       string `json:"prompts_hash"`
	BinaryPromptsHash string `json:"binary_prompts_hash"`
	HeadSHA           string `json:"head_sha"`
	Agent             string `json:"agent"`
	AgentSource       string `json:"agent_source,omitempty"`
	ContextTXTSHA256  string `json:"context_txt_sha256"`
	ThreadsJSONSHA256 string `json:"threads_json_sha256"`
	LaunchDefSHA256   string `json:"launch_def_sha256"`
	PassThroughSHA256 string `json:"pass_through_sha256"`
	Finders           int    `json:"finders"`
	FinderSource      string `json:"finder_source"`
	RequireCoverage   string `json:"require_coverage,omitempty"`
}

type fingerprintRow struct {
	key   string
	note  string
	value string
}

func (f *resumeFingerprint) rows() []fingerprintRow {
	return []fingerprintRow{
		{key: keyFullDiffSHA256, note: "full.diff changed since the interrupted run", value: f.FullDiffSHA256},
		{key: keyRunJSONSHA256, note: runStateFile + " changed since the interrupted run", value: f.RunJSONSHA256},
		{key: keyInputsSHA256, note: "the captured controls changed since the interrupted run", value: f.InputsSHA256},
		{key: keyConfigSHA256, note: "the captured config changed since the interrupted run", value: f.ConfigSHA256},
		{
			key: keyPromptsHash, note: "the bundle's " + keyPromptsHash + " changed since the interrupted run",
			value: f.PromptsHash,
		},
		{
			key: keyBinaryPrompts, note: "this binary's Procedure prompts differ from the interrupted run's",
			value: f.BinaryPromptsHash,
		},
		{key: keyHeadSHA, note: "the reviewed head changed since the interrupted run", value: f.HeadSHA},
		{key: keyAgent, note: "the agent differs from the interrupted run's", value: f.Agent},
		{
			key: keyAgentSource, note: "the agent definition source changed since the interrupted run",
			value: f.AgentSource,
		},
		{key: keyContextTXT, note: "context.txt changed since the interrupted run", value: f.ContextTXTSHA256},
		{key: keyThreadsJSON, note: "threads.json changed since the interrupted run", value: f.ThreadsJSONSHA256},
		{
			key: keyLaunchDef, note: "the agent's launch definition changed since the interrupted run",
			value: f.LaunchDefSHA256,
		},
		{
			key: keyPassThrough, note: "the pass-through arguments differ from the interrupted run's",
			value: f.PassThroughSHA256,
		},
		{key: keyFinders, note: "the finder count differs from the interrupted run's", value: strconv.Itoa(f.Finders)},
		{key: keyFinderSource, note: "the finder source changed since the interrupted run", value: f.FinderSource},
		{
			key: keyRequireCov, note: "--require-coverage differs from the interrupted run's",
			value: f.RequireCoverage,
		},
	}
}

func (f *resumeFingerprint) digest() string {
	var sb strings.Builder
	for _, row := range f.rows() {
		sb.WriteString(row.key)
		sb.WriteByte('=')
		sb.WriteString(row.value)
		sb.WriteByte('\n')
	}
	sum := sha256.Sum256([]byte(sb.String()))
	return hex.EncodeToString(sum[:])
}

func (f *resumeFingerprint) driftAgainst(prior *resumeFingerprint) string {
	now, then := f.rows(), prior.rows()
	for i := range now {
		if now[i].value != then[i].value {
			return driftNote(now[i], then[i].value)
		}
	}
	return ""
}

func driftNote(row fingerprintRow, recorded string) string {
	switch row.key {
	case keyAgent, keyFinders:
		return row.note + " (" + recorded + ")"
	default:
		return row.note
	}
}

type launcherResume struct {
	resumeFingerprint
	SchemaVersion string   `json:"schema_version"`
	ExecutionID   string   `json:"execution_id"`
	PriorStatus   string   `json:"prior_status,omitempty"`
	RecordedAt    string   `json:"recorded_at"`
	Reused        []string `json:"reused,omitempty"`
	Executed      []string `json:"executed,omitempty"`
	Attempts      int      `json:"attempts,omitempty"`
	AttemptsValid bool     `json:"-"`
}

func (r *launcherResume) wire() *jq.Obj {
	obj := jq.NewObj(
		"schema_version", r.SchemaVersion,
		keyExecutionID, r.ExecutionID,
		keyFingerprint, r.Fingerprint,
		keyFullDiffSHA256, r.FullDiffSHA256,
		keyRunJSONSHA256, r.RunJSONSHA256,
		keyInputsSHA256, r.InputsSHA256,
		keyConfigSHA256, r.ConfigSHA256,
		keyPromptsHash, r.PromptsHash,
		keyBinaryPrompts, r.BinaryPromptsHash,
		keyHeadSHA, r.HeadSHA,
		keyAgent, r.Agent,
		keyContextTXT, r.ContextTXTSHA256,
		keyThreadsJSON, r.ThreadsJSONSHA256,
		keyLaunchDef, r.LaunchDefSHA256,
		keyPassThrough, r.PassThroughSHA256,
		keyFinders, r.Finders,
		keyFinderSource, r.FinderSource,
		"recorded_at", r.RecordedAt,
	)
	if r.AgentSource != "" {
		obj.Set(keyAgentSource, r.AgentSource)
	}
	if r.RequireCoverage != "" {
		obj.Set(keyRequireCov, r.RequireCoverage)
	}
	if r.PriorStatus != "" {
		obj.Set("prior_status", r.PriorStatus)
	}
	if r.Attempts > 0 {
		obj.Set("attempts", r.Attempts)
	}
	if len(r.Reused) > 0 {
		obj.Set("reused", stringValues(r.Reused))
	}
	if len(r.Executed) > 0 {
		obj.Set("executed", stringValues(r.Executed))
	}
	return obj
}

func stringValues(in []string) []any {
	out := make([]any, 0, len(in))
	for _, s := range in {
		out = append(out, s)
	}
	return out
}

func launcherResumeOf(manifest *jq.Obj) *launcherResume {
	block, ok := readcommon.FieldOf(manifest, resumeRecordKey).(*jq.Obj)
	if !ok || jq.StrOf(readcommon.FieldOf(block, "schema_version")) != resumeSchema {
		return nil
	}
	attempts, valid := wholeAttempts(readcommon.FieldOf(block, "attempts"))
	record := &launcherResume{
		SchemaVersion: resumeSchema,
		ExecutionID:   jq.StrOf(readcommon.FieldOf(block, keyExecutionID)),
		PriorStatus:   jq.StrOf(readcommon.FieldOf(block, "prior_status")),
		RecordedAt:    jq.StrOf(readcommon.FieldOf(block, "recorded_at")),
		Attempts:      attempts,
		AttemptsValid: valid,
	}
	record.resumeFingerprint = resumeFingerprint{
		Fingerprint:       jq.StrOf(readcommon.FieldOf(block, keyFingerprint)),
		FullDiffSHA256:    jq.StrOf(readcommon.FieldOf(block, keyFullDiffSHA256)),
		RunJSONSHA256:     jq.StrOf(readcommon.FieldOf(block, keyRunJSONSHA256)),
		InputsSHA256:      jq.StrOf(readcommon.FieldOf(block, keyInputsSHA256)),
		ConfigSHA256:      jq.StrOf(readcommon.FieldOf(block, keyConfigSHA256)),
		PromptsHash:       jq.StrOf(readcommon.FieldOf(block, keyPromptsHash)),
		BinaryPromptsHash: jq.StrOf(readcommon.FieldOf(block, keyBinaryPrompts)),
		HeadSHA:           jq.StrOf(readcommon.FieldOf(block, keyHeadSHA)),
		Agent:             jq.StrOf(readcommon.FieldOf(block, keyAgent)),
		AgentSource:       jq.StrOf(readcommon.FieldOf(block, keyAgentSource)),
		ContextTXTSHA256:  jq.StrOf(readcommon.FieldOf(block, keyContextTXT)),
		ThreadsJSONSHA256: jq.StrOf(readcommon.FieldOf(block, keyThreadsJSON)),
		LaunchDefSHA256:   jq.StrOf(readcommon.FieldOf(block, keyLaunchDef)),
		PassThroughSHA256: jq.StrOf(readcommon.FieldOf(block, keyPassThrough)),
		Finders:           int(readcommon.NumOr(readcommon.FieldOf(block, keyFinders))),
		FinderSource:      jq.StrOf(readcommon.FieldOf(block, keyFinderSource)),
		RequireCoverage:   jq.StrOf(readcommon.FieldOf(block, keyRequireCov)),
	}
	if record.ExecutionID == "" || record.Fingerprint == "" {
		return nil
	}
	return record
}

func wholeAttempts(value any) (int, bool) {
	switch v := value.(type) {
	case int:
		return v, v >= 1
	case int64:
		return int(v), v >= 1 && v <= int64(math.MaxInt)
	case json.Number:
		n, err := strconv.Atoi(string(v))
		return n, err == nil && n >= 1
	case float64:
		return wholeFloat(v)
	default:
		return 0, false
	}
}

func wholeFloat(v float64) (int, bool) {
	if math.IsNaN(v) || math.IsInf(v, 0) || math.Trunc(v) != v {
		return 0, false
	}
	if v < 1 || v > float64(math.MaxInt) {
		return 0, false
	}
	return int(v), true
}

type resumePlan struct { //nolint:govet // the fingerprint value sits beside the record fields it names
	manifest     *jq.Obj
	failed       map[string]bool
	finderBytes  [][]byte
	crossBytes   [][]byte
	reuseFinder  []bool
	reuseCross   []bool
	crossPlanned []bool
	crossBatch   []bool
	executionID  string
	priorStatus  string
	finderSource string
	fingerprint  resumeFingerprint
	attempts     int
}

func (p *resumePlan) launchesPlanned() bool {
	if !p.findersReused() {
		return true
	}
	for i := range finderCount {
		if p.crossBatch[i] && !p.reuseCross[i] {
			return true
		}
	}
	return false
}

func (p *resumePlan) reusableFinder(index int) bool { return p.reuseFinder[index] }

func (p *resumePlan) findersReused() bool {
	for _, reuse := range p.reuseFinder {
		if !reuse {
			return false
		}
	}
	return true
}

func (p *resumePlan) reusedPhases() []string {
	out := make([]string, 0, finderCount*2)
	for i := range finderCount {
		if p.reuseFinder[i] {
			out = append(out, finderPhase(i))
		}
	}
	for i := range finderCount {
		if p.crossPlanned[i] && p.reuseCross[i] {
			out = append(out, crossPhase(i))
		}
	}
	return out
}

func (p *resumePlan) executedPhases() []string {
	out := make([]string, 0, finderCount*2+1)
	for i := range finderCount {
		if !p.reuseFinder[i] {
			out = append(out, finderPhase(i))
		}
	}
	out = append(out, unionPhase)
	for i := range finderCount {
		if p.crossPlanned[i] && !p.reuseCross[i] {
			out = append(out, crossPhase(i))
		}
	}
	return out
}

func (c *coordinator) readLauncherObject() (*jq.Obj, *core.RefusalError) {
	record := c.recordPath()
	raw, ref := c.recordBytes(record)
	if ref != nil || raw == nil {
		return nil, ref
	}
	value, err := jq.DecodeOrdered(raw)
	if err != nil {
		return nil, c.st.refuse(codeCannotResume, fmt.Sprintf(
			"the launcher record %s is not readable JSON: %v; re-run without --resume", record, err))
	}
	obj, ok := value.(*jq.Obj)
	if !ok {
		return nil, c.st.refuse(codeCannotResume, fmt.Sprintf(
			"the launcher record %s is not a JSON object; re-run without --resume", record))
	}
	return obj, nil
}

func (c *coordinator) recordBytes(record string) ([]byte, *core.RefusalError) {
	path := filepath.Join(c.dir, launcherFile)
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil
	case err != nil:
		return nil, c.st.refuse(codeCannotResume, fmt.Sprintf(
			"cannot inspect the launcher record %s: %v; re-run without --resume", record, err))
	case !info.Mode().IsRegular():
		return nil, c.st.refuse(codeCannotResume, fmt.Sprintf(
			"the launcher record %s is not a plain file; re-run without --resume", record))
	case info.Size() > maxResumeRecordBytes:
		return nil, c.st.refuse(codeCannotResume, fmt.Sprintf(
			"the launcher record %s is %d bytes, over the %d-byte record cap; re-run without --resume",
			record, info.Size(), maxResumeRecordBytes))
	}
	raw, err := noblock.ReadFile(path)
	if err != nil {
		return nil, c.st.refuse(codeCannotResume, fmt.Sprintf(
			"the launcher record %s cannot be read: %v; re-run without --resume", record, err))
	}
	return raw, nil
}

func (c *coordinator) planResume(captured *config.RunState) (*resumePlan, *core.RefusalError) {
	manifest, record, ref := c.readPriorExecution()
	if ref != nil {
		return nil, ref
	}
	if ref := c.checkResumeRecord(manifest, record); ref != nil {
		return nil, ref
	}
	if ref := c.checkReceipt(); ref != nil {
		return nil, ref
	}
	if ref := c.checkResumeCapture(record, captured); ref != nil {
		return nil, ref
	}
	if ref := c.checkPhasePaths(); ref != nil {
		return nil, ref
	}
	source, fingerprint, ref := c.verifyFingerprint(manifest, record, captured)
	if ref != nil {
		return nil, ref
	}
	c.id, c.source, c.fingerprint = record.ExecutionID, source, fingerprint
	return c.sealedPlan(manifest, record, source, &c.fingerprint)
}

func (c *coordinator) checkReceipt() *core.RefusalError {
	_, problem := panelcore.BundlePrompts(c.dir)
	if problem == "" {
		return nil
	}
	ref := c.st.refuse(codeMissingBundle, fmt.Sprintf("cannot resume %s: %s", c.recordPath(), problem))
	ref.RestoreInput = problem
	return ref
}

func (c *coordinator) sealedPlan(manifest *jq.Obj, record *launcherResume, source string,
	fingerprint *resumeFingerprint,
) (*resumePlan, *core.RefusalError) {
	reuse, sealed, ref := c.finderReuse(manifest)
	if ref != nil {
		return nil, ref
	}
	plan := &resumePlan{
		fingerprint: *fingerprint, manifest: manifest, failed: failedPhases(manifest),
		reuseFinder: reuse, finderBytes: sealed,
		reuseCross: make([]bool, finderCount), crossPlanned: make([]bool, finderCount),
		crossBatch: make([]bool, finderCount), crossBytes: make([][]byte, finderCount),
		executionID: record.ExecutionID, priorStatus: jq.StrOf(readcommon.FieldOf(manifest, keyStatus)),
		finderSource: source, attempts: record.Attempts + 1,
	}
	for i := range finderCount {
		if plan.reuseFinder[i] {
			c.reviews[i] = discoveryObject(plan.finderBytes[i])
		}
	}
	if ref := c.validateSealed(plan); ref != nil {
		return nil, ref
	}
	return plan, nil
}

func (c *coordinator) verifyFingerprint(manifest *jq.Obj, record *launcherResume,
	captured *config.RunState,
) (string, resumeFingerprint, *core.RefusalError) {
	if ref := c.resumeBudget(manifest); ref != nil {
		return "", resumeFingerprint{}, ref
	}
	_, source, ref := c.st.finderPolicy(captured)
	if ref != nil {
		return "", resumeFingerprint{}, ref
	}
	fingerprint, ref := c.fingerprintNow(captured, source)
	if ref != nil {
		return "", resumeFingerprint{}, ref
	}
	if drift := fingerprint.driftAgainst(&record.resumeFingerprint); drift != "" {
		return "", resumeFingerprint{}, c.st.refuse(codeResumeDrift, fmt.Sprintf(
			"cannot resume %s: %s; re-run without --resume to retire the interrupted "+
				"execution and review the bundle as it stands", c.recordPath(), drift))
	}
	return source, fingerprint, nil
}

func (c *coordinator) resumeBudget(manifest *jq.Obj) *core.RefusalError {
	block, ok := readcommon.FieldOf(manifest, "budget").(*jq.Obj)
	if !ok {
		if c.st.budget != nil {
			return c.st.refuse(codeResumeDrift,
				"the interrupted execution recorded no review budget, and --resume cannot add one "+
					"— re-run without --resume to review at this depth")
		}
		return nil
	}
	carried, err := recordedBudget(block)
	if err != nil {
		return c.st.refuse(codeCannotResume, fmt.Sprintf(
			"the launcher record's budget block is unreadable: %v; re-run without --resume", err))
	}
	c.st.recordBudgetCount(finderCount)
	if c.st.budget != nil && !sameBudget(carried, c.st.budget) {
		return c.st.refuse(codeResumeDrift,
			"the requested review budget differs from the interrupted execution's — "+
				"re-pass the depth it recorded, or re-run without --resume to review at this depth")
	}
	c.st.budget = carried
	return nil
}

func sameBudget(a, b *core.ReviewBudget) bool {
	return a.Tier == b.Tier && a.Source == b.Source && a.Requested == b.Requested &&
		a.Files == b.Files && a.DiffBytes == b.DiffBytes && a.Finders == b.Finders &&
		a.CrossCheck == b.CrossCheck && a.OverriddenBy == b.OverriddenBy &&
		slices.Equal(a.Reasons, b.Reasons)
}

func recordedBudget(block *jq.Obj) (*core.ReviewBudget, error) {
	budget := &core.ReviewBudget{}
	if err := json.Unmarshal([]byte(block.MarshalCompact()), budget); err != nil {
		return nil, jq.Sealed("decode budget block", err)
	}
	return budget, nil
}

func (c *coordinator) checkPhasePaths() *core.RefusalError {
	for _, name := range []string{finderPhase(0), finderPhase(1), crossPhase(0), crossPhase(1), verificationDir} {
		info, err := os.Lstat(filepath.Join(c.dir, name))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			return c.st.refuse(codeRecordFailed, fmt.Sprintf("cannot inspect phase path %s: %v", name, err))
		case !info.Mode().IsDir():
			return c.st.refuse(codeResumeDrift, fmt.Sprintf(
				"cannot resume: %s is not a plain directory, so the interrupted execution's "+
					"artifacts cannot be trusted; re-run without --resume", name))
		}
	}
	return nil
}

func priorFailures(manifest *jq.Obj) []any {
	return append([]any{}, jq.Elements(readcommon.FieldOf(manifest, keyFailures))...)
}

func (c *coordinator) validateSealed(plan *resumePlan) *core.RefusalError {
	if !plan.findersReused() {
		return nil
	}
	if ref := c.deriveUnion(); ref != nil {
		return ref
	}
	for i := range finderCount {
		if ref := c.sealedCross(plan, i); ref != nil {
			return ref
		}
	}
	return nil
}

func (c *coordinator) sealedCross(plan *resumePlan, index int) *core.RefusalError {
	checker := fmt.Sprintf("finder-%d", index+1)
	batch := crossBatch(c.plan, c.review, checker)
	plan.crossBatch[index] = len(batch) > 0
	if !plan.crossBatch[index] || plan.failed[crossPhase(index)] {
		return nil
	}
	artifact := filepath.Join(crossPhase(index), "verdicts.json")
	raw, bound, ref := c.recordedArtifact(plan.manifest, artifact)
	if ref != nil || raw == nil || bound == "" {
		return ref
	}
	if _, problems := c.checkCross(raw, checker, batch); len(problems) > 0 {
		return c.driftRefusal(artifact + " no longer passes the cross-check validation")
	}
	plan.crossBytes[index], plan.reuseCross[index] = raw, true
	return nil
}

func (c *coordinator) seedSealed() *core.RefusalError {
	if c.resume == nil {
		return nil
	}
	for i := range finderCount {
		if ref := c.seedCross(i); ref != nil {
			return ref
		}
	}
	return nil
}

func (c *coordinator) seedCross(index int) *core.RefusalError {
	if !c.resume.reuseCross[index] {
		return nil
	}
	artifact := filepath.Join(crossPhase(index), "verdicts.json")
	if ref := c.sealedBytes(c.resume.crossBytes[index], artifact); ref != nil {
		return ref
	}
	return c.bindPhase(crossPhase(index))
}

func (c *coordinator) readPriorExecution() (*jq.Obj, *launcherResume, *core.RefusalError) {
	manifest, ref := c.readLauncherObject()
	if ref != nil {
		return nil, nil, ref
	}
	if manifest == nil {
		return nil, nil, c.st.refuse(codeCannotResume, fmt.Sprintf(
			"no launcher record at %s, so there is no interrupted run to continue — "+
				"re-run without --resume to start one", c.recordPath()))
	}
	record := launcherResumeOf(manifest)
	if record == nil {
		return nil, nil, c.st.refuse(codeCannotResume,
			"the launcher record carries no resume fingerprint this build can verify "+
				"(it was written by another build) — re-run without --resume to retire it "+
				"and start a new execution")
	}
	return manifest, record, nil
}

func (c *coordinator) recordPath() string {
	return c.st.display(filepath.Join(c.dir, launcherFile))
}

func (c *coordinator) checkResumeRecord(manifest *jq.Obj, record *launcherResume) *core.RefusalError {
	status := jq.StrOf(readcommon.FieldOf(manifest, keyStatus))
	switch {
	case status == "":
		return c.st.refuse(codeCannotResume,
			"the launcher record names no status, so there is no execution to continue — "+
				"re-run without --resume")
	case status != statusInProgress && status != statusComplete && status != statusPartial:
		return c.st.refuse(codeCannotResume, fmt.Sprintf(
			"the launcher record status %q is not a resumable execution — re-run without --resume", status))
	case record.ExecutionID != jq.StrOf(readcommon.FieldOf(manifest, keyExecutionID)):
		return c.st.refuse(codeCannotResume,
			"the launcher record's resume block names a different execution than its manifest — "+
				"re-run without --resume")
	case !record.AttemptsValid || record.Attempts < 1:
		return c.st.refuse(codeCannotResume,
			"the launcher record's resume block carries an invalid attempt count "+
				"(must be a whole number of at least one) — re-run without --resume")
	}
	return nil
}

func (c *coordinator) checkResumeCapture(record *launcherResume, captured *config.RunState) *core.RefusalError {
	switch {
	case captured == nil || captured.Execution == nil:
		return c.st.refuse(codeCannotResume,
			runStateFile+" lost the captured execution reference — re-run without --resume")
	case captured.Execution.ID != record.ExecutionID:
		return c.st.refuse(codeResumeDrift, fmt.Sprintf(
			"%s records execution %q but the launcher record names %q; re-run without --resume",
			runStateFile, captured.Execution.ID, record.ExecutionID))
	case record.Finders != finderCount || captured.Execution.Finders != finderCount:
		return c.st.refuse(codeCannotResume, fmt.Sprintf(
			"--resume continues a two-finder execution; this bundle recorded %d finder(s)",
			max(record.Finders, captured.Execution.Finders)))
	case captured.Finders != 0 && captured.Finders != finderCount:
		return c.st.refuse(codeResumeDrift, fmt.Sprintf(
			"%s records %d finder(s) but the interrupted execution launched %d; re-run without --resume",
			runStateFile, captured.Finders, finderCount))
	case captured.FinderSource != "" && record.FinderSource != "" && captured.FinderSource != record.FinderSource:
		return c.st.refuse(codeResumeDrift,
			"the captured finder source no longer matches the interrupted execution; re-run without --resume")
	}
	return nil
}

func launchDefDigest(def *agentcatalog.Launch, restriction, review, grant []string) string {
	var sb strings.Builder
	sb.WriteString("binary=")
	sb.WriteString(def.Binary)
	sb.WriteByte('\n')
	for _, arg := range def.Args {
		sb.WriteString("arg=")
		sb.WriteString(arg)
		sb.WriteByte('\n')
	}
	for _, arg := range def.ProbeArgs {
		sb.WriteString("probe=")
		sb.WriteString(arg)
		sb.WriteByte('\n')
	}
	for _, arg := range def.DiscoveryArgs {
		sb.WriteString("discovery=")
		sb.WriteString(arg)
		sb.WriteByte('\n')
	}
	for _, arg := range restriction {
		sb.WriteString("restrict=")
		sb.WriteString(arg)
		sb.WriteByte('\n')
	}
	sealShellSettings(&sb, def)
	for _, arg := range def.ReviewArgs {
		sb.WriteString("row-review=")
		sb.WriteString(arg)
		sb.WriteByte('\n')
	}
	for _, arg := range review {
		sb.WriteString("review=")
		sb.WriteString(arg)
		sb.WriteByte('\n')
	}
	for _, arg := range grant {
		sb.WriteString("grant=")
		sb.WriteString(arg)
		sb.WriteByte('\n')
	}
	sum := sha256.Sum256([]byte(sb.String()))
	return hex.EncodeToString(sum[:])
}

func sealShellSettings(sb *strings.Builder, def *agentcatalog.Launch) {
	if def.Shell.ConfigVar == "" {
		return
	}
	sb.WriteString("shell-settings=")
	sb.WriteString(def.Shell.Config)
	sb.WriteByte('\n')
}

func passThroughDigest(args []string) string {
	var sb strings.Builder
	for _, arg := range args {
		sb.WriteString(strconv.Itoa(len(arg)))
		sb.WriteByte(':')
		sb.WriteString(arg)
		sb.WriteByte('\n')
	}
	sum := sha256.Sum256([]byte(sb.String()))
	return hex.EncodeToString(sum[:])
}

func (c *coordinator) fingerprintNow(captured *config.RunState, source string) (resumeFingerprint, *core.RefusalError) {
	diff, ref := snapshotFileDigest(c.dir, "full.diff")
	if ref != nil {
		return resumeFingerprint{}, ref
	}
	state, ref := snapshotFileDigest(c.dir, runStateFile)
	if ref != nil {
		return resumeFingerprint{}, ref
	}
	contextTXT, ref := snapshotFileDigest(c.dir, "context.txt")
	if ref != nil {
		return resumeFingerprint{}, ref
	}
	threadsJSON, ref := snapshotFileDigest(c.dir, "threads.json")
	if ref != nil {
		return resumeFingerprint{}, ref
	}
	binary := provenance.PromptsHash()
	recorded, _ := panelcore.BundlePrompts(c.dir)
	recorded = cmp.Or(recorded, binary)
	fingerprint := resumeFingerprint{
		FullDiffSHA256:    diff,
		RunJSONSHA256:     state,
		InputsSHA256:      captured.InputsSHA256,
		ConfigSHA256:      captured.ConfigSHA256,
		PromptsHash:       recorded,
		BinaryPromptsHash: binary,
		HeadSHA:           readcommon.OpenBundle(c.dir).Reviewed(),
		Agent:             c.base.def.Name,
		AgentSource:       c.base.def.Source,
		ContextTXTSHA256:  contextTXT,
		ThreadsJSONSHA256: threadsJSON,
		LaunchDefSHA256:   launchDefDigest(&c.base.def, c.base.restriction, c.base.review, c.base.grant),
		PassThroughSHA256: passThroughDigest(c.st.req.PassThrough),
		Finders:           finderCount,
		FinderSource:      source,
	}
	if c.st.req.RequireCoverage {
		fingerprint.RequireCoverage = "true"
	}
	fingerprint.Fingerprint = fingerprint.digest()
	return fingerprint, nil
}

func failedPhases(manifest *jq.Obj) map[string]bool {
	failed := map[string]bool{}
	for _, row := range jq.Elements(readcommon.FieldOf(manifest, keyFailures)) {
		if phase := jq.StrOf(readcommon.FieldOf(row, keyPhase)); phase != "" {
			failed[phase] = true
		}
	}
	return failed
}

func boundDigest(manifest *jq.Obj, name string) string {
	artifacts := readcommon.FieldOf(manifest, "artifacts")
	portable := portableKey(name)
	if digest := jq.StrOf(readcommon.FieldOf(artifacts, portable)); digest != "" {
		return digest
	}
	if windows := strings.ReplaceAll(portable, "/", `\`); windows != portable {
		return jq.StrOf(readcommon.FieldOf(artifacts, windows))
	}
	return ""
}

func (c *coordinator) finderReuse(manifest *jq.Obj) ([]bool, [][]byte, *core.RefusalError) {
	failed := failedPhases(manifest)
	reuse := make([]bool, finderCount)
	sealed := make([][]byte, finderCount)
	for i := range finderCount {
		raw, ref := c.reusableFinder(manifest, finderPhase(i), failed[finderPhase(i)])
		if ref != nil {
			return nil, nil, ref
		}
		reuse[i], sealed[i] = raw != nil, raw
	}
	return reuse, sealed, nil
}

func (c *coordinator) reusableFinder(manifest *jq.Obj, name string, failed bool) ([]byte, *core.RefusalError) {
	if failed {
		return nil, nil
	}
	artifact := filepath.Join(name, reviewFile)
	raw, bound, ref := c.recordedArtifact(manifest, artifact)
	if ref != nil || raw == nil || bound == "" {
		return nil, ref
	}
	if c.discoveryValid(raw) {
		return raw, nil
	}
	return nil, c.driftRefusal(artifact + " no longer passes the review checks")
}

func (c *coordinator) discoveryValid(raw []byte) bool {
	check, ref := recordcore.CheckDiscovery(c.dir, raw)
	return ref == nil && check.Errors == 0
}

func (c *coordinator) crossReuse(index int, checker string, batch []any) ([]any, bool, *core.RefusalError) {
	plan := c.resume
	if plan == nil || !plan.reuseCross[index] {
		return nil, false, nil
	}
	artifact := filepath.Join(crossPhase(index), "verdicts.json")
	if ref := c.sealedBytes(plan.crossBytes[index], artifact); ref != nil {
		return nil, false, ref
	}
	rows, problems := c.checkCross(plan.crossBytes[index], checker, batch)
	if len(problems) > 0 {
		return nil, false, c.driftRefusal(artifact + " no longer passes the cross-check validation")
	}
	return rows, true, nil
}

func (c *coordinator) sealedBytes(sealed []byte, artifact string) *core.RefusalError {
	digest, ref := snapshotFileDigest(c.dir, artifact)
	if ref != nil {
		return ref
	}
	if digest != shaHex(sealed) {
		return c.driftRefusal(artifact + " changed after the resume verified it")
	}
	return nil
}

func (c *coordinator) recordedArtifact(manifest *jq.Obj, artifact string) ([]byte, string, *core.RefusalError) {
	bound := boundDigest(manifest, artifact)
	if bound == "" {
		return nil, "", c.plainArtifact(artifact)
	}
	digest, ref := snapshotFileDigest(c.dir, artifact)
	if ref != nil {
		return nil, "", ref
	}
	switch digest {
	case snapshotAbsent:
		return nil, "", c.driftRefusal(artifact + " is missing from the interrupted execution")
	case bound:
	default:
		return nil, "", c.driftRefusal(artifact + " changed since the interrupted execution")
	}
	raw, ref := c.readArtifact(artifact)
	if ref != nil {
		return nil, "", ref
	}
	if shaHex(raw) != bound {
		return nil, "", c.driftRefusal(artifact + " changed while the resume read it")
	}
	return raw, bound, nil
}

func (c *coordinator) clearRelaunched(reused bool, phase, artifact string) *core.RefusalError {
	if reused || c.resume == nil {
		return nil
	}
	return c.clearStaleArtifact(phase, artifact)
}

func (c *coordinator) clearStaleArtifact(phase, artifact string) *core.RefusalError {
	rel := filepath.Join(phase, artifact)
	path := filepath.Join(c.dir, rel)
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return snapshotUnreadable(rel)
	case !info.Mode().IsRegular():
		return snapshotUnsafe(rel)
	}
	if err := storepath.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return c.st.refuse(codeRecordFailed, fmt.Sprintf("cannot clear stale artifact %s: %v", portableKey(rel), err))
	}
	return nil
}

func (c *coordinator) plainArtifact(artifact string) *core.RefusalError {
	info, err := os.Lstat(filepath.Join(c.dir, artifact))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return snapshotUnreadable(artifact)
	case !info.Mode().IsRegular():
		return snapshotUnsafe(artifact)
	}
	return nil
}

func (c *coordinator) readArtifact(artifact string) ([]byte, *core.RefusalError) {
	path := filepath.Join(c.dir, artifact)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, snapshotUnreadable(artifact)
	}
	if info.Size() > resumeArtifactCap {
		return nil, c.driftRefusal(fmt.Sprintf("%s is %d bytes, over the %d-byte resume read cap",
			artifact, info.Size(), resumeArtifactCap))
	}
	f, err := openNoFollow(c.dir, path)
	if err != nil {
		return nil, snapshotUnreadable(artifact)
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, resumeArtifactCap+1))
	if err != nil || int64(len(raw)) > resumeArtifactCap {
		return nil, snapshotUnreadable(artifact)
	}
	return raw, nil
}

func (c *coordinator) driftRefusal(detail string) *core.RefusalError {
	return c.st.refuse(codeResumeDrift, fmt.Sprintf(
		"cannot resume: %s; re-run without --resume to retire the interrupted execution", detail))
}

func (c *coordinator) resumeRecord(final bool) *jq.Obj {
	record := &launcherResume{
		SchemaVersion:     resumeSchema,
		ExecutionID:       c.id,
		resumeFingerprint: c.fingerprint,
		RecordedAt:        core.NowUTC(c.st.now()),
		Attempts:          1,
	}
	if c.resume != nil {
		record.PriorStatus = c.resume.priorStatus
		record.Attempts = c.resume.attempts
		if final {
			record.Reused = c.resume.reusedPhases()
			record.Executed = c.resume.executedPhases()
		}
	}
	return record.wire()
}

func (c *coordinator) resumeData() *core.RunResume {
	if c.resume == nil {
		return nil
	}
	return &core.RunResume{
		ExecutionID: c.id,
		PriorStatus: c.resume.priorStatus,
		Fingerprint: c.fingerprint.Fingerprint,
		PromptsHash: c.fingerprint.PromptsHash,
		Attempts:    c.resume.attempts,
		Reused:      c.resume.reusedPhases(),
		Executed:    c.resume.executedPhases(),
	}
}

func (st *state) reuseRefusal() *core.RefusalError {
	if !st.req.Resume {
		return nil
	}
	switch {
	case st.req.Print || st.req.StageRaw != "":
		return st.refuse(codeBadFlags,
			"--resume continues an interrupted execution and renders no command; drop --print/--stage")
	case st.drainDigest != "":
		return st.refuse(codeBadFlags, "--resume continues a two-finder run; drain launches one agent")
	case !st.twoFinders:
		return st.refuse(codeCannotResume,
			"--resume continues a two-finder execution, and this run would launch one finder — "+
				"re-run without --resume")
	}
	return nil
}
