package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/agentusage"
	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/mcpconfig"
	"github.com/stainless-code/verdict/internal/spend"
)

type meter struct { //nolint:govet // measured spend reads before the counters that qualify it
	priced     []agentusage.Measurement
	warned     map[string]bool
	mu         sync.Mutex
	unpriced   int
	notStarted int
	stopped    *core.RefusalError
	books      sync.Mutex
}

// holdBooks keeps two things apart: writing the receipt of a run while its
// agents work, and checking the evidence in the same folder. The file the
// receipt goes through is no change to the evidence.
func (m *meter) holdBooks() (release func()) {
	if m == nil {
		return func() {}
	}
	m.books.Lock()
	return m.books.Unlock
}

// stop keeps the first refusal of a further launch.
func (m *meter) stop(ref *core.RefusalError) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopped == nil {
		m.stopped = ref
	}
}

func (m *meter) stoppedBy() *core.RefusalError {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stopped
}

func (m *meter) add(measured agentusage.Measurement) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.priced = append(m.priced, measured)
}

// launched is true once an agent was started, whatever it said of its cost.
func (m *meter) launched() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.priced)+m.unpriced > 0
}

func (m *meter) miss() {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.unpriced++
}

func (m *meter) never() {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.notStarted++
}

func (m *meter) firstUnpriced(key string) bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.warned[key] {
		return false
	}
	if m.warned == nil {
		m.warned = map[string]bool{}
	}
	m.warned[key] = true
	return true
}

// metered is what one run's launches cost: usd is all of it, or the least it
// can be when some of them did not say.
type metered struct {
	usd      string
	pricedBy string
	partial  bool
}

func (m *meter) total() (metered, bool) {
	if m == nil {
		return metered{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.priced) == 0 {
		return metered{usd: "0", pricedBy: spend.PricedNotStarted}, m.notStarted > 0 && m.unpriced == 0
	}
	usd, pricedBy, ok := agentusage.Sum(m.priced)
	return metered{usd: usd, pricedBy: pricedBy, partial: m.unpriced > 0}, ok
}

// known is what the launches that said so cost together.
func (m *meter) known() *big.Rat {
	spent, _ := m.total()
	usd, ok := spend.ParseAmount(spent.usd)
	if !ok {
		return new(big.Rat)
	}
	return usd
}

// average is what one of them cost, 0 before the first.
func (m *meter) average() *big.Rat {
	m.mu.Lock()
	launches := int64(max(len(m.priced), 1))
	m.mu.Unlock()
	return new(big.Rat).Quo(m.known(), big.NewRat(launches, 1))
}

type usageGate struct {
	off atomic.Bool
}

func (st *state) measuring() bool {
	return st.req.MeasureSpend || st.req.SpendReceipt || st.req.MaxCostUSD != "" || st.twoFinders
}

func (st *state) usageArgs(def *agentcatalog.Launch) []string {
	if !st.measuring() || def.Usage == nil || len(def.Usage.Args) == 0 {
		return nil
	}
	if st.usage != nil && st.usage.off.Load() {
		return nil
	}
	if st.ownFormat(def) {
		return nil
	}
	return slices.Clone(def.Usage.Args)
}

// ownFormat is true where the operator chose the agent's output format, which
// leaves verdict without the result it would read.
func (st *state) ownFormat(def *agentcatalog.Launch) bool {
	if def.Usage == nil || len(def.Usage.Args) == 0 {
		return false
	}
	flag := usageFlag(def.Usage.Args)
	return slices.ContainsFunc(st.req.PassThrough, func(arg string) bool {
		name, _, _ := strings.Cut(arg, "=")
		return name == flag
	})
}

func usageFlag(args []string) string {
	name, _, _ := strings.Cut(args[0], "=")
	return name
}

func (a *launchArgs) fixed() []string {
	return slices.Concat(a.usage, a.costArgs(), a.restriction, a.def.Shell.AgentArgs(), a.review, a.grant)
}

func (st *state) spawnAgent(ctx context.Context, args *launchArgs, prompt string) (spawned, error) {
	out, err := st.spawnTapped(ctx, args, prompt)
	if err != nil || !usageRejected(args, out) {
		return out, err
	}
	if st.req.MaxCostUSD != "" {
		// Nobody could say what a second start costs, so it is not made.
		st.meter.stop(st.refuse(codeBudgetUnpriceable, st.unholdable(args.def.Name+" rejected "+usageFlag(args.usage)+
			", which tells verdict what it costs", "it is not started again without it")))
		return out, nil
	}
	if !st.unlimited {
		st.warn(args.def.Name + " rejected " + usageFlag(args.usage) + ": this run continues without measuring its spend")
	}
	if st.usage != nil {
		st.usage.off.Store(true)
	}
	if st.req.OnUsageRejected != nil {
		st.req.OnUsageRejected()
	}
	args.usage = nil
	args.argv = argvFor(&args.def, args.model(), args.fixed(), st.req.PassThrough, prompt)
	return st.spawnTapped(ctx, args, prompt)
}

type spawned struct {
	res *core.Result
	tap *agentusage.Tap
}

func (st *state) spawnTapped(ctx context.Context, args *launchArgs, prompt string) (spawned, error) {
	argv := argvFor(&args.def, args.model(), args.fixed(), st.req.PassThrough, prompt)
	var tap *agentusage.Tap
	if len(args.usage) > 0 {
		tap = agentusage.NewTap(args.def.Usage.Format)
		tap.Prices(st.prices)
	}
	res, err := st.spawnLaunch(ctx, args, argv, tap)
	args.ran = args.ran || !neverStarted(res, err)
	if res != nil && ownExit(res) {
		st.warn(args.def.Name + " left processes running when it exited; verdict ended them and judges what " +
			args.def.Name + " wrote until then")
	}
	if res != nil && tap != nil && !res.StdoutTapped {
		tap = untapped(tap, res)
	}
	if err != nil {
		res = nil
	}
	return spawned{res: res, tap: tap}, err
}

func (s spawned) streamFailure() (reason, detail string, failed bool) {
	if s.res == nil || s.res.TimedOut || s.res.ExitCode != 0 {
		return "", "", false
	}
	return agentusage.Failure(s.tap)
}

// ownExit takes back the timeout of a program that exited by itself and only
// left processes behind, which are ended by now. Its exit code is its own, so
// that and what it wrote decide. One that may still run keeps the timeout: it
// could go on writing.
func ownExit(res *core.Result) bool {
	if !res.Decoy || res.Unended {
		return false
	}
	res.TimedOut = false
	return true
}

func (st *state) spawnLaunch(ctx context.Context, args *launchArgs, argv []string, tap *agentusage.Tap) (*core.Result, error) {
	if args.target.output == "" {
		return st.spawn(ctx, argv, args.timeout, tap, st.workDir(), st.childEnv())
	}
	return st.spawnReview(ctx, args, argv, tap)
}

func untapped(tap *agentusage.Tap, res *core.Result) *agentusage.Tap {
	if res.StdoutTruncated {
		tap.Lose()
		return tap
	}
	tap.Feed([]byte(res.Stdout))
	return tap
}

var usageRejectionPhrases = []string{
	"unknown option", "unknown flag", "unknown argument", "unexpected argument",
	"unrecognized option", "unrecognized argument", "invalid option", "no such option",
}

// usageRejected is true when the program refused verdict's option for its
// machine format, which costs nothing. A program that wrote anything in that
// format took the option: it was paid, and what its answer mentions is no
// refusal.
func usageRejected(args *launchArgs, out spawned) bool {
	res := out.res
	if len(args.usage) == 0 || res == nil || res.ExitCode == 0 || res.TimedOut || out.tap == nil || out.tap.Spoke() {
		return false
	}
	text := strings.ToLower(res.Stdout + res.Stderr)
	return strings.Contains(text, strings.ToLower(usageFlag(args.usage))) &&
		slices.ContainsFunc(usageRejectionPhrases, func(phrase string) bool { return strings.Contains(text, phrase) })
}

func (st *state) recordSpend(args *launchArgs, attempt int, out spawned, err error) (agentusage.Measurement, bool) {
	if !st.measuring() {
		return agentusage.Measurement{}, false
	}
	if neverStarted(out.res, err) {
		st.meter.never()
		st.reportSpend(attempt, "0", spend.PricedNotStarted)
		return agentusage.Measurement{USD: "0", PricedBy: spend.PricedNotStarted}, true
	}
	if out.tap == nil {
		st.meter.miss()
		return agentusage.Measurement{}, false
	}
	model, priceable := st.spawnModel(&args.def, args.model())
	if !priceable {
		model = ""
	}
	measured, ok := agentusage.Measure(out.tap, model)
	if !ok {
		st.warnUnpriced(&args.def, model)
		st.meter.miss()
		return agentusage.Measurement{}, false
	}
	st.meter.add(measured)
	st.reportSpend(attempt, measured.USD, measured.PricedBy)
	return measured, true
}

func (st *state) warnUnpriced(def *agentcatalog.Launch, model string) {
	if st.unlimited || def.Usage == nil || !st.meter.firstUnpriced(def.Name+"\x00"+model) {
		return
	}
	switch def.Usage.Format {
	case agentcatalog.UsageCodexJSONL:
		if model == "" {
			st.warn(def.Name + " reported token usage for a model it does not name, so its spend is unpriced — " +
				"name the model (`-- -m <model>`) and price it in your settings: " +
				fmt.Sprintf(priceFixTemplate, "<model>"))
			return
		}
		st.warn(core.Msgf("%s on %s reported token usage, so its spend is unpriced — price %s in your settings: %s",
			def.Name, model, model, fmt.Sprintf(priceFixTemplate, model)))
	case agentcatalog.UsagePiJSON:
		st.warn(def.Name + " reported no usable cost for its run (a call at zero cost is an unknown price, " +
			"not a free one), so its spend is unpriced")
	}
}

func (st *state) reportSpend(attempt int, usd, pricedBy string) {
	if st.req.OnSpend != nil {
		st.req.OnSpend(attempt, usd, pricedBy)
	}
}

func neverStarted(res *core.Result, err error) bool {
	if res != nil || err == nil {
		return false
	}
	var start *core.StartError
	return errors.As(err, &start)
}

func (st *state) agentText(out spawned) string {
	if out.res == nil {
		return ""
	}
	if out.tap == nil {
		return out.res.Stdout
	}
	if text, ok := agentusage.Text(out.tap); ok {
		return text
	}
	return out.res.Stdout
}

func (st *state) spawnModel(def *agentcatalog.Launch, stage string) (string, bool) {
	return spawnModel(st.req.Env, def, stage, st.req.PassThrough)
}

func spawnModel(env map[string]string, def *agentcatalog.Launch, stage string, passthrough []string) (string, bool) {
	if stage != "" {
		return stage, true
	}
	args := append(slices.Clone(def.Args), passthrough...)
	if def.Usage != nil && def.Usage.Format == agentcatalog.UsageCodexJSONL {
		return agentusage.CodexModel(mcpconfig.CodexHome(env), args)
	}
	return modelArg(args), true
}

// SpawnModel is the model a launch of the request's agent runs, empty for
// the agent's default.
func SpawnModel(req *core.RunRequest, agents []config.PersonalAgent) string {
	st := &state{req: req, defs: agents}
	def, ok := st.lookupAgent(req.Agent)
	if !ok {
		return ""
	}
	model, _ := spawnModel(req.Env, &def, "", req.PassThrough)
	return model
}

func modelArg(args []string) string {
	for i, arg := range args {
		if value, ok := modelValue(args, i, arg); ok {
			return value
		}
	}
	return ""
}

func modelValue(args []string, i int, arg string) (string, bool) {
	name, value, inline := strings.Cut(arg, "=")
	switch {
	case name != modelFlag && name != "-m":
		return "", false
	case inline:
		return value, true
	case i+1 < len(args):
		return args[i+1], true
	}
	return "", false
}

// settleOneFinder leaves the receipt two finders share to the coordinator: each
// of them ends here too, and the first does not know what the second costs.
func (st *state) settleOneFinder(ctx context.Context, dir string) {
	if !st.twoFinders {
		st.settleExecution(context.WithoutCancel(ctx), dir)
	}
}

func (st *state) settleExecution(ctx context.Context, dir string) {
	if st.receiptID == "" {
		return
	}
	cost, ok := st.meter.total()
	if !ok {
		return
	}
	ref := st.updateLedger(ctx, dir, func(ledger []any) []any {
		for _, row := range ledger {
			settleRow(row, st.receiptID, cost)
		}
		return ledger
	})
	if ref != nil && !st.unlimited {
		st.warn("could not settle the measured spend on the spend receipt: " + ref.Message)
	}
}

func settleRow(row any, receiptID string, cost metered) {
	obj, ok := row.(*jq.Obj)
	if !ok {
		return
	}
	if id, _ := obj.Get("invocation_id"); id != receiptID {
		return
	}
	if cost.partial {
		obj.Set(spend.FieldMeasuredAtLeast, json.Number(cost.usd))
		return
	}
	obj.Delete(spend.FieldMeasuredAtLeast)
	obj.Set("projected_usd", json.Number(cost.usd))
	obj.Set("priced_by", cost.pricedBy)
}
