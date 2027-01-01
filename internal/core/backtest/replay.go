package backtest

import (
	"context"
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

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/core"
	fetchcore "github.com/stainless-code/verdict/internal/core/fetch"
	recordcore "github.com/stainless-code/verdict/internal/core/record"
	runcore "github.com/stainless-code/verdict/internal/core/run"
	"github.com/stainless-code/verdict/internal/gitcmd"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/noblock"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/storepath"
)

const (
	modeReplay         = "replay"
	replayBundlePrefix = "bt-"
	replaySlugMax      = 48
	replayMaxReviews   = 99
	replayIndexWidth   = len("99")
	runIDMax           = replaySlugMax - len(replayBundlePrefix) - replayIndexWidth - len("-")
	replayRepo         = "local"
	replayPRsDir       = "prs"
	replayFile         = "replay.json"
	findingsFile       = "findings.json"
	replayPRWidth      = 3
	worktreePrefix     = ".worktree-bt-"
	defaultMaxReviews  = 10
	defaultReplayTO    = "300"
	defaultRounds      = "1"
	priceFormat        = "$%.2f"
	labelSep           = ": "
	floatBits          = 64
	gitWorktree        = "worktree"
	gitWorktreeAdd     = "add"
	gitWorktreeRemove  = "remove"
	gitWorktreePrune   = "prune"
	flagForce          = "--force"
	flagDetach         = "--detach"
)

const (
	statusOK           = "ok"
	statusBundleFailed = "bundle-failed"
	stopComplete       = "complete"
	stopMaxReviews     = "max-reviews"
	stopBudgetUSD      = "budget-usd"
)

const msgReplayCanceled = "canceled before backtest replay completed"

const (
	codeMissingBundle = "missing-bundle"
	codeBadTimeout    = "bad-timeout"
)

var replayStopCodes = []string{
	"agent-missing", "agent-spawn-failed", "unknown-agent", "bad-flags", "bad-timeout",
	"seed-path-unsafe", "review-sandbox-unavailable", "agent-runs-code",
	"agent-has-shell", codeCanceled, "spend-capped", "budget-unknown", "spend-unreadable",
}

// ReplayRequest is one `backtest replay` invocation: the injected runtime, the
// operator's agent and its pass-through arguments, the budgets, and the
// positionals the run artifacts live under.
type ReplayRequest struct { //nolint:govet // field grouping documents the request surface
	Runtime       *core.Runtime
	LookPath      func(string) (string, error)
	Effective     core.Effective
	PassThrough   []string
	Environ       []string
	RepoRoot      string
	Root          string
	Run           string
	Agent         string
	MaxReviewsRaw string
	BudgetRaw     string
	TimeoutRaw    string
	RoundsRaw     string
	SettingsPath  string
	JSONMode      bool
	Warnings      []string
	// AllowAgentTooling and AllowAgentShell are --allow-agent-tooling and
	// --allow-agent-shell, run's flags, for every review.
	AllowAgentTooling bool
	AllowAgentShell   bool
}

// ReplayResponse carries the replay envelope inputs and the accumulated
// warnings.
type ReplayResponse struct { //nolint:govet // field grouping documents the response surface
	Data     *ReplayData
	Warnings []string
	Next     string
	At       string
}

// ReplayData is the replay mode's envelope data object, in published key
// order.
type ReplayData struct {
	Run        string        `json:"run"`
	Mode       string        `json:"mode"`
	Agent      string        `json:"agent"`
	Budgets    ReplayBudgets `json:"budgets"`
	StopReason string        `json:"stop_reason"`
	PRs        []ReplayPR    `json:"prs"`
}

// ReplayBudgets is the resolved budget block: the caps the operator set, the
// wall clock the run gave each review, and the spend the run could price.
// SpentUSD is a lower bound when Unpriced is non-zero, and null when no
// review has a price — unknown, never zero.
type ReplayBudgets struct { //nolint:govet // field order is the published property order
	MaxReviews int      `json:"max_reviews"`
	BudgetUSD  *float64 `json:"budget_usd"`
	TimeoutS   int      `json:"timeout_s"`
	SpentUSD   *float64 `json:"spent_usd"`
	Unpriced   int      `json:"unpriced_reviews"`

	incomplete int // reviews that cost more than their row says
}

// ReplayPR is one row of the replay table: the candidate's position in the
// newest-first list, its PR number (null when the miner recovered none), the
// bundle the replay built, the outcome, and what it cost.
type ReplayPR struct { //nolint:govet // field order is the published property order
	PR      *int     `json:"pr"`
	CostUSD *float64 `json:"cost_usd"`
	N       int      `json:"n"`
	Status  string   `json:"status"`
	Bundle  string   `json:"bundle"`

	atLeast bool // the review cost more than CostUSD
}

// Wire renders the data object in published key order.
func (d *ReplayData) Wire() *jq.Obj {
	prs := make([]any, 0, len(d.PRs))
	for i := range d.PRs {
		prs = append(prs, d.PRs[i].wire())
	}
	return jq.NewObj(
		"run", d.Run,
		"mode", d.Mode,
		"agent", d.Agent,
		"budgets", d.Budgets.wire(),
		"stop_reason", d.StopReason,
		"prs", prs,
	)
}

func (p *ReplayPR) wire() *jq.Obj {
	return jq.NewObj(
		"n", p.N,
		"pr", optionalInt(p.PR),
		"status", p.Status,
		"bundle", p.Bundle,
		"cost_usd", optionalFloat(p.CostUSD),
	)
}

func (b *ReplayBudgets) wire() *jq.Obj {
	return jq.NewObj(
		"max_reviews", b.MaxReviews,
		"budget_usd", optionalFloat(b.BudgetUSD),
		"timeout_s", b.TimeoutS,
		"spent_usd", optionalFloat(b.SpentUSD),
		"unpriced_reviews", b.Unpriced,
	)
}

// ReplayPRDoc is `.verdict/backtest/<run>/prs/<NNN>/replay.json`: the resume
// record for one candidate. It carries the agent and pass-through arguments so
// a rerun with another agent refuses instead of overwriting a priced review.
type ReplayPRDoc struct { //nolint:govet // field order is the published property order
	SchemaVersion string   `json:"schema_version"`
	Run           string   `json:"run"`
	Head          string   `json:"head"`
	Base          string   `json:"base"`
	Agent         string   `json:"agent"`
	Status        string   `json:"status"`
	Bundle        string   `json:"bundle,omitempty"`
	Detail        string   `json:"detail,omitempty"`
	At            string   `json:"at"`
	PR            *int     `json:"pr"`
	CostUSD       *float64 `json:"cost_usd"`
	N             int      `json:"n"`
	PassThrough   []string `json:"pass_through"`

	// CostIncomplete is true where a launch did not say what it cost, so that the
	// review cost more than CostUSD.
	CostIncomplete bool `json:"cost_incomplete,omitempty"`
}

// MarkerDoc is the bundle marker a replay leaves in the bundle it built. It is
// the one guard the history rollups read: a marked bundle is benchmark input,
// never the operator's own review.
type MarkerDoc struct { //nolint:govet // field order is the published property order
	SchemaVersion string `json:"schema_version"`
	Mode          string `json:"mode"`
	Run           string `json:"run"`
	Head          string `json:"head"`
	Base          string `json:"base"`
	Agent         string `json:"agent"`
	PR            *int   `json:"pr"`
	N             int    `json:"n"`
}

// RunReplay executes `backtest replay`: for each mined candidate, newest first,
// build a local bundle at the candidate's own head and base, launch the
// operator's agent against a detached checkout of that head, record the review,
// and price it against the budgets.
func RunReplay(ctx context.Context, req *ReplayRequest) (resp *ReplayResponse, ref *core.RefusalError) {
	st := &state{rt: req.Runtime, cancelMsg: msgReplayCanceled, warnings: append([]string{}, req.Warnings...)}
	defer st.carryReplay(&resp, &ref)
	if ref := st.canceled(ctx); ref != nil {
		return nil, ref
	}
	run, ref := replayRunID(req.Run)
	if ref != nil {
		return nil, ref
	}
	budgets, ref := parseReplayBudgets(req)
	if ref != nil {
		return nil, ref
	}
	if ref := replayAgent(req.Agent); ref != nil {
		return nil, ref
	}
	st.trust = st.readTrust(ctx)
	root, ref := st.resolveRoot(ctx, req.RepoRoot)
	if ref != nil {
		return nil, ref
	}
	st.root = root
	candidates, ref := st.replayCandidates(run)
	if ref != nil {
		return nil, ref
	}
	data, ref := st.replayAll(ctx, req, run, candidates, budgets)
	if ref != nil {
		return nil, ref
	}
	st.humanReplay(data)
	return &ReplayResponse{
		Data:     data,
		Warnings: st.warnings,
		Next: "inspect .verdict/backtest/" + run + "/prs/<NNN>/replay.json; " +
			"scoring against the later fix lands in a later slice",
		At: st.timeUTC(),
	}, nil
}

func (st *state) carryReplay(resp **ReplayResponse, ref **core.RefusalError) {
	if *ref != nil {
		(*ref).Warnings = st.warnings
	}
	if *resp != nil {
		(*resp).Warnings = st.warnings
	}
}

func replayRunID(run string) (string, *core.RefusalError) {
	if run == "" {
		return "", &core.RefusalError{Code: codeBadFlags, Message: "backtest replay needs --run <id> (the run 'backtest mine' wrote)"}
	}
	if ref := runIDSlug(run); ref != nil {
		return "", ref
	}
	return run, nil
}

func replayAgent(agent string) *core.RefusalError {
	if agent == "" {
		return &core.RefusalError{
			Code:    codeBadFlags,
			Message: core.Msgf("backtest replay needs --agent <name> (known: %s)", strings.Join(runcore.AgentNames(), ", ")),
		}
	}
	if !slices.Contains(runcore.AgentNames(), agent) {
		return &core.RefusalError{Code: "unknown-agent", Message: core.Msgf(
			"unknown agent '%s' (known: %s)", agent, strings.Join(runcore.AgentNames(), ", "))}
	}
	return nil
}

func (st *state) replayCandidates(run string) ([]Candidate, *core.RefusalError) {
	path := filepath.Join(st.root, artifactDir, run, "mine.json")
	raw, err := noblock.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, st.refuse(codeMissingBundle, fmt.Sprintf(
			"backtest run '%s' has no mine.json — mine it first (verdict backtest mine --since <span> --run %s)",
			run, run))
	}
	if err != nil {
		return nil, st.refuse(codeBacktestFail, "cannot read "+display(st.root, path)+labelSep+err.Error())
	}
	var doc MineDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, st.refuse(codeCorruptStore, "unreadable "+display(st.root, path)+"; re-mine the run")
	}
	candidates := slices.Clone(doc.Candidates)
	slices.SortFunc(candidates, compareNewest)
	return candidates, nil
}

//nolint:gocritic // slices.SortFunc's comparator takes value rows
func compareNewest(a, b Candidate) int {
	return -compareCandidates(a, b)
}

type replayBudgets struct {
	budgetUSD  *float64
	timeoutRaw string
	roundsRaw  string
	maxReviews int
	timeout    int
}

func parseReplayBudgets(req *ReplayRequest) (replayBudgets, *core.RefusalError) {
	out := replayBudgets{timeoutRaw: req.TimeoutRaw, roundsRaw: req.RoundsRaw}
	if out.timeoutRaw == "" {
		out.timeoutRaw = defaultReplayTO
	}
	if out.roundsRaw == "" {
		out.roundsRaw = defaultRounds
	}
	capped, ref := positiveInt(req.MaxReviewsRaw, defaultMaxReviews, codeBadFlags,
		"--max-reviews must be a positive whole number")
	if ref != nil {
		return out, ref
	}
	if capped > replayMaxReviews {
		return out, &core.RefusalError{Code: codeBadFlags, Message: core.Msgf(
			"--max-reviews must be at most %d: a `bt-<n>-<run>` name has room for %d digits, got %d",
			replayMaxReviews, replayIndexWidth, capped)}
	}
	out.maxReviews = capped
	timeout, ref := positiveInt(out.timeoutRaw, 0, codeBadTimeout,
		"timeout must be a positive number of seconds")
	if ref != nil {
		return out, ref
	}
	out.timeout = timeout
	if ref := replayRounds(out.roundsRaw); ref != nil {
		return out, ref
	}
	budget, ref := replayBudgetUSD(req.BudgetRaw)
	if ref != nil {
		return out, ref
	}
	out.budgetUSD = budget
	return out, nil
}

func replayRounds(raw string) *core.RefusalError {
	n, err := strconv.Atoi(raw)
	if err != nil || n < runcore.MinRounds || n > runcore.MaxRounds || !digitsOnly(raw) {
		return &core.RefusalError{Code: codeBadFlags, Message: core.Msgf(
			"--rounds must be %d-%d, got '%s'", runcore.MinRounds, runcore.MaxRounds, raw)}
	}
	return nil
}

func positiveInt(raw string, dflt int, code, want string) (int, *core.RefusalError) {
	if raw == "" {
		return dflt, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 || !digitsOnly(raw) {
		return 0, &core.RefusalError{Code: code, Message: core.Msgf("%s, got '%s'", want, raw)}
	}
	return n, nil
}

func digitsOnly(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func replayBudgetUSD(raw string) (*float64, *core.RefusalError) {
	if raw == "" {
		return nil, nil
	}
	usd, err := strconv.ParseFloat(raw, floatBits)
	if err != nil || usd <= 0 || math.IsNaN(usd) || math.IsInf(usd, 0) {
		return nil, &core.RefusalError{
			Code:    codeBadFlags,
			Message: core.Msgf("--budget-usd must be a positive dollar amount, got '%s'", raw),
		}
	}
	return &usd, nil
}

type replaySession struct {
	st     *state
	req    *ReplayRequest
	run    string
	prs    []ReplayPR
	priced []float64
	// earlier is what earlier tries of this run cost, of the reviews that this one
	// makes again and has not come to yet.
	earlier map[int]paid
	budgets replayBudgets
}

func (st *state) replayAll(
	ctx context.Context, req *ReplayRequest, run string, candidates []Candidate, budgets replayBudgets,
) (*ReplayData, *core.RefusalError) {
	s := &replaySession{st: st, req: req, run: run, budgets: budgets}
	data := &ReplayData{
		Run: run, Mode: modeReplay, Agent: req.Agent, StopReason: stopComplete,
		Budgets: ReplayBudgets{MaxReviews: budgets.maxReviews, BudgetUSD: budgets.budgetUSD, TimeoutS: budgets.timeout},
	}
	st.humanLine(replayHeader(data))
	s.recallEarlier(candidates)
	reason, ref := s.walk(ctx, candidates)
	if ref != nil {
		return nil, ref
	}
	data.StopReason = reason
	data.PRs = s.prs
	s.spend(&data.Budgets)
	return data, nil
}

func (s *replaySession) walk(ctx context.Context, candidates []Candidate) (string, *core.RefusalError) {
	for i := range candidates {
		if ref := s.st.canceled(ctx); ref != nil {
			return "", ref
		}
		if reason, stop := s.stop(); stop {
			return reason, nil
		}
		entry, ref := s.one(ctx, i+1, &candidates[i])
		if ref != nil {
			return "", ref
		}
		s.prs = append(s.prs, entry)
		s.st.humanLine(replayLine(&entry))
	}
	return stopComplete, nil
}

func (s *replaySession) stop() (string, bool) {
	if len(s.prs) >= s.budgets.maxReviews {
		return stopMaxReviews, true
	}
	if s.overBudget() {
		return stopBudgetUSD, true
	}
	return "", false
}

func (s *replaySession) one(ctx context.Context, n int, c *Candidate) (ReplayPR, *core.RefusalError) {
	doc, complete, ref := s.stored(n, c)
	if ref != nil {
		return ReplayPR{}, ref
	}
	if complete {
		entry := ReplayPR{N: n, PR: c.PR, Status: doc.Status, Bundle: doc.Bundle}
		s.charge(&entry, paid{usd: doc.CostUSD, atLeast: doc.CostIncomplete})
		return s.settle(entry), nil
	}
	return s.replay(ctx, n, c)
}

func (s *replaySession) replay(ctx context.Context, n int, c *Candidate) (ReplayPR, *core.RefusalError) {
	wt, status, detail, ref := s.st.worktreeAdd(ctx, s.run, n, c.Head)
	if ref != nil {
		return ReplayPR{}, ref
	}
	if status != "" {
		return s.failed(n, c, s.unmade(n), status, detail)
	}
	defer s.st.worktreeRemove(ctx, wt)
	dir, status, detail, ref := s.bundle(ctx, n, c)
	if ref != nil {
		return ReplayPR{}, ref
	}
	if status != "" {
		return s.failed(n, c, s.unmade(n), status, detail)
	}
	entry := ReplayPR{N: n, PR: c.PR, Status: statusOK, Bundle: readcommon.BundleName(dir)}
	if ref := s.st.writeMarker(dir, s.run, n, c, s.req.Agent); ref != nil {
		return ReplayPR{}, ref
	}
	return s.reviewed(ctx, n, c, dir, wt, entry)
}

func (s *replaySession) reviewed(
	ctx context.Context, n int, c *Candidate, dir, wt string, entry ReplayPR,
) (ReplayPR, *core.RefusalError) {
	before := readBundleSpend(dir)
	status, detail, ref := s.review(ctx, wt, entry.Bundle)
	if ref != nil {
		return ReplayPR{}, ref
	}
	after := readBundleSpend(dir)
	for _, err := range after.unreadable {
		s.st.warn(fmt.Sprintf("the cost of review %d cannot be read: %v", n, err))
	}
	s.charge(&entry, s.earlier[n].and(after.since(before)))
	if status != statusOK {
		return s.failed(n, c, &entry, status, detail)
	}
	if ref := s.record(ctx, entry.Bundle); ref != nil {
		if ref.Code == codeCanceled {
			return ReplayPR{}, ref
		}
		return s.failed(n, c, &entry, ref.Code, ref.Message)
	}
	if ref := s.st.writePR(s.run, n, s.prDoc(n, c, &entry, "")); ref != nil {
		return ReplayPR{}, ref
	}
	return s.settle(entry), nil
}

// failed keeps the row of a review that failed, with what it cost all the same.
func (s *replaySession) failed(n int, c *Candidate, entry *ReplayPR, status, detail string) (ReplayPR, *core.RefusalError) {
	entry.N, entry.PR, entry.Status = n, c.PR, status
	if ref := s.st.writePR(s.run, n, s.prDoc(n, c, entry, detail)); ref != nil {
		return ReplayPR{}, ref
	}
	return s.settle(*entry), nil
}

// unmade is the row of a review that did not come to its launch this time.
func (s *replaySession) unmade(n int) *ReplayPR {
	var entry ReplayPR
	s.charge(&entry, s.earlier[n])
	return &entry
}

func (s *replaySession) charge(entry *ReplayPR, cost paid) {
	entry.CostUSD, entry.atLeast = cost.usd, cost.atLeast
}

func (s *replaySession) prDoc(n int, c *Candidate, entry *ReplayPR, detail string) *ReplayPRDoc {
	return &ReplayPRDoc{
		SchemaVersion: schemaVersion,
		Run:           s.run,
		N:             n,
		PR:            c.PR,
		Head:          c.Head,
		Base:          c.Base,
		Agent:         s.req.Agent,
		PassThrough:   append([]string{}, s.req.PassThrough...),
		Status:        entry.Status,
		Bundle:        entry.Bundle,
		CostUSD:       entry.CostUSD,
		Detail:        detail,

		CostIncomplete: entry.atLeast,
		At:             s.st.timeUTC(),
	}
}

// recallEarlier finds what earlier tries cost of the reviews that this run will
// make again.
func (s *replaySession) recallEarlier(candidates []Candidate) {
	s.earlier = map[int]paid{}
	for i := range candidates {
		n := i + 1
		// A row that cannot be read is refused when its turn comes.
		doc, complete, ref := s.stored(n, &candidates[i])
		if ref != nil || complete {
			continue
		}
		s.earlier[n] = paid{usd: doc.CostUSD, atLeast: doc.CostIncomplete}.orMore(s.inBundle(n, &candidates[i]))
	}
}

// inBundle is for a try that was killed: it wrote no row, but its receipts are
// in the bundle. nil without one of this very review: a run that was mined
// anew can have another change in its place.
func (s *replaySession) inBundle(n int, c *Candidate) *bundleSpend {
	dir := filepath.Join(readcommon.StateDir(s.st.root), "local-"+replayBundleName(s.run, n))
	raw, err := noblock.ReadFile(filepath.Join(dir, readcommon.BacktestMarkerFile))
	if err != nil {
		return nil
	}
	var made MarkerDoc
	if err := json.Unmarshal(raw, &made); err != nil || made.Head != c.Head || made.Base != c.Base || made.Agent != s.req.Agent {
		return nil
	}
	return readBundleSpend(dir)
}

func (s *replaySession) prices() []float64 {
	prices := slices.Clone(s.priced)
	for _, earlier := range s.earlier {
		if earlier.usd != nil {
			prices = append(prices, *earlier.usd)
		}
	}
	return prices
}

func (s *replaySession) settle(entry ReplayPR) ReplayPR {
	delete(s.earlier, entry.N)
	if entry.atLeast && entry.CostUSD != nil {
		s.st.warn(fmt.Sprintf(costIncomplete, entry.N))
	}
	if entry.CostUSD != nil {
		s.priced = append(s.priced, *entry.CostUSD)
	}
	return entry
}

func (s *replaySession) stored(n int, c *Candidate) (*ReplayPRDoc, bool, *core.RefusalError) {
	var doc ReplayPRDoc
	raw, err := noblock.ReadFile(s.st.prPath(s.run, n))
	if errors.Is(err, fs.ErrNotExist) {
		return &doc, false, nil
	}
	if err != nil {
		return nil, false, s.st.refuse(codeBacktestFail, "cannot read "+s.st.displayPR(s.run, n)+labelSep+err.Error())
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, false, s.st.refuse(codeCorruptStore, "unreadable "+s.st.displayPR(s.run, n)+"; delete it to replay this PR again")
	}
	if ref := s.mismatch(&doc, c, n); ref != nil {
		return nil, false, ref
	}
	return &doc, doc.Status == statusOK && s.kept(&doc), nil
}

func (s *replaySession) kept(doc *ReplayPRDoc) bool {
	if doc.Bundle == "" {
		return false
	}
	dir, ref := readcommon.ResolveBundleDir(s.st.root, doc.Bundle)
	if ref != nil {
		return false
	}
	info, err := os.Stat(filepath.Join(filepath.FromSlash(dir), findingsFile))
	return err == nil && info.Mode().IsRegular()
}

func (s *replaySession) mismatch(doc *ReplayPRDoc, c *Candidate, n int) *core.RefusalError {
	if doc.Agent == s.req.Agent && slices.Equal(doc.PassThrough, s.req.PassThrough) &&
		doc.Head == c.Head && doc.Base == c.Base {
		return nil
	}
	return s.st.refuse(codeRunMismatch, fmt.Sprintf(
		"run '%s' PR %d was replayed as %s..%s with agent '%s'; re-run that way, or delete %s",
		s.run, n, short(doc.Base), short(doc.Head), doc.Agent, s.st.displayRun(s.run)))
}

func (s *replaySession) spend(budgets *ReplayBudgets) {
	for i := range s.prs {
		switch {
		case s.prs[i].CostUSD == nil:
			budgets.Unpriced++
		case s.prs[i].atLeast:
			budgets.incomplete++
		}
	}
	if prices := s.prices(); len(prices) > 0 {
		total := readcommon.Round4(sumPrices(prices))
		budgets.SpentUSD = &total
	}
}

func (s *replaySession) overBudget() bool {
	if s.budgets.budgetUSD == nil {
		return false
	}
	prices := s.prices()
	spent := sumPrices(prices)
	if spent >= *s.budgets.budgetUSD {
		return true
	}
	projected, ok := medianPrice(prices)
	return ok && spent+projected > *s.budgets.budgetUSD
}

func sumPrices(prices []float64) float64 {
	total := 0.0
	for _, price := range prices {
		total += price
	}
	return total
}

func medianPrice(prices []float64) (float64, bool) {
	if len(prices) == 0 {
		return 0, false
	}
	sorted := slices.Clone(prices)
	slices.Sort(sorted)
	mid := len(sorted) / 2
	if len(sorted)%2 == 1 {
		return sorted[mid], true
	}
	return (sorted[mid-1] + sorted[mid]) / 2, true
}

func (s *replaySession) bundle(ctx context.Context, n int, c *Candidate) (string, string, string, *core.RefusalError) {
	name := replayBundleName(s.run, n)
	resp, err := fetchcore.RunLocal(ctx, s.fetchRequest(name, c))
	if err == nil {
		return s.bundleDir(resp.Data.Dir), "", "", nil
	}
	if ctx.Err() != nil {
		return "", "", "", s.st.refuse(codeCanceled, msgReplayCanceled)
	}
	if _, ok := errors.AsType[*core.MissingToolError](err); ok {
		return "", "", "", s.st.refuse(codeBacktestFail, "backtest replay needs git on PATH: "+err.Error())
	}
	if typed, ok := errors.AsType[*core.RefusalError](err); ok {
		return "", typed.Code, typed.Message, nil
	}
	return "", statusBundleFailed, err.Error(), nil
}

func replayBundleName(run string, n int) string {
	return replayBundlePrefix + strconv.Itoa(n) + "-" + run
}

func (s *replaySession) bundleDir(dir string) string {
	if filepath.IsAbs(dir) {
		return filepath.Clean(dir)
	}
	return filepath.Join(s.st.root, filepath.FromSlash(dir))
}

func (s *replaySession) fetchRequest(name string, c *Candidate) *fetchcore.LocalRequest {
	read := s.readRequest(replayRepo, name)
	return &fetchcore.LocalRequest{
		ReadRequest:  read,
		Flags:        fetchcore.LocalFlags{RangeSpec: c.Base + ".." + c.Head},
		SettingsPath: s.req.SettingsPath,
		Effective:    s.req.Effective,
		JSONMode:     s.req.JSONMode,
		Human:        io.Discard,
		Diag:         io.Discard,
	}
}

func (s *replaySession) review(ctx context.Context, checkout, bundle string) (string, string, *core.RefusalError) {
	resp, ref := runcore.Run(ctx, s.runRequest(bundle, checkout))
	if ref == nil {
		return statusOK, "", nil
	}
	if slices.Contains(replayStopCodes, ref.Code) {
		out := &core.RefusalError{Code: ref.Code, Message: core.Msgf("%s", core.Trusted(ref.Message))}
		if ref.Code == codeCanceled {
			out.Message = msgReplayCanceled
		}
		if resp != nil {
			out.Warnings = resp.Warnings
		}
		return "", "", out
	}
	return ref.Code, ref.Message, nil
}

func (s *replaySession) runRequest(bundle, checkout string) *core.RunRequest {
	return &core.RunRequest{
		ReadRequest: s.readRequest(replayRepo, bundle),
		LookPath:    s.req.LookPath,
		PassThrough: s.req.PassThrough,
		Environ:     s.req.Environ,
		Agent:       s.req.Agent,
		Checkout:    checkout,
		TimeoutRaw:  s.budgets.timeoutRaw,
		RoundsRaw:   s.budgets.roundsRaw,
		FindersRaw:  "1",
		JSONMode:    s.req.JSONMode,

		AllowAgentTooling: s.req.AllowAgentTooling,
		AllowAgentShell:   s.req.AllowAgentShell,
		SpendReceipt:      true,
		SpendMeans:        core.SpendMeans{NoConsent: true, FetchesItself: true, OldCommits: true},
	}
}

func (s *replaySession) record(ctx context.Context, bundle string) *core.RefusalError {
	if cancel := s.st.canceled(ctx); cancel != nil {
		return cancel
	}
	resp, ref := recordcore.Run(ctx, &recordcore.Request{
		ReadRequest: s.readRequest(replayRepo, bundle),
		Effective:   s.req.Effective,
	})
	if ref == nil {
		s.st.warnAll(resp.Warnings)
		return nil
	}
	if cancel := s.st.canceled(ctx); cancel != nil {
		return cancel
	}
	return ref
}

func (s *replaySession) readRequest(repo, pr string) core.ReadRequest {
	root := s.req.Root
	return core.ReadRequest{
		Runtime:  s.nestedRuntime(),
		Repo:     repo,
		Pr:       pr,
		Root:     &root,
		RepoRoot: s.st.root,
	}
}

func (s *replaySession) nestedRuntime() *core.Runtime {
	rt := &core.Runtime{Progress: replayProgress{st: s.st}}
	if s.st.rt == nil {
		return rt
	}
	rt.Env, rt.Now, rt.PackFS = s.st.rt.Env, s.st.rt.Now, s.st.rt.PackFS
	rt.Commander = rootedCommander{inner: s.st.rt.Commander, dir: s.st.root}
	return rt
}

type rootedCommander struct {
	inner core.Commander
	dir   string
}

func (c rootedCommander) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	if cmd.Dir == "" {
		out := *cmd
		out.Dir = c.dir
		cmd = &out
	}
	return c.inner.Run(ctx, cmd) //nolint:wrapcheck // the seam error passes through by design
}

func (c rootedCommander) SimulatesProcesses() bool { return !core.StartsHostProcesses(c.inner) }

func (c rootedCommander) LookPath(tool string) error {
	looker, ok := c.inner.(interface{ LookPath(tool string) error })
	if !ok {
		return &core.MissingToolError{Tool: tool}
	}
	return looker.LookPath(tool) //nolint:wrapcheck // the seam error passes through by design
}

type replayProgress struct{ st *state }

func (p replayProgress) Human(_ string) {}

func (p replayProgress) Warn(msg string) { p.st.warn(msg) }

func (p replayProgress) Diag(_ string) {}

func (st *state) warnAll(warnings []string) {
	for _, warning := range warnings {
		st.warn(warning)
	}
}

func (st *state) writeMarker(dir, run string, n int, c *Candidate, agent string) *core.RefusalError {
	doc := MarkerDoc{
		SchemaVersion: schemaVersion, Mode: modeReplay, Run: run, N: n, PR: c.PR,
		Head: c.Head, Base: c.Base, Agent: agent,
	}
	path := filepath.Join(dir, readcommon.BacktestMarkerFile)
	if err := atomic.WriteFile(path, []byte(jq.Pretty(doc))); err != nil {
		return st.refuse(codeBacktestFail, "cannot write "+display(st.root, path)+labelSep+err.Error())
	}
	return nil
}

func (st *state) writePR(run string, n int, doc *ReplayPRDoc) *core.RefusalError {
	dir := st.prDir(run, n)
	if err := storepath.MkdirAll(dir, dirPerm); err != nil {
		return st.refuse(codeBacktestFail, "cannot create "+display(st.root, dir)+labelSep+err.Error())
	}
	path := filepath.Join(dir, replayFile)
	if err := atomic.WriteFile(path, []byte(jq.Pretty(doc))); err != nil {
		return st.refuse(codeBacktestFail, "cannot write "+display(st.root, path)+labelSep+err.Error())
	}
	return nil
}

func (st *state) prDir(run string, n int) string {
	return filepath.Join(st.root, artifactDir, run, replayPRsDir, fmt.Sprintf("%0*d", replayPRWidth, n))
}

func (st *state) prPath(run string, n int) string {
	return filepath.Join(st.prDir(run, n), replayFile)
}

func (st *state) displayPR(run string, n int) string {
	return display(st.root, st.prPath(run, n))
}

func (st *state) displayRun(run string) string {
	return display(st.root, filepath.Join(st.root, artifactDir, run))
}

func (st *state) worktreeAdd(
	ctx context.Context, run string, n int, head string,
) (string, string, string, *core.RefusalError) {
	state := readcommon.StateDir(st.root)
	if err := storepath.MkdirAll(state, dirPerm); err != nil {
		return "", "", "", st.refuse(codeBacktestFail, "cannot create "+display(st.root, state)+labelSep+err.Error())
	}
	dir := filepath.ToSlash(filepath.Join(state, worktreePrefix+run+"-"+strconv.Itoa(n)))
	st.worktreeDrop(ctx, dir)
	detail, err := st.checkout(ctx, dir, head)
	if ctx.Err() != nil {
		st.worktreeDrop(ctx, dir)
		return "", "", "", st.refuse(codeCanceled, st.cancelText())
	}
	switch {
	case errors.Is(err, errGitMissing):
		return "", "", "", st.refuse(codeBacktestFail, "backtest replay needs git on PATH")
	case err != nil:
		detail = err.Error()
	}
	if detail == "" {
		return dir, "", "", nil
	}
	st.worktreeDrop(ctx, dir)
	return "", codeBacktestFail, "git " + gitWorktree + " " + gitWorktreeAdd + " failed for " + short(head) + labelSep + detail, nil
}

func (st *state) checkout(ctx context.Context, dir, head string) (string, error) {
	listing, exit, stderr, err := st.git(ctx, st.root, gitcmd.ListFilters...)
	switch {
	case err != nil:
		return "", err
	case exit != 0 && (exit != 1 || listing != ""):
		return "git config exited " + strconv.Itoa(exit) + labelSep + firstLine(stderr), nil
	}
	add := []string{gitWorktree, gitWorktreeAdd, flagDetach, dir, head}
	return st.gitDetail(ctx, slices.Concat(gitcmd.FilterOptions(listing), add)...)
}

func (st *state) worktreeRun(ctx context.Context, args ...string) (string, error) {
	return st.gitDetail(ctx, append([]string{gitWorktree}, args...)...)
}

func (st *state) gitDetail(ctx context.Context, args ...string) (string, error) {
	_, exit, stderr, err := st.git(ctx, st.root, args...)
	if err != nil {
		return "", err
	}
	if exit != 0 {
		return firstLine(stderr), nil
	}
	return "", nil
}

func (st *state) worktreeDetail(ctx context.Context, args ...string) string {
	detail, err := st.worktreeRun(ctx, args...)
	if err != nil {
		return err.Error()
	}
	return detail
}

func (st *state) worktreeDrop(ctx context.Context, dir string) {
	ctx = context.WithoutCancel(ctx)
	st.worktreeDetail(ctx, gitWorktreeRemove, flagForce, dir)
	_ = storepath.RemoveAll(dir)
	st.worktreeDetail(ctx, gitWorktreePrune)
}

func (st *state) worktreeRemove(ctx context.Context, dir string) {
	ctx = context.WithoutCancel(ctx)
	detail := st.worktreeDetail(ctx, gitWorktreeRemove, flagForce, dir)
	_ = storepath.RemoveAll(dir)
	pruned := st.worktreeDetail(ctx, gitWorktreePrune)
	if detail == "" && pruned == "" {
		return
	}
	st.warn(fmt.Sprintf("replay worktree %s was not removed cleanly (%s) — remove it with: git %s %s %s %s",
		display(st.root, dir), detail, gitWorktree, gitWorktreeRemove, flagForce, display(st.root, dir)))
}

func (st *state) humanReplay(data *ReplayData) {
	st.humanLine("stopped: " + data.StopReason)
	st.humanLine(replaySpend(&data.Budgets, len(data.PRs)))
	st.humanLine("not citable — SZZ-derived: a replay grades a blame-derived guess, not a verified defect")
}

func replayHeader(data *ReplayData) string {
	return fmt.Sprintf("backtest replay %s  (%s)", data.Run, replayPlan(data))
}

func replayPlan(data *ReplayData) string {
	budget := "no budget"
	if data.Budgets.BudgetUSD != nil {
		budget = fmt.Sprintf("budget "+priceFormat, *data.Budgets.BudgetUSD)
	}
	return fmt.Sprintf("agent %s, max %d reviews, %s, timeout %ds",
		data.Agent, data.Budgets.MaxReviews, budget, data.Budgets.TimeoutS)
}

func replayLine(p *ReplayPR) string {
	label := "—"
	if p.PR != nil {
		label = "#" + strconv.Itoa(*p.PR)
	}
	bundle := p.Bundle
	if bundle == "" {
		bundle = "—"
	}
	cost := "—"
	if p.CostUSD != nil {
		cost = fmt.Sprintf(priceFormat, *p.CostUSD)
		if p.atLeast {
			cost = "≥ " + cost
		}
	}
	return fmt.Sprintf("  %d  %s  %s  %s  %s", p.N, label, bundle, p.Status, cost)
}

func replaySpend(b *ReplayBudgets, total int) string {
	switch {
	case total == 0 && b.SpentUSD == nil:
		return "spend: $0.00 (no reviews)"
	case total == 0:
		return fmt.Sprintf("spend: "+priceFormat+" in earlier tries (no reviews)", *b.SpentUSD)
	case b.SpentUSD == nil:
		return "spend: unknown over " + reviewCount(total) + " (all unpriced)"
	}
	var lacks []string
	if b.Unpriced > 0 {
		lacks = append(lacks, strconv.Itoa(b.Unpriced)+" unpriced")
	}
	if b.incomplete > 0 {
		lacks = append(lacks, strconv.Itoa(b.incomplete)+" incomplete")
	}
	over := " over " + reviewCount(total)
	if len(lacks) == 0 {
		return fmt.Sprintf("spend: "+priceFormat, *b.SpentUSD) + over
	}
	return fmt.Sprintf("spend: ≥ "+priceFormat, *b.SpentUSD) + over + " (" + strings.Join(lacks, ", ") + ")"
}

func reviewCount(n int) string {
	if n == 1 {
		return "1 review"
	}
	return strconv.Itoa(n) + " reviews"
}

func optionalInt(v *int) any {
	if v == nil {
		return nil
	}
	return *v
}

func optionalFloat(v *float64) any {
	if v == nil {
		return nil
	}
	return *v
}
