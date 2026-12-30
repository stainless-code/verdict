// Package triagecore is the triage verb's domain service: the human override
// that flips one finding's status with a rationale (or --force / --dry-run).
package triagecore

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/kb"
	"github.com/stainless-code/verdict/internal/noblock"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/storelock"
)

// Request carries the resolved triage invocation.
type Request struct {
	core.ReadRequest
	Sig       string
	Status    string `enum:"open|addressed|wont-fix|false-positive|deferred"`
	Rationale string
	// Actor is who decides, a person if it is "".
	Actor  string
	Force  bool
	DryRun bool
	// RefuseWithheld, when true, refuses a policy-withheld finding with the
	// unknown-sig refusal.
	RefuseWithheld bool
}

// Response carries the flip summary.
type Response struct {
	At       string
	Next     string
	Human    string
	Data     *Data
	Warnings []string
}

// Data is the triage envelope's data profile.
type Data struct {
	Sig    string `json:"sig"`
	Status string `json:"status"`
	DryRun bool   `json:"dry_run,omitempty"`
}

// Wire renders the profile in published wire order; the dry-run flag keeps
// its trailing position.
func (d *Data) Wire() *jq.Obj {
	o := jq.NewObj("sig", d.Sig, "status", d.Status)
	if d.DryRun {
		o.Set("dry_run", true)
	}
	return o
}

type state struct { //nolint:govet // triage service state is allocated once per invocation
	req      *Request
	run      *config.RunState
	warnings []string
	human    string
	next     string
	data     *Data
}

// Run flips one finding's status in the bundle's findings store.
func Run(ctx context.Context, req *Request) (*Response, *core.RefusalError) {
	st := &state{req: req}
	if err := ctx.Err(); err != nil {
		return nil, st.refuse("canceled", "canceled before triage completed")
	}
	if ref := st.runTriage(ctx); ref != nil {
		return nil, ref
	}
	return st.response(), nil
}

func (st *state) warn(msg string) {
	st.warnings = append(st.warnings, msg)
	st.req.Warn(msg)
}

func (st *state) refuse(code, msg string) *core.RefusalError {
	return &core.RefusalError{Code: code, Message: core.Msgf("%s", msg), Warnings: st.warnings}
}

func (st *state) response() *Response {
	return &Response{
		At:       st.req.TimeUTC(),
		Next:     st.next,
		Human:    st.human,
		Data:     st.data,
		Warnings: st.warnings,
	}
}

func (st *state) openBundle() (string, *core.RefusalError) {
	dir, ref := readcommon.ResolveWritableBundleDir(st.req.RepoRootPath(), st.req.Pr)
	if ref != nil {
		return "", st.refuse(ref.Code, ref.Message)
	}
	return dir, requireFindingsFile(dir)
}

func (st *state) runTriage(ctx context.Context) *core.RefusalError {
	dir, ref := st.openBundle()
	if ref != nil {
		return ref
	}
	run, ref := config.VerifyRunState(dir)
	if ref != nil {
		return ref
	}
	st.run = run
	if ref := checkStatus(st.req.Status); ref != nil {
		return ref
	}
	full, ref := st.preflight(dir)
	if ref != nil {
		return ref
	}
	now := st.req.TimeUTC()
	if st.req.DryRun {
		st.dryRun(full)
		return nil
	}
	unlock, ref := st.lockBundle(ctx, dir)
	if ref != nil {
		return ref
	}
	defer unlock()
	return st.applyLocked(ctx, dir, now)
}

func (st *state) preflight(dir string) (string, *core.RefusalError) {
	entries, ref := st.readFindings(dir)
	if ref != nil {
		return "", ref
	}
	full, ref := st.checkEntries(entries)
	if ref != nil {
		return "", ref
	}
	if ref := st.requireRationale(); ref != nil {
		return "", ref
	}
	return full, nil
}

func (st *state) applyLocked(ctx context.Context, dir, now string) *core.RefusalError {
	entries, ref := st.readFindings(dir)
	if ref != nil {
		return ref
	}
	full, ref := st.checkEntries(entries)
	if ref != nil {
		return ref
	}
	return st.applyFlip(ctx, dir, entries, full, now)
}

func (st *state) checkEntries(entries []any) (string, *core.RefusalError) {
	full, ref := resolveSig(entries, st.req.Sig)
	if ref != nil {
		return "", ref
	}
	if st.req.RefuseWithheld && isWithheld(entries, full) {
		return "", &core.RefusalError{
			Code:    "unknown-sig",
			Message: "refusing triage: finding not in store",
		}
	}
	return full, nil
}

func (st *state) lockBundle(ctx context.Context, dir string) (func(), *core.RefusalError) {
	unlock, err := storelock.AcquireContext(ctx, dir+findingsSuffix, storelock.DefaultWait)
	if err == nil {
		return unlock, nil
	}
	if ctx.Err() != nil {
		return nil, st.refuse("canceled", "canceled before triage completed")
	}
	if errors.Is(err, storelock.ErrBusy) {
		return nil, st.refuse("store-busy",
			"another write holds the store lock on "+dir+findingsSuffix+" (retry in a moment)")
	}
	return nil, st.refuse("triage-failed",
		fmt.Sprintf("could not lock %s%s: %v", dir, findingsSuffix, err))
}

func isWithheld(entries []any, full string) bool {
	for _, entry := range entries {
		if jq.StrOf(readcommon.FieldOf(entry, fieldSig)) == full {
			return readcommon.WithheldSource(entry) != ""
		}
	}
	return false
}

func requireFindingsFile(dir string) *core.RefusalError {
	if !readcommon.IsFile(dir + findingsSuffix) {
		return &core.RefusalError{
			Code:    "missing-findings",
			Message: core.Msgf("missing %s%s (run post or record first)", dir, findingsSuffix),
		}
	}
	return nil
}

func checkStatus(status string) *core.RefusalError {
	switch status {
	case "open", statusAddressed, "wont-fix", "false-positive", "deferred":
		return nil
	default:
		return &core.RefusalError{
			Code: "bad-triage-status",
			Message: core.Msgf("refusing triage: unknown status '%s' "+
				"(want open|addressed|wont-fix|false-positive|deferred)", status),
		}
	}
}

func (st *state) readFindings(dir string) ([]any, *core.RefusalError) {
	raw, err := noblock.ReadFile(dir + findingsSuffix)
	if err != nil {
		return nil, corruptStore(dir)
	}
	entries, err := decodeEntries(raw)
	if err != nil {
		return nil, corruptStore(dir)
	}
	if ref := readcommon.OutdatedEntries(dir, entries); ref != nil {
		return nil, ref
	}
	return entries, nil
}

func corruptStore(dir string) *core.RefusalError {
	return &core.RefusalError{
		Code: "corrupt-store",
		Message: core.Msgf("findings store %s%s is unreadable or not a findings array "+
			"(re-run record to rebuild, or restore the file)", dir, findingsSuffix),
	}
}

func resolveSig(entries []any, prefix string) (string, *core.RefusalError) {
	switch full := readcommon.ResolveSig(entries, prefix); full {
	case "NONE":
		return "", &core.RefusalError{Code: "unknown-sig", Message: "refusing triage: sig not in store"}
	case "MANY":
		return "", &core.RefusalError{Code: "ambiguous-sig", Message: core.Msgf(
			"refusing triage: sig prefix %s fits several findings: %s", prefix, candidates(entries, prefix))}
	default:
		return full, nil
	}
}

// candidates names every finding that prefix fits, by its place and a prefix
// that fits it alone.
func candidates(entries []any, prefix string) string {
	var sigs, out []string
	for _, e := range entries {
		sigs = append(sigs, jq.StrOf(readcommon.FieldOf(e, fieldSig)))
	}
	for i, sig := range sigs {
		if !strings.HasPrefix(sig, prefix) {
			continue
		}
		name := shortestAlone(sigs, i)
		if name == "" {
			name = "no name of its own before the next verdict record"
		}
		out = append(out, core.FoldLine(readcommon.Locator(entries[i]))+" is "+name)
	}
	return strings.Join(out, ", ")
}

// shortestAlone is the shortest prefix, from eight characters on, that no other
// of the sigs starts with.
func shortestAlone(sigs []string, i int) string {
	for n := min(shortSig, len(sigs[i])); n <= len(sigs[i]); n++ {
		if !slices.ContainsFunc(slices.Concat(sigs[:i], sigs[i+1:]), func(other string) bool {
			return strings.HasPrefix(other, sigs[i][:n])
		}) {
			return sigs[i][:n]
		}
	}
	return ""
}

func (st *state) requireRationale() *core.RefusalError {
	if utf8.RuneCountInString(st.req.Rationale) < rationaleMin && !st.req.Force {
		return st.refuse("rationale-required",
			"refusing triage: rationale required (>=30 chars) unless --force")
	}
	return nil
}

func (st *state) rationaleFor() string {
	if st.req.Rationale == "" && st.req.Force {
		return forcedNote
	}
	return st.req.Rationale
}

func (st *state) kbThresholds() (int, string) {
	if st.run != nil && st.run.Resolved != nil {
		return st.run.Resolved.Defaults.Values.KBPolicy()
	}
	defaults := config.EnvDefaults(st.req.Env, st.warn)
	return defaults.KBPolicy()
}

func (st *state) applyFlip(ctx context.Context, dir string, entries []any, full, now string) *core.RefusalError {
	ratOut := st.rationaleFor()
	k := kb.New(st.warn)
	k.LoadBundled(dir)
	credited := st.stageCredit(k, entries, full, now)
	st.flipEntry(ctx, dir, entries, full, ratOut, now, credited)
	if ctx.Err() != nil {
		return st.refuse("canceled", "canceled before triage completed")
	}
	if err := writeFindings(dir, entries); err != nil {
		return st.refuse("triage-failed", fmt.Sprintf("could not write %s%s: %v", dir, findingsSuffix, err))
	}
	k.CommitStaged(dir+findingsSuffix, now)
	st.human = fmt.Sprintf("triaged %s -> %s", readcommon.Prefix(st.req.Sig), st.req.Status) + reopenNote(entries, full)
	st.next = "none — triage recorded"
	st.data = &Data{Sig: full, Status: st.req.Status}
	return nil
}

// reopenNote says what undoes a decision, so nobody learns it from a later
// record.
func reopenNote(entries []any, full string) string {
	i := slices.IndexFunc(entries, func(e any) bool { return jq.StrOf(readcommon.FieldOf(e, fieldSig)) == full })
	if i < 0 {
		return ""
	}
	e := entries[i]
	path := jq.StrOf(readcommon.FieldOf(e, "path"))
	decision, closed := readcommon.DecisionOf(e)
	switch {
	case !closed || path == "":
		return ""
	case decision.State == "":
		return " — nothing notes which code the last review read, so a later record opens it again; to close it for good, " +
			"record a review with this version first"
	case decision.Status == statusAddressed:
		return core.FoldLine(" — for " + path + " as it was reviewed. It opens again when that file is edited later, " +
			"so close findings after the last push")
	case !decision.Lines:
		return core.FoldLine(" — for " + path + " as it was reviewed, because its lines changed, or read like others there; " +
			"a later record opens it again if the file has changed by then")
	}
	return core.FoldLine(" — for the reviewed lines at " + readcommon.Locator(e) +
		"; a later record opens it again if they have changed by then")
}

func (st *state) stageCredit(k *kb.Ctx, entries []any, full, now string) []any {
	root := st.req.RepoRootPath()
	store := filepath.Join(root, kb.File)
	k.Root = root
	k.Policy = kb.PolicyFrom(st.kbThresholds())
	exists := readcommon.Exists(store)
	if readcommon.IsFile(store) {
		if _, err := kb.ParseRows(mustRead(store)); err != nil {
			st.warn(fmt.Sprintf("kb store %s unreadable — no credit for this flip (fix the bad line)", store))
			k.Broken = true
		}
	}
	k.ApplyCredit(entries, full, st.req.Status, st.actor(), "triage", now, exists)
	if k.Credited == nil {
		return []any{}
	}
	return k.Credited
}

func writeFindings(dir string, entries []any) error {
	return atomic.WriteFile(dir+findingsSuffix, []byte(jq.PrettyOrdered(entries)))
}

func (st *state) dryRun(full string) {
	st.human = fmt.Sprintf("triage --dry-run: would set %s -> %s (rationale %d chars, actor %s)",
		readcommon.Prefix(full), st.req.Status, utf8.RuneCountInString(st.req.Rationale), st.actor())
	st.next = "none — dry run, nothing written"
	st.data = &Data{Sig: full, Status: st.req.Status, DryRun: true}
}

func decodeEntries(raw []byte) ([]any, error) {
	doc, err := jq.DecodeOrdered(raw)
	if err != nil {
		//nolint:wrapcheck,errorlint // %v seals the boundary by design (GO-ERRORS-03)
		return nil, fmt.Errorf("decode findings: %v", err)
	}
	arr, ok := doc.([]any)
	if !ok {
		return nil, errNotArray
	}
	return arr, nil
}

func mustRead(path string) []byte {
	raw, err := noblock.ReadFile(path)
	if err != nil {
		return nil
	}
	return raw
}

func (st *state) flipEntry(ctx context.Context, dir string, entries []any, sig, rationale, now string, credited []any) {
	for _, e := range entries {
		if m, ok := e.(*jq.Obj); ok && m != nil && jq.StrOf(readcommon.FieldOf(m, fieldSig)) == sig {
			st.flipOne(ctx, dir, m, rationale, now, credited)
		}
	}
}

func (st *state) flipOne(ctx context.Context, dir string, m *jq.Obj, rationale, now string, credited []any) {
	m.Set("status", st.req.Status)
	m.Set("rationale", rationale)
	event := jq.NewObj(
		"at", now,
		"event", "triaged",
		"actor", st.actor(),
		"note", rationale,
	)
	st.stampCode(ctx, event, dir, m)
	if len(credited) > 0 {
		event.Set("kb_credit", credited)
	}
	hist := historyOf(m)
	hist = append(hist, event)
	m.Set("history", hist)
	m.Set("triagedAt", now)
	m.Set("triagedBy", st.actor())
	m.Delete("proposal")
}

// stampCode binds the decision to the code that the review recorded last read,
// so that a later record can tell whether that is still the one under review.
// What was fetched since is code that no review saw.
func (st *state) stampCode(ctx context.Context, event *jq.Obj, dir string, m *jq.Obj) {
	code := st.reviewedCode(ctx, dir, m)
	if code == nil {
		return
	}
	event.Set(readcommon.KeyDecisionState, code.State)
	event.Set(readcommon.KeyDecisionFile, code.File)
	if code.Lines && st.req.Status != statusAddressed {
		event.Set(readcommon.KeyDecisionLines, true)
	}
	if fetched := readcommon.OpenBundle(dir).Reviewed(); fetched != code.State {
		st.warn("a newer fetch has no recorded review yet. The decision is about the code that was reviewed, so the next " +
			"record opens the finding again if that code changed")
		return
	}
	if st.req.Status == statusAddressed && readcommon.CheckLocalFresh(ctx, st.commander(), st.req.RepoRootPath(), dir) != nil {
		st.warn("the checkout changed since this review. The decision is about the reviewed code, so the next record " +
			"opens the finding again: review the fix first, then close it")
	}
}

// reviewedCode is the code that a decision on m is about. An older version did
// not note it, and then it is what the bundle holds, as long as that is what
// the recorded review read.
func (st *state) reviewedCode(ctx context.Context, dir string, m *jq.Obj) *core.ReviewedCode {
	if code := core.ReviewedCodeOf(m); code != nil {
		return code
	}
	recorded := cmp.Or(readcommon.JSONStr(dir+"/record.json", "reviewed"), readcommon.JSONStr(dir+"/record.json", "head"))
	code := readcommon.FetchedCode(ctx, st.commander(), st.req.RepoRootPath(), dir, jq.StrOf(readcommon.FieldOf(m, "path")))
	if code == nil || code.State != recorded {
		return nil
	}
	return code
}

func (st *state) actor() string { return cmp.Or(st.req.Actor, "human") }

func (st *state) commander() core.Commander {
	if st.req.Runtime == nil || st.req.Commander == nil {
		return coreexec.Runner{}
	}
	return st.req.Commander
}

func historyOf(m *jq.Obj) []any {
	raw, _ := m.Get("history")
	if arr, ok := raw.([]any); ok {
		return arr
	}
	return []any{}
}

const (
	fieldSig        = "sig"
	shortSig        = 8
	statusAddressed = "addressed"
)

const (
	rationaleMin   = 30
	forcedNote     = "forced without rationale"
	findingsSuffix = "/findings.json"
)

var errNotArray = storeError("not a findings array")

type storeError string

func (e storeError) Error() string { return string(e) }
