package run

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/monthspend"
	panelcore "github.com/stainless-code/verdict/internal/core/panel"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/spend"
	"github.com/stainless-code/verdict/internal/storelock"
)

const (
	maxSpendReceiptBytes = 1 << 20
	spendReceiptMode     = 0o600
)

func (st *state) authorizeSpend(ctx context.Context, dir string, rounds int) *core.RefusalError {
	if st.drainDigest != "" && !st.req.SpendReceipt {
		return nil
	}
	captured, ref := st.spendCapture(dir)
	if ref != nil {
		return ref
	}
	switch {
	case captured != nil && captured.Execution != nil && (st.twoFinders || !st.req.SpendReceipt):
		return st.authorizeSpendPlan(ctx, dir, captured, rounds)
	case st.req.SpendPlan != nil:
		return st.refuse(codeBadFlags, "a spend plan needs an execution that the fetch captured")
	case !st.req.SpendReceipt:
		return nil
	}
	return st.authorizeOneFinder(ctx, dir, captured, rounds)
}

// spendCapture is what the fetch captured, nil when there is none to go by.
func (st *state) spendCapture(dir string) (*config.RunState, *core.RefusalError) {
	captured, _, err := config.ReadRunState(dir)
	if err != nil {
		return nil, st.unreadableSpendCapture(dir, err)
	}
	return captured, nil
}

// authorizeOneFinder holds a run with one finder to the limits a run with two
// is held to. Nothing says beforehand what it will cost, so its projection is
// unknown.
func (st *state) authorizeOneFinder(ctx context.Context, dir string, captured *config.RunState, rounds int) *core.RefusalError {
	named := config.RunState{}
	if captured != nil {
		named = *captured
	}
	named.Execution = &core.ExecutionReference{ID: "run-" + receiptNonce()}
	if policy := st.spendPolicy(&named); policy == (spend.Policy{}) {
		st.recordWithoutLimit(ctx, dir, named.Execution.ID, rounds)
		return nil
	}
	return st.authorizeProjection(ctx, dir, &named, rounds, []spend.Phase{}, spend.Projection{Unknown: []string{}})
}

// recordWithoutLimit writes the receipt of a run that no limit holds. Nothing
// depends on it, so a ledger that cannot take it neither stops the run nor is
// worth a word, and neither is a cost that nobody reports.
func (st *state) recordWithoutLimit(ctx context.Context, dir, execution string, rounds int) {
	st.unlimited = true
	unknown := spend.Projection{Unknown: []string{}}
	if ref := st.spendReceipt(ctx, dir, execution, rounds, []spend.Phase{}, unknown, spend.Policy{}); ref != nil {
		st.receiptID = ""
	}
}

func captureRefusal(err error) *core.RefusalError {
	if ref := config.RefusalOf(err); ref != nil && ref.Code == config.CodeBundleOutdated {
		return ref
	}
	return &core.RefusalError{Code: codeRecordFailed, Message: core.Msgf("%v", err)}
}

func (st *state) unreadableSpendCapture(dir string, err error) *core.RefusalError {
	ref := captureRefusal(err)
	if ref.Code == config.CodeBundleOutdated || st.req.SpendPlan != nil || panelcore.CheckExecution(dir, nil).Active {
		return ref
	}
	return nil
}

func (st *state) authorizeSpendPlan(ctx context.Context, dir string, captured *config.RunState, rounds int) *core.RefusalError {
	phases, code := spend.CompletePlan(captured.Execution.ID, rounds, st.req.SpendPlan)
	if code != "" {
		return st.refuse(codeBadFlags, "spend plan has invalid or repeated launch attribution")
	}
	projection, code := spend.Project(captured.Execution.ID, phases)
	if code != "" {
		return st.refuse(codeBadFlags, "spend plan cannot be projected")
	}
	return st.authorizeProjection(ctx, dir, captured, rounds, phases, projection)
}

func (st *state) authorizeProjection(ctx context.Context, dir string, captured *config.RunState, rounds int,
	phases []spend.Phase, projection spend.Projection,
) *core.RefusalError {
	policy := st.spendPolicy(captured)
	if !spend.ValidLimit(policy.Budget) || !spend.ValidLimit(policy.Personal) || !spend.ValidLimit(policy.MonthlyCap) {
		return st.refuse(codeBadFlags, "spend guards must be finite nonnegative USD amounts")
	}
	if ref := st.refuseUnpriceable(policy.MonthlyCap, policy.RequireKnown); ref != nil {
		return ref
	}
	record := func() *core.RefusalError {
		return st.checkAndRecord(ctx, dir, captured.Execution.ID, rounds, phases, projection, policy)
	}
	if policy.MonthlyCap == "" {
		return record()
	}
	st.receiptID = st.newReceiptID(captured.Execution.ID)
	return st.withinMonth(ctx, policy, &monthHold{receiptIDPrefix + st.receiptID, projection, rounds}, func() *core.RefusalError {
		st.warnUncounted(policy.MonthlyCap)
		st.warnMonthlyInCI(policy.MonthlyCap)
		st.warnMonthlyAlone(policy.MonthlyCap)
		return record()
	})
}

func (st *state) checkAndRecord(ctx context.Context, dir, execution string, rounds int,
	phases []spend.Phase, projection spend.Projection, policy spend.Policy,
) *core.RefusalError {
	authorization := spend.Authorize(projection, policy, st.req.ConsentOverBudget)
	if authorization.Code == "unsupported-cap" {
		return st.refuse(authorization.Code, "hard billing caps are unsupported — remove spend.enforce_cap")
	}
	if authorization.Code != "" {
		return st.refuse(authorization.Code, st.whyNotAuthorized(authorization.Code, projection, policy))
	}
	return st.spendReceipt(ctx, dir, execution, rounds, phases, projection, policy)
}

// acquireMonthlyLock keeps every other run of this user away from the sums,
// whatever repository it reviews. Without a home folder it is one for this
// checkout, like the sums.
func (st *state) acquireMonthlyLock(ctx context.Context) (func(), error) {
	store := filepath.Join(readcommon.StateDir(st.req.RepoRootPath()), "monthly-spend")
	if base := monthspend.Base(st.req.Runtime); base != "" {
		store = filepath.Join(filepath.Dir(spend.MonthFile(base, "")), "month")
	}
	return spend.LockMonth(ctx, store) //nolint:wrapcheck // the error names the folder and its remedy
}

// authorizeMonthlyCap holds a run against both monthly limits; the first one it
// would cross refuses.
func (st *state) authorizeMonthlyCap(ctx context.Context, projection spend.Projection, policy spend.Policy) *core.RefusalError {
	if policy.MonthlyCap == "" {
		return nil
	}
	if !spend.ValidLimit(policy.MonthlyCap) {
		return st.refuse(codeBadFlags, "monthly spend ceiling must be a finite nonnegative USD amount")
	}
	sums, ref := st.monthSoFar(ctx)
	if ref != nil {
		return ref
	}
	for _, limit := range sums.limits(policy) {
		if ref := st.checkMonthly(projection, policy, limit); ref != nil {
			return ref
		}
	}
	return nil
}

func (st *state) checkMonthly(projection spend.Projection, policy spend.Policy, limit *monthlyLimit) *core.RefusalError {
	projected := projectedString(projection)
	projUnknown := projectionUnknown(projection, projected)
	combined := sumExact(limit.spent.KnownUSD, projected)
	if refusal := st.checkMonthlyUnknown(policy, limit.spent.UnknownCount > 0, projUnknown); refusal != nil {
		// One consent lifts both limits, so it hears of both.
		if spend.Exceeds(combined, limit.usd) {
			refusal.Message = core.Msgf("%s; and the %s", refusal.Message, st.monthlyExceedsMessage(limit, projected, combined))
		}
		return refusal
	}
	return st.checkMonthlyExceeds(limit, projected, combined, projUnknown)
}

const notKnownYet = "what this review will cost is not known yet"

func projectionUnknown(projection spend.Projection, projected string) bool {
	return len(projection.Unknown) > 0 || projected == ""
}

func (st *state) checkMonthlyUnknown(policy spend.Policy, mtdUnknown, projUnknown bool) *core.RefusalError {
	if !policy.RequireKnown {
		return nil
	}
	if !mtdUnknown && !projUnknown {
		return nil
	}
	if st.req.ConsentOverBudget {
		return nil
	}
	culprit := notKnownYet
	if mtdUnknown && projUnknown {
		culprit = "month-to-date has unknown-cost receipts, and " + notKnownYet
	} else if mtdUnknown {
		culprit = "month-to-date has unknown-cost receipts"
	}
	msg := "monthly spend unknown — " + culprit +
		", and your settings require it to be known: " + st.turnOffKnown()
	return st.refuse(codeBudgetUnknown, msg)
}

func (st *state) checkMonthlyExceeds(limit *monthlyLimit, projected, combined string, projUnknown bool) *core.RefusalError {
	if combined != "" && spend.Exceeds(combined, limit.usd) && !st.req.ConsentOverBudget {
		return st.refuse(codeSpendCapped, st.monthlyExceedsMessage(limit, projected, combined))
	}
	if limit.spent.UnknownCount > 0 || projUnknown {
		st.warnMonthlyUnknown(limit.spent, projUnknown)
	}
	return nil
}

func (st *state) monthlyExceedsMessage(limit *monthlyLimit, projected, combined string) string {
	if projected == "" {
		return "monthly spend ceiling $" + limit.usd + " exceeded in " + limit.scope + " — month-to-date " +
			"$" + spend.DisplayBreach(displayOrZeroExact(limit.spent.KnownUSD), limit.usd) +
			" exceeds it alone, and " + notKnownYet + limit.holds() + " — " +
			st.consentOr(st.howToRaise(limit))
	}
	return "monthly spend ceiling $" + limit.usd + " exceeded in " + limit.scope + " — month-to-date " +
		"$" + displayOrZero(limit.spent.KnownUSD) + " plus projected $" + displayOrZero(projected) +
		" = $" + spend.DisplayBreach(combined, limit.usd) + limit.holds() + " — " + st.consentOr(st.howToRaise(limit))
}

func (st *state) consentOr(remedy string) string {
	if st.req.SpendMeans.NoConsent {
		return remedy
	}
	return "pass run --consent-over-budget for this invocation or " + remedy
}

// turnOffKnown names the setting that asks for a known estimate, and its file.
func (st *state) turnOffKnown() string {
	return config.KnownEstimateSetting(st.req.Env) + " — " + st.consentOr("turn it off there"+st.andAgain())
}

// whyNotAuthorized is about the limits of one review, by the setting that
// holds.
func (st *state) whyNotAuthorized(code string, projection spend.Projection, policy spend.Policy) string {
	projected := "this review will likely cost $" + displayOrZero(projectedString(projection)) + ", more than "
	switch code {
	case codeSpendCapped:
		return projected + "your limit of $" + policy.Personal + " for one review, spend.budget_usd in the operator settings — " +
			st.consentOr("raise it there"+st.andAgain())
	case codeBudgetUnknown:
		return notKnownYet + ", and your settings require that: " + st.turnOffKnown()
	}
	return projected + "the budget of $" + policy.Budget + ", from REVIEW_BUDGET_USD or the budget_usd default — " +
		st.consentOr("raise it there"+st.andAgain())
}

func (st *state) andAgain() string {
	if st.req.SpendMeans.FetchesItself {
		return " and start again"
	}
	return " and fetch again"
}

// What raising a limit needs: run reads what the fetch captured, and the fetch
// reads the repository's settings from the commit the review starts at.
const (
	raiseOwn        = "raise your own limit, spend.monthly_budget_usd in the operator settings,"
	raiseRepository = "raise the repository's limit, defaults.monthly_budget_usd in .verdict/config.json: get the change onto the " +
		"base branch,"
	nextMonth = "this review starts at an old commit and keeps the limit of its .verdict/config.json, which cannot be raised " +
		"any more: start again next month (UTC)"
)

func (st *state) howToRaise(limit *monthlyLimit) string {
	switch {
	case limit.raise == raiseRepository && st.req.SpendMeans.OldCommits:
		return nextMonth
	case limit.raise == raiseRepository:
		return raiseRepository + strings.Replace(st.andAgain(), "and", "then", 1)
	case st.req.SpendMeans.FetchesItself:
		return raiseOwn + st.andAgain()
	}
	return raiseOwn + st.andAgain() + ": a review keeps the limits of its fetch"
}

func projectedString(p spend.Projection) string {
	if p.Total != nil {
		return strconv.FormatFloat(*p.Total, 'f', -1, floatBitSize)
	}
	if p.KnownSubtotal != nil {
		return strconv.FormatFloat(*p.KnownSubtotal, 'f', -1, floatBitSize)
	}
	return ""
}

func sumExact(a, b string) string {
	if a == "" && b == "" {
		return ""
	}
	if a == "" {
		a = "0"
	}
	if b == "" {
		b = "0"
	}
	sumRat, okA := new(big.Rat).SetString(a)
	sumRatB, okB := new(big.Rat).SetString(b)
	if !okA || !okB {
		return ""
	}
	sumRat.Add(sumRat, sumRatB)
	return spend.FormatRat(sumRat)
}

func displayOrZeroExact(s string) string {
	if s == "" {
		return "0"
	}
	return s
}

func displayOrZero(s string) string {
	return spend.DisplayUSD(displayOrZeroExact(s))
}

func (st *state) warnMonthlyUnknown(mtd spend.MTD, projectionUnknown bool) {
	tail := " — enforced against known spend only ($" + displayOrZero(mtd.KnownUSD) + ")"
	if mtd.UnknownCount > 0 {
		msg := "monthly spend has " + strconv.Itoa(mtd.UnknownCount) + " unknown-cost receipt(s) in " + mtd.Month
		if projectionUnknown {
			msg += ", and " + notKnownYet
		}
		st.warn(msg + tail)
		return
	}
	st.warn("monthly spend: " + notKnownYet + tail)
}

func (st *state) spendPolicy(captured *config.RunState) spend.Policy {
	policy := capturedSpendPolicy(captured)
	if st.req.SpendPolicy != nil {
		current := *st.req.SpendPolicy
		current.Budget = policy.Budget
		if captured.Resolved != nil {
			current.MonthlyCap = policy.MonthlyCap
			current.Monthly = policy.Monthly
		}
		policy = current
	}
	if value := st.req.Env["REVIEW_BUDGET_USD"]; value != "" {
		policy.Budget = value
	}
	return policy
}

func capturedSpendPolicy(captured *config.RunState) spend.Policy {
	policy := spend.Policy{}
	if captured.Resolved == nil {
		return policy
	}
	settings := captured.Resolved
	policy.RequireKnown = settings.Spend.RequireKnownEstimate
	policy.EnforceCap = settings.Spend.EnforceCap
	if settings.Spend.PersonalLimit != nil {
		policy.Personal = formatUSD(*settings.Spend.PersonalLimit)
	}
	policy.Budget = resolvedBudget(settings)
	policy.MonthlyCap = monthlyCapString(settings)
	limits := spend.MonthlyLimits{Yours: usdOf(settings.Spend.MonthlyPersonalCap), Repository: usdOf(settings.Spend.MonthlyRepoCap)}
	if limits != (spend.MonthlyLimits{}) {
		policy.Monthly = &limits
	}
	return policy
}

func usdOf(limit *float64) string {
	if limit == nil {
		return ""
	}
	return formatUSD(*limit)
}

func monthlyCapString(settings *config.Resolved) string {
	if settings.Spend.MonthlyBudgetUSD == nil {
		return ""
	}
	if repo := settings.Spend.MonthlyRepoCap; repo != nil && *repo == *settings.Spend.MonthlyBudgetUSD {
		if display := settings.Defaults.Values.MonthlyDisplay; display != "" {
			return display
		}
	}
	return formatUSD(*settings.Spend.MonthlyBudgetUSD)
}

func resolvedBudget(settings *config.Resolved) string {
	if settings.Defaults.Values.BudgetUSD == nil {
		return ""
	}
	if settings.Defaults.Values.BudgetDisplay != "" {
		return settings.Defaults.Values.BudgetDisplay
	}
	return formatUSD(*settings.Defaults.Values.BudgetUSD)
}

func (st *state) spendReceipt(ctx context.Context, dir, execution string, rounds int, phases []spend.Phase,
	projection spend.Projection, policy spend.Policy,
) *core.RefusalError {
	topology := jq.NewObj("execution_id", execution, "finders", st.finders(), "rounds", rounds, "recipe", st.req.Recipe, "phases", phases)
	st.receiptID = cmp.Or(st.receiptID, st.newReceiptID(execution))
	st.started = st.now()
	record := jq.NewObj("at", core.NowUTC(st.started), "execution_id", execution, "scope", spend.ScopeInvocation,
		"invocation_id", st.receiptID,
		"projection_sha256", shaHex([]byte(topology.MarshalCompact())), "topology", topology,
		"projected_usd", projection.Total, "projection", projection, "budget_usd", budgetNumber(policy.Budget),
		"personal_limit_usd", budgetNumber(policy.Personal), "require_known_estimate", policy.RequireKnown,
		"budget_src", st.budgetSource())
	if st.req.ConsentOverBudget {
		record.Set("consent", "--consent-over-budget")
	}
	return st.updateLedger(ctx, dir, func(ledger []any) []any { return append(ledger, record) })
}

func (st *state) newReceiptID(execution string) string {
	return execution + "@" + st.now().UTC().Format(time.RFC3339Nano) + "-" + receiptNonce()
}

func (st *state) finders() int {
	if st.twoFinders {
		return finderCount
	}
	return 1
}

// warnUncounted says before the agent starts that a monthly limit will not see
// this run, because nothing reads what it costs.
func (st *state) warnUncounted(monthlyCap string) {
	def, ok := st.lookupAgent(st.req.Agent)
	if monthlyCap == "" || !ok {
		return
	}
	if why := unpriceable(st.req.Env, &def, st.req.PassThrough, st.prices); why != "" {
		st.warn("this run will not count toward your monthly limit of $" + monthlyCap + ": " + why)
	}
}

func (st *state) warnMonthlyAlone(monthlyCap string) {
	if monthlyCap != "" && monthspend.Base(st.req.Runtime) == "" {
		st.warn("this user has no home folder to keep a month's costs in, so your monthly limit of $" + monthlyCap +
			" counts only what this checkout has recorded")
	}
}

// warnMonthlyInCI says what a monthly limit is worth on a runner that starts
// without the costs of the jobs before it.
func (st *state) warnMonthlyInCI(monthlyCap string) {
	if ci := st.req.Env["CI"]; monthlyCap == "" || ci == "" || ci == "false" {
		return
	}
	st.warn("your monthly limit of $" + monthlyCap + " counts only what this runner has recorded, and a CI job usually starts " +
		"with nothing: it cannot hold over several jobs. Limit one run with " + flagMaxCost + ", and set a monthly limit on " +
		"the key at your provider: " + core.CICostURL)
}

// receiptNonce draws from crypto/rand, whose Read never fails.
func receiptNonce() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (st *state) updateLedger(ctx context.Context, dir string, change func([]any) []any) *core.RefusalError {
	path := filepath.Join(dir, spend.LedgerFile)
	unlock, err := storelock.AcquireContext(ctx, path, storelock.DefaultWait)
	if err != nil {
		return st.refuse(codeRecordFailed, fmt.Sprintf("cannot lock spend receipts: %v", err))
	}
	defer unlock()
	ledger, err := spend.ReadLedger(dir)
	if err != nil {
		return readcommon.SpendUnreadable(err)
	}
	if ledger == nil {
		ledger = []any{}
	}
	ledger = change(ledger)
	raw := []byte(jq.PrettyOrdered(ledger) + "\n")
	if len(raw) > maxSpendReceiptBytes {
		return st.refuse(codeRecordFailed, "budget.json receipt ledger is full; re-fetch into a fresh bundle")
	}
	if err := spend.CheckLedger(raw, 0); err != nil {
		return st.refuse(codeRecordFailed, err.Error())
	}
	if err := atomic.WriteFileMode(path, raw, spendReceiptMode); err != nil {
		return st.refuse(codeRecordFailed, fmt.Sprintf("cannot record spend authorization: %v", err))
	}
	return nil
}

func budgetNumber(value string) any {
	if _, err := strconv.ParseFloat(value, floatBitSize); err != nil {
		return nil
	}
	return json.Number(value)
}

func (st *state) budgetSource() string {
	if st.req.Env["REVIEW_BUDGET_USD"] != "" {
		return "REVIEW_BUDGET_USD"
	}
	return "captured run policy"
}
