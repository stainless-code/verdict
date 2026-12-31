// Package run launches the operator's own agent against an existing bundle.
//
// Each finder and cross batch uses a fresh process so independent reviews
// cannot share session state. The launcher never posts.
package run

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/agentusage"
	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/contenttree"
	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/core/monthspend"
	"github.com/stainless-code/verdict/internal/core/recipe"
	recordcore "github.com/stainless-code/verdict/internal/core/record"
	"github.com/stainless-code/verdict/internal/core/repair"
	verifycore "github.com/stainless-code/verdict/internal/core/verify"
	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/storepath"
	"github.com/stainless-code/verdict/internal/untrusted"
)

const (
	// DefaultTimeoutS is the launcher's watchdog budget for a caller that names
	// none.
	DefaultTimeoutS      = "300"
	codeAgentMissing     = "agent-missing"
	codeAgentMismatch    = "agent-mismatch"
	codeAgentRunsCode    = "agent-runs-code"
	codeAgentHasShell    = "agent-has-shell"
	codeAgentSpawnFailed = "agent-spawn-failed"
	codeAgentTimeout     = "agent-timeout"
	codeAgentFailed      = "agent-failed"
	codeNoArtifact       = "no-review-artifact"
	codeStaleArtifact    = "stale-review-artifact"
	codeSpendCapped      = "spend-capped"
	codeBudgetUnknown    = "budget-unknown"
	codeUnknownAgent     = "unknown-agent"
	codeRecordFailed     = "agent-record-failed"
	codeSeedPathUnsafe   = "seed-path-unsafe"
	codeBadSettings      = "bad-settings"
)

const (
	probeTimeout = 5 * time.Second
	// kilo reads its settings and opens its database before it lists its agents.
	agentListTimeout = 20 * time.Second
	probeOutputCap   = 64 * 1024
)

const (
	codeCanceled      = "canceled"
	codeMissingBundle = "missing-bundle"
	codeBadFlags      = "bad-flags"
	codeBadTimeout    = "bad-timeout"
)

const (
	reviewFile   = "review.json"
	drainFile    = "drain.replies.json"
	msgCanceled  = "canceled before run completed"
	runStateFile = "run.json"
	floatBitSize = 64
)

// Run launches the selected finder topology against captured bundle evidence.
func Run(ctx context.Context, req *core.RunRequest) (resp *core.RunResponse, ref *core.RefusalError) {
	return WithAgents(ctx, req, nil)
}

// WithAgents adds the operator-defined rows read from the prefs file to the
// shipped table for one invocation. Definitions are values: the caller owns
// the slice, and the service never mutates it.
func WithAgents(
	ctx context.Context, req *core.RunRequest, agents []config.PersonalAgent,
) (resp *core.RunResponse, ref *core.RefusalError) {
	if ref := checkAgents(agents); ref != nil {
		return nil, ref
	}
	st := &state{req: req, warnings: append([]string{}, req.Warnings...), defs: agents}
	return execute(ctx, st)
}

func checkAgents(agents []config.PersonalAgent) *core.RefusalError {
	seen := make(map[string]bool, len(agents))
	for i := range agents {
		def := &agents[i]
		path := "$.agents." + def.Name
		if _, ok := lookupAgent(def.Name); ok {
			return &core.RefusalError{
				Code:    codeBadSettings,
				Message: core.Msgf("%s: collides with a built-in agent; pick another name", path),
			}
		}
		if seen[def.Name] {
			return &core.RefusalError{
				Code:    codeBadSettings,
				Message: core.Msgf("%s: defined twice; use one agent per name", path),
			}
		}
		seen[def.Name] = true
	}
	return nil
}

func execute(ctx context.Context, st *state) (resp *core.RunResponse, ref *core.RefusalError) {
	defer func() {
		ref = st.limitFirst(ref)
		st.sayCost(ref)
		st.keepMonth(context.WithoutCancel(ctx))
		st.carry(resp, ref)
	}()
	st.meter = &meter{}
	st.usage = &usageGate{}
	st.prices = admittedPrices(st.req)
	if err := ctx.Err(); err != nil {
		return nil, st.refuse(codeCanceled, msgCanceled)
	}
	dir, ref := st.launchBundle()
	if ref != nil {
		return nil, ref
	}
	st.folder = dir
	if resp, ref := st.reviewOfNothing(dir); resp != nil || ref != nil {
		return resp, ref
	}
	return st.launchAgent(ctx, dir)
}

func (st *state) launchAgent(ctx context.Context, dir string) (*core.RunResponse, *core.RefusalError) {
	def, ref := st.agent()
	if ref != nil {
		return nil, ref
	}
	if ref := st.settleRow(&def); ref != nil {
		return nil, ref
	}
	if ref := st.settleCostLimit(&def); ref != nil {
		return nil, ref
	}
	timeout, ref := st.timeout()
	if ref != nil {
		return nil, ref
	}
	rounds, ref := st.rounds()
	if ref != nil {
		return nil, ref
	}
	st.ws = st.newWorkspace(timeout, rounds)
	defer st.closeWorkspace(ctx)
	args, ref := st.argsFor(&def, dir, timeout)
	if ref != nil {
		return nil, ref
	}
	return st.launchBoxed(ctx, args, rounds)
}

func (st *state) launchBoxed(ctx context.Context, args *launchArgs, rounds int) (*core.RunResponse, *core.RefusalError) {
	if ref := st.settleBox(ctx, &args.def); ref != nil {
		return nil, ref
	}
	resp, ref := st.launchSelected(ctx, args, rounds)
	st.box.annotate(resp, st.req.Print)
	return resp, ref
}

func (st *state) argsFor(def *agentcatalog.Launch, dir string, timeout int) (*launchArgs, *core.RefusalError) {
	return st.argsForTarget(def, timeout, launchTarget{
		evidence: dir, output: dir,
		artifact: st.artifactName(), checker: repair.Check,
	})
}

func (st *state) argsForTarget(def *agentcatalog.Launch, timeout int, target launchTarget) (*launchArgs, *core.RefusalError) {
	dir := target.evidence
	plan, ref := st.pipeline(dir)
	if ref != nil {
		return nil, ref
	}
	at, ref := st.stage(plan)
	if ref != nil {
		return nil, ref
	}
	args := &launchArgs{
		def:      *def,
		target:   target,
		dir:      target.output,
		plan:     plan,
		staged:   at,
		bundle:   readcommon.DisplayPath(st.req.RepoRootPath(), dir),
		artifact: readcommon.DisplayPath(st.req.RepoRootPath(), filepath.Join(target.output, target.artifact)),
		abs:      filepath.Join(target.output, target.artifact),
		timeout:  timeout,
	}
	bin, ref := st.resolve(&args.def)
	if ref != nil {
		return nil, ref
	}
	args.bin = bin
	args.restriction = discoveryRestriction(def, st.req.AllowShell)
	off, ref := st.mcpOff(def)
	if ref != nil {
		return nil, ref
	}
	// First, because the option takes a list: the argument after it ends that.
	args.restriction = append(off, args.restriction...)
	args.review = reviewArgs(def)
	if ref := st.refuseLinkedPaths(&target); ref != nil {
		return nil, ref
	}
	args.grant = st.grantFor(def, target.output)
	args.coverage = st.req.RequireCoverage && target.artifact == reviewFile
	args.usage = st.usageArgs(def)
	artifact := st.promptPath(args.abs, args.artifact)
	st.compose(args, st.req, st.promptBundle(dir), artifact, readcommon.IsLocalBundleDir(dir))
	if target.procedure != "" {
		procedure := st.promptPath(target.procedure, readcommon.DisplayPath(st.req.RepoRootPath(), target.procedure))
		args.prompt = strings.ReplaceAll(args.prompt, st.promptBundle(dir)+"/procedure.md", procedure)
	}
	args.argv = argvFor(&args.def, args.model(), args.fixed(), st.req.PassThrough, args.prompt)
	st.shareCost([]*launchArgs{args})
	return args, nil
}

func (st *state) settleRow(def *agentcatalog.Launch) *core.RefusalError {
	st.sandboxArgs(def)
	if ref := st.refuseOwnedFlag(def); ref != nil {
		return ref
	}
	if ref := st.settleTooling(def); ref != nil {
		return ref
	}
	return st.settleShell(def)
}

func (st *state) refuseOwnedFlag(def *agentcatalog.Launch) *core.RefusalError {
	arg := ownedFlagArg(def, st.req.PassThrough, st.req.AllowShell)
	if arg == "" {
		return st.refuseReviewOwnedFlag(def)
	}
	return st.refuse(codeBadFlags, fmt.Sprintf("%s's %s is verdict's shell denial on a review launch; got '%s' "+
		"after -- (drop it, or pass --allow-shell to own the agent's tool set)", def.Name,
		strings.Join(def.DiscoveryOwnedFlags, "/"), arg))
}

func (st *state) refuseReviewOwnedFlag(def *agentcatalog.Launch) *core.RefusalError {
	arg := reviewOwnedArg(def, st.req.PassThrough, st.req.AllowShell)
	if arg == "" {
		return nil
	}
	return st.refuse(codeBadFlags, fmt.Sprintf("%s's %s are verdict's on a review launch, which loads no "+
		"configuration from the reviewed tree and stays in its snapshot; got '%s' after -- (drop it, or pass "+
		"--allow-shell to own the agent's tool set and configuration)", def.Name,
		strings.Join(def.ReviewOwnedFlags, "/"), arg))
}

func (st *state) refuseLinkedPaths(target *launchTarget) *core.RefusalError {
	if st.req.Print {
		return nil
	}
	dir := target.evidence
	if dir == "" {
		dir = target.output
	}
	return readcommon.RefuseUnsafeBundle(st.req.RepoRootPath(), dir)
}

func (st *state) grantFor(def *agentcatalog.Launch, dir string) []string {
	cwd := st.req.RepoRootPath()
	if st.req.Print {
		cwd = st.workDir()
	}
	grant, why := reviewGrant(def, st.req.PassThrough, cwd, readcommon.StateDir(st.req.RepoRootPath()), dir)
	grant = append(grant, st.snapshotGrant(def)...)
	if why == "" {
		return grant
	}
	msg := core.Msgf("%s launches without its review write grant: %s (%s); "+
		"if it cannot write its artifact, pass your own grant after --", def.Name, why,
		readcommon.DisplayPath(st.req.RepoRootPath(), dir))
	if !slices.Contains(st.warnings, msg) {
		st.warn(msg)
	}
	return grant
}

func (st *state) snapshotGrant(def *agentcatalog.Launch) []string {
	if st.req.Print || len(def.SnapshotWriteArgs) == 0 || decidesPermissions(def, st.req.PassThrough) {
		return nil
	}
	return slices.Clone(def.SnapshotWriteArgs)
}

func (st *state) compose(a *launchArgs, req *core.RunRequest, bundle, artifact string, local bool) {
	evidenceDir := a.target.evidence
	if evidenceDir == "" {
		evidenceDir = a.dir
	}
	hasContext := contextInBundle(evidenceDir)
	switch {
	case st.drainDigest != "":
		a.prompt = drainDirective(req.Repo, req.Pr, bundle, artifact, st.drainDigest)
	case a.staged == nil:
		a.prompt = directive(req.Repo, req.Pr, bundle, artifact, local, hasContext, a.plan)
	default:
		a.prompt = stageDirective(req.Repo, req.Pr, bundle, artifact, local, hasContext, a.plan, a.staged)
	}
	if st.drainDigest == "" && !filepath.IsAbs(bundle) {
		a.prompt += newline + relativePaths + newline
	}
	if a.coverage && st.drainDigest == "" {
		a.prompt += "\n" + coverageParagraph + "\n"
	}
	a.argv = argvFor(&a.def, a.model(), a.fixed(), req.PassThrough, a.prompt)
}

func contextInBundle(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, "context.txt"))
	return err == nil && info.Mode().IsRegular()
}

func (a *launchArgs) model() string {
	if a.staged == nil {
		return ""
	}
	return a.staged.stage.Model
}

type staged struct {
	stage recipe.Stage
	index int
}

func (st *state) stage(plan *recipe.Plan) (*staged, *core.RefusalError) {
	if st.req.StageRaw == "" {
		return nil, nil
	}
	if !st.req.Print {
		return nil, st.refuse(codeBadFlags, "run --stage renders one stage's command for --print: "+
			"verdict launches one process and chains no stages")
	}
	if st.req.Recipe == "" {
		return nil, st.refuse(codeBadFlags, "run --stage renders one stage of a declared recipe: "+
			"--recipe is missing (the built-in default declares no lens hints or caps)")
	}
	index, err := strconv.Atoi(st.req.StageRaw)
	if err != nil || strconv.Itoa(index) != st.req.StageRaw || index < 1 || index > len(plan.Stages) {
		return nil, st.refuse(codeBadFlags, fmt.Sprintf("--stage must be one of %s, got '%s'",
			stageNames(plan.Stages), st.req.StageRaw))
	}
	at := staged{index: index, stage: plan.Stages[index-1]}
	if at.stage.Model != "" && passThroughModel(st.req.PassThrough) {
		return nil, st.refuse(codeBadFlags, fmt.Sprintf(
			"--print --stage %d renders the declared model hint '%s'; drop --model/-m after '--'",
			index, at.stage.Model))
	}
	return &at, nil
}

func stageNames(stages []recipe.Stage) string {
	names := make([]string, 0, len(stages))
	for i, stage := range stages {
		names = append(names, fmt.Sprintf("%d %s", i+1, stage.Kind))
	}
	return strings.Join(names, ", ")
}

func passThroughModel(args []string) bool {
	for _, arg := range args {
		if name, _, _ := strings.Cut(arg, "="); name == modelFlag || name == "-m" {
			return true
		}
	}
	return false
}

func (st *state) promptBundle(dir string) string {
	return st.promptPath(dir, readcommon.DisplayPath(st.req.RepoRootPath(), dir))
}

func (st *state) promptPath(abs, display string) string {
	if st.req.Checkout != "" && st.req.Print {
		return abs
	}
	return display
}

func (st *state) invoke(ctx context.Context, args *launchArgs, rounds int) (*core.RunResponse, *core.RefusalError) {
	defer args.purse.leave()
	if st.req.Print {
		if ref := st.printRoundsRefusal(rounds); ref != nil {
			return nil, ref
		}
		if !printablePassThrough(&args.def, st.req.PassThrough, st.req.Environ) {
			return nil, st.refuse(codeBadFlags, "--print accepts only model and cost options with safe values; "+
				"supply credentials through the environment")
		}
		return st.printed(args), nil
	}
	if ref := st.prepareLaunch(ctx, args, rounds); ref != nil {
		return nil, ref
	}

	defer st.settleOneFinder(ctx, args.target.evidence)
	st.warnLaunch(&args.def)
	resp, ref := st.review(ctx, args, rounds)
	return st.endReview(ctx, args, resp, ref)
}

func (st *state) review(ctx context.Context, args *launchArgs, rounds int) (*core.RunResponse, *core.RefusalError) {
	if st.roundLoop(rounds) {
		return st.repairLoop(ctx, args, rounds)
	}
	return st.launch(ctx, args)
}

func (st *state) prepareLaunch(ctx context.Context, args *launchArgs, rounds int) *core.RefusalError {
	ref := st.phaseSpend(ctx, args.target.evidence, rounds)
	if ctx.Err() != nil {
		return st.refuse(codeCanceled, msgCanceled)
	}
	if ref != nil {
		return ref
	}
	return st.probe(ctx, args)
}

// warnOwnFormat comes once for a run, also with two reviewers.
func (st *state) warnOwnFormat(def *agentcatalog.Launch) {
	if !st.req.Print && st.ownFormat(def) && def.Usage.Format == agentcatalog.UsageClaudeJSON {
		st.warn(core.Msgf("with your own %s verdict cannot see that %s broke off and still exited 0: such a review would count as finished",
			usageFlag(def.Usage.Args), def.Name))
	}
}

func (st *state) warnLaunch(def *agentcatalog.Launch) {
	if def.LaunchWarning == "" || carriesHint(def, st.req.PassThrough) {
		return
	}
	st.warn(def.LaunchWarning)
}

func carriesHint(def *agentcatalog.Launch, pass []string) bool {
	want := strings.Fields(def.PermissionHint)
	if len(want) == 0 {
		return false
	}
	valued := valueFlags(def)
	for i := 0; i < len(pass); i++ {
		arg := pass[i]
		switch {
		case arg == "--":
			return false
		case i+len(want) <= len(pass) && slices.Equal(pass[i:i+len(want)], want):
			return true
		case len(want) == 2 && arg == want[0]+"="+want[1]:
			return true
		case valued[arg]:
			i++
		}
	}
	return false
}

func valueFlags(def *agentcatalog.Launch) map[string]bool {
	flags := map[string]bool{modelFlag: true, "-m": true}
	if def.ModelFlag != "" {
		flags[def.ModelFlag] = true
	}
	if def.PromptFlag != "" {
		flags[def.PromptFlag] = true
	}
	if def.Usage != nil && len(def.Usage.Args) > 1 {
		flags[usageFlag(def.Usage.Args)] = true
	}
	return flags
}

func (st *state) printRoundsRefusal(rounds int) *core.RefusalError {
	if rounds <= 1 || st.req.RoundsRaw == "" {
		return nil
	}
	return st.refuse(codeBadFlags, "run --print renders one command: re-run without --print "+
		"to launch --rounds "+st.req.RoundsRaw)
}

func (st *state) roundLoop(rounds int) bool {
	return rounds > 1 && st.drainDigest == ""
}

func (st *state) probe(ctx context.Context, args *launchArgs) *core.RefusalError {
	if len(args.def.ProbeArgs) == 0 {
		return nil
	}
	if ctx.Err() != nil {
		return st.refuse(codeCanceled, msgCanceled)
	}
	commander := st.commander()
	if commander == nil {
		return st.refuse(codeAgentMismatch, fmt.Sprintf(
			"agent '%s' at %s could not be probed: no commander in runtime", args.def.Name, args.bin))
	}
	dir, env, err := st.probePlace(&args.def)
	if err != nil {
		return st.refuse(codeAgentMismatch, fmt.Sprintf(
			"agent '%s' at %s could not be probed: %v", args.def.Name, args.bin, err))
	}
	defer func() { _ = storepath.RemoveAll(dir) }()
	pctx, cancel := context.WithTimeout(ctx, st.probeBudget(&args.def))
	defer cancel()
	res, err := commander.Run(pctx, &core.Command{
		Argv:      append([]string{args.bin}, args.def.ProbeArgs...),
		Env:       env,
		Dir:       dir,
		Stdin:     strings.NewReader(""),
		OutputCap: coreexec.VerifyOutputCap,
	})
	if ctx.Err() != nil {
		return st.refuse(codeCanceled, msgCanceled)
	}
	ownExit(&res)
	if result := probeFailure(pctx, &args.def, res, err); result != "" {
		return st.refuse(codeAgentMismatch, fmt.Sprintf(
			"agent '%s' at %s failed its identity probe: %s", args.def.Name, args.bin, result))
	}
	args.probe = &launcherProbe{Args: slices.Clone(args.def.ProbeArgs), OK: true}
	return nil
}

// probeReads is what a probe looks at, and for. A list of agents can be longer
// than any help text, and the launch's own may come last.
func probeReads(def *agentcatalog.Launch, res *core.Result) (out, match string) {
	out = res.Stdout + res.Stderr
	if def.ProbeAgent != "" && def.Shell.Agent != "" {
		return out, def.Shell.Agent
	}
	return out[:min(len(out), probeOutputCap)], def.ProbeMatch
}

func (st *state) probePlace(def *agentcatalog.Launch) (string, []string, error) {
	home, err := probeHome(st.workDir(), st.req.Env)
	if err != nil {
		return "", nil, err
	}
	dir, err := storepath.MkdirTemp(home, "verdict-probe-")
	if err != nil {
		return "", nil, jq.Sealed("create the probe directory", err)
	}
	if err := st.refuseShared(dir); err != nil {
		return "", nil, jq.Sealed("place the probe directory", errors.Join(err, storepath.Remove(dir)))
	}
	if above := foreignConfigAbove(dir); above != "" {
		return "", nil, jq.Sealed("place the probe directory", errors.Join(refuseAbove(above, "XDG_CACHE_HOME"), storepath.Remove(dir)))
	}
	env, err := (&view{cwd: dir, tmp: dir}).env(st.childEnv(), def)
	if err != nil {
		return "", nil, jq.Sealed("set the probe's environment", errors.Join(err, storepath.Remove(dir)))
	}
	return dir, env, nil
}

func probeHome(root string, env map[string]string) (string, error) {
	cache := hostsandbox.CacheHome(env, runtime.GOOS)
	if cache == "" {
		return "", jq.NewErrf("no cache directory (XDG_CACHE_HOME, else HOME, or LOCALAPPDATA on Windows) " +
			"is set to hold the probe directory")
	}
	base, err := physical(cache)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, "verdict", "probe")
	if contenttree.Inside(root, dir) {
		return "", jq.NewErrf("the probe directory %s is inside the checkout — set XDG_CACHE_HOME outside it", dir)
	}
	return dir, ownDir(base, dir)
}

func ownDir(base, dir string) error {
	if err := noLinkBelow(base, dir); err != nil {
		return err
	}
	if err := storepath.MkdirAll(dir, viewDirMode); err != nil {
		return jq.Sealed(opCreate+dir, err)
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() || foreignOwner(info) {
		return jq.NewErrf("the probe directory %s is not a directory of your own — remove it", dir)
	}
	if err := os.Chmod(dir, viewDirMode); err != nil {
		return jq.Sealed("make "+dir+" private", err)
	}
	return nil
}

func (st *state) probeBudget(def *agentcatalog.Launch) time.Duration {
	if st.req.ProbeTimeout > 0 {
		return st.req.ProbeTimeout
	}
	if def.ProbeAgent != "" {
		return agentListTimeout
	}
	return probeTimeout
}

func probeFailure(pctx context.Context, def *agentcatalog.Launch, res core.Result, err error) string {
	out, match := probeReads(def, &res)
	switch {
	case def.ProbeAgent != "" && strings.Contains(out, match):
		// Some versions list their agents and then do not exit.
		return ""
	case pctx.Err() != nil || res.TimedOut:
		return "timed out"
	case err != nil:
		return fmt.Sprintf("could not run the probe: %v", err)
	case res.ExitCode != 0:
		return fmt.Sprintf("exited %d", res.ExitCode)
	case !strings.Contains(out, match):
		return fmt.Sprintf("probe output did not contain '%s'", match)
	default:
		return ""
	}
}

type state struct { //nolint:govet // request first: the service reads one invocation
	req         *core.RunRequest
	progress    *syncProgress
	drainDigest string
	folder      string
	warnings    []string
	defs        []config.PersonalAgent
	budget      *core.ReviewBudget
	meter       *meter
	usage       *usageGate
	receiptID   string
	place       *monthspend.Place
	// started is when the receipt was written, which says whose month it is.
	started    time.Time
	prices     agentcatalog.Prices
	ws         *workspace
	box        *reviewBox
	twoFinders bool
	// held is true once something is held in the month for this run.
	held bool
	// unlimited is true of a run with one finder that no spend limit holds.
	unlimited bool
}

type syncProgress struct {
	mu sync.Mutex
}

func (st *state) phaseState(progress *syncProgress) *state {
	worker := *st
	worker.warnings = nil
	worker.progress = progress
	return &worker
}

func (st *state) replay(worker *state) {
	if worker == nil {
		return
	}
	for _, warning := range worker.warnings {
		st.warn(warning)
	}
}

type launchTarget struct {
	checker   func(string, []byte) (recordcore.CheckResult, *core.RefusalError)
	evidence  string
	output    string
	procedure string
	artifact  string
}

type launchArgs struct {
	guard func() *core.RefusalError
	// purse holds the reviewer to --max-cost-usd.
	purse    *purse
	target   launchTarget
	def      agentcatalog.Launch
	bin      string
	probe    *launcherProbe
	plan     *recipe.Plan
	staged   *staged
	dir      string
	bundle   string
	artifact string
	abs      string
	prompt   string
	finder   string
	// begun is nil until the review is marked as unfinished.
	begun        *begun
	argv         []string
	restriction  []string
	review       []string
	grant        []string
	usage        []string
	timeout      int
	launches     int
	coverage     bool
	coverageSoft bool
	// againAsked is once a reviewer left no file, again once it was launched a
	// second time for that.
	againAsked bool
	again      bool
	// ran is false while no process of the agent has started.
	ran bool
}

func (st *state) carry(resp *core.RunResponse, ref *core.RefusalError) {
	if ref != nil {
		ref.Warnings = st.warnings
	}
	if resp != nil {
		resp.Warnings = st.warnings
	}
}

func (st *state) artifactName() string {
	if st.drainDigest != "" {
		return drainFile
	}
	return reviewFile
}

func (st *state) refuse(code, msg string) *core.RefusalError {
	return &core.RefusalError{Code: code, Message: core.Msgf("%s", msg)}
}

func (st *state) pipeline(dir string) (*recipe.Plan, *core.RefusalError) {
	name := st.req.Recipe
	if name == "" {
		name = recipe.DefaultName
	}
	plan, ref := recipe.Load(dir, name)
	if ref != nil {
		return nil, ref
	}
	for _, warning := range plan.Warnings {
		st.warn(warning)
	}
	st.warnOverBudget(dir, plan)
	return plan, nil
}

func (st *state) warnOverBudget(dir string, plan *recipe.Plan) {
	rs, found, err := config.ReadRunState(dir)
	if err != nil {
		st.warn(fmt.Sprintf("could not read %s, so the recipe's declared budget "+
			"is not projected against the bundle's spend limit — re-fetch to rebuild it",
			st.display(filepath.Join(dir, runStateFile))))
		return
	}
	if !found || rs.Resolved == nil || rs.Resolved.Spend.PersonalLimit == nil {
		return
	}
	limit := *rs.Resolved.Spend.PersonalLimit
	if plan.BudgetUSD <= limit {
		return
	}
	st.warn(fmt.Sprintf("recipe %s declares budget_usd %s, above the bundle's personal spend limit $%s — "+
		"run enforces nothing", plan.Name, formatUSD(plan.BudgetUSD), formatUSD(limit)))
}

func formatUSD(value float64) string {
	return strconv.FormatFloat(value, 'f', -1, floatBitSize)
}

func (st *state) warn(msg string) {
	st.warnings = append(st.warnings, msg)
	if st.progress != nil || st.req.Runtime == nil {
		return
	}
	st.req.Warn(msg)
}

func (st *state) human(line string) {
	if st.req.Runtime == nil {
		return
	}
	if st.progress != nil {
		st.progress.mu.Lock()
		defer st.progress.mu.Unlock()
	}
	st.req.Human(line)
}

func (st *state) now() time.Time {
	if st.req.Runtime != nil && st.req.Now != nil {
		return st.req.Now()
	}
	return time.Now()
}

func (st *state) bundle() (string, *core.RefusalError) {
	resolve := readcommon.ResolveWritableBundleDir
	if st.req.Print {
		resolve = readcommon.ResolveBundleDir
	}
	dir, ref := resolve(st.req.RepoRootPath(), st.req.Pr)
	if ref != nil {
		return "", st.refuse(ref.Code, ref.Message)
	}
	if readcommon.IsDir(dir) {
		return dir, nil
	}
	return "", st.refuse(codeMissingBundle, fmt.Sprintf(
		"missing bundle %s — fetch it first (verdict fetch %s %s, or verdict fetch-local for a local bundle)",
		readcommon.DisplayPath(st.req.RepoRootPath(), dir), st.req.Repo, st.req.Pr))
}

func (st *state) lookupAgent(name string) (agentcatalog.Launch, bool) {
	if def, ok := lookupAgent(name); ok {
		return def, true
	}
	for i := range st.defs {
		if st.defs[i].Name == name {
			return operatorAgent(&st.defs[i]), true
		}
	}
	return agentcatalog.Launch{}, false
}

func operatorAgent(def *config.PersonalAgent) agentcatalog.Launch {
	return agentcatalog.Launch{
		Name: def.Name, Binary: def.Binary, Install: def.Install,
		ModelFlag: def.ModelFlag, PromptFlag: def.PromptFlag,
		ProbeMatch: def.ProbeMatch, Args: slices.Clone(def.Args),
		ProbeArgs: slices.Clone(def.ProbeArgs), Source: agentSourcePrefs,
		StateWritable: slices.Clone(def.StatePaths), StateCitation: "prefs",
		EgressHosts: slices.Clone(def.EgressHosts), EgressCitation: "prefs",
		Shell: agentcatalog.Shell{Posture: def.Shell},
	}
}

func (st *state) knownAgents() string {
	message := "known: " + knownAgents() + "; operator-defined in prefs: "
	if len(st.defs) == 0 {
		return message + "none"
	}
	names := make([]string, 0, len(st.defs))
	for i := range st.defs {
		names = append(names, st.defs[i].Name)
	}
	return message + strings.Join(names, ", ")
}

func (st *state) agent() (agentcatalog.Launch, *core.RefusalError) {
	if st.req.Agent == "" {
		return agentcatalog.Launch{}, st.refuse(codeBadFlags, "run needs --agent <name> ("+st.knownAgents()+")")
	}
	def, ok := st.lookupAgent(st.req.Agent)
	if !ok {
		return agentcatalog.Launch{}, st.refuse(codeUnknownAgent, fmt.Sprintf(
			"unknown agent '%s' (%s)", st.req.Agent, st.knownAgents()))
	}
	return def, nil
}

func (st *state) timeout() (int, *core.RefusalError) {
	n, err := strconv.Atoi(st.req.TimeoutRaw)
	if err != nil || n <= 0 || !digits(st.req.TimeoutRaw) {
		return 0, st.refuse(codeBadTimeout, fmt.Sprintf(
			"timeout must be a positive number of seconds, got '%s'", st.req.TimeoutRaw))
	}
	return n, nil
}

func digits(s string) bool {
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

func (st *state) printed(args *launchArgs) *core.RunResponse {
	data := &core.RunData{
		Agent:    args.def.Name,
		Binary:   args.def.Binary,
		Argv:     args.argv,
		Bundle:   args.bundle,
		Artifact: args.artifact,
		Recipe:   args.plan,
		Timeout:  args.timeout,
		Printed:  true,
		Budget:   st.budget,
	}
	next := "re-run without --print to launch it, or run the printed command yourself"
	if args.staged != nil {
		data.Stage = &core.RecipeStageRender{Index: args.staged.index, Kind: args.staged.stage.Kind}
		next = st.stageNext(args.staged, len(args.plan.Stages), args.dir)
	}
	return &core.RunResponse{
		Repo: st.req.Repo,
		Pr:   st.req.Pr,
		At:   core.NowUTC(st.now()),
		Data: data,
		Next: next,
	}
}

func (st *state) stageNext(at *staged, stages int, dir string) string {
	if at.index >= stages {
		return fmt.Sprintf("run the printed command; stage %d closes the pipeline, and the "+
			"review it writes is ready — %s", stages, st.next(dir))
	}
	return fmt.Sprintf("run the printed command, then render stage %d with verdict run %s %s "+
		"--agent %s --recipe %s --print --stage %d",
		at.index+1, st.req.Repo, st.req.Pr, st.req.Agent, st.req.Recipe, at.index+1)
}

func (st *state) launchRecord(args *launchArgs, bin string, started time.Time) *launcher {
	return &launcher{
		SchemaVersion: launcherSchema,
		Agent:         args.def.Name,
		AgentSource:   args.def.Source,
		Binary:        bin,
		Recipe:        args.plan,
		Bundle:        args.bundle,
		Artifact:      args.artifact,
		StartedAt:     core.NowUTC(started),
		Timeout:       args.timeout,
		Probe:         args.probe,
		Budget:        st.budget,
	}
}

func (st *state) launch(ctx context.Context, args *launchArgs) (*core.RunResponse, *core.RefusalError) {
	if ref := args.checkpoint(); ref != nil {
		return nil, ref
	}
	bin := args.bin
	started := st.now()
	rec := st.launchRecord(args, bin, started)
	argv, argSecrets := st.displayArgv(args)
	rec.Argv = argv
	launched, ref := writeLauncher(filepath.Join(args.dir, launcherFile), rec)
	if ref != nil {
		return nil, ref
	}
	st.human(core.Msgf("» recipe: %s@%s (%s)", args.plan.Name, args.plan.Version, args.plan.Source))
	st.human(core.Msgf("» run: %s (timeout %ds)", strings.Join(rec.Argv, " "), args.timeout))
	if ref := st.admitNext(ctx, args); ref != nil {
		return nil, ref
	}
	spawn, ref, err := st.spawnForFile(ctx, args, rec, args.prompt, launched)
	if ref != nil {
		return nil, ref
	}
	return st.finish(ctx, args, rec, launched, started, spawn, err, nil, argSecrets)
}

func (st *state) resolve(def *agentcatalog.Launch) (string, *core.RefusalError) {
	look := st.req.LookPath
	if look == nil {
		look = exec.LookPath
	}
	bin, err := look(def.Binary)
	if err == nil {
		bin, err = filepath.Abs(bin)
	}
	if err != nil {
		message := fmt.Sprintf("agent '%s' is not installed: no '%s' on PATH", def.Name, def.Binary)
		if def.Install != "" {
			message += "; " + def.Install
		} else {
			message += "; put it on PATH"
		}
		return "", st.refuse(codeAgentMissing, message)
	}
	return bin, nil
}

func (st *state) spawn(ctx context.Context, argv []string, timeout int, tap *agentusage.Tap, dir string,
	env []string,
) (*core.Result, error) {
	return st.spawnAt(ctx, "", argv, timeout, tap, dir, env, false)
}

func (st *state) spawnAt(ctx context.Context, path string, argv []string, timeout int, tap *agentusage.Tap,
	dir string, env []string, session bool, extra ...*os.File,
) (*core.Result, error) {
	commander := st.commander()
	if commander == nil {
		return nil, errNoCommander
	}
	tctx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
	defer cancel()
	cmd := &core.Command{
		Path:          path,
		Argv:          argv,
		Env:           env,
		Dir:           dir,
		OutputCap:     coreexec.VerifyOutputCap,
		StderrTailCap: stderrTailCap,
		GracePeriod:   agentGracePeriod,
		NewSession:    session,
		ExtraFiles:    extra,
	}
	if tap != nil {
		cmd.StdoutTap = tap
	}
	res, err := commander.Run(tctx, cmd)
	if _, never := errors.AsType[*core.StartError](err); never {
		return nil, err //nolint:wrapcheck // spawn failures are mapped by the caller, never reworded
	}
	return &res, err //nolint:wrapcheck // as above
}

const agentGracePeriod = 5 * time.Second

var errNoCommander = jq.NewErr("no commander in runtime")

func (st *state) workDir() string {
	if st.req.Checkout != "" {
		return st.req.Checkout
	}
	return st.req.RepoRootPath()
}

func (st *state) commander() core.Commander {
	if st.req.Runtime == nil {
		return nil
	}
	return st.req.Commander
}

func (st *state) childEnv() []string {
	env := st.req.Environ
	if !st.req.JSONMode {
		return env
	}
	for _, kv := range env {
		if strings.HasPrefix(kv, "NO_COLOR=") {
			return env
		}
	}
	return append(slices.Clone(env), "NO_COLOR=1")
}

func (st *state) finish(ctx context.Context, args *launchArgs, rec *launcher, launched, started time.Time,
	spawn spawned, spawnErr error, rep *core.RunRepair, argSecrets []string,
) (*core.RunResponse, *core.RefusalError) {
	art := inspectArtifact(args.abs, launched)
	res := spawn.res
	ref := st.verdict(ctx, args, spawn, spawnErr, art)
	ended := st.now()
	if writeRef := st.recordOutcome(rec, args.dir, ended, started, spawn, art, rep, argSecrets); writeRef != nil {
		if ref == nil {
			ref = writeRef
		} else {
			st.warn(writeRef.Message)
		}
	}
	if ref == nil && st.drainDigest == "" {
		ref = st.reviewShapeRefusal(args, res)
	}
	if ref != nil {
		return st.refused(ref, res, ended), ref
	}
	return st.response(args, rec, res, art, started, ended, rep), nil
}

func (st *state) reviewShapeRefusal(args *launchArgs, res *core.Result) *core.RefusalError {
	review, readRef := readRoundReview(args, res)
	if readRef != nil {
		return readRef
	}
	produced, checkRef := args.checkReview(review)
	if checkRef != nil {
		return checkRef
	}
	check := withoutCoverage(produced)
	if ref := recordcore.ReviewRefusal(check, false); ref != nil {
		return ref
	}
	if ref := repair.InsufficientRefusal(check, ""); ref != nil {
		return ref
	}
	if args.coverageSoft {
		return nil
	}
	return coverageGapRefusal(produced, "")
}

func failedExit(res *core.Result) int {
	if res.ExitCode == 0 {
		return 1
	}
	return res.ExitCode
}

func (st *state) refused(ref *core.RefusalError, res *core.Result, ended time.Time) *core.RunResponse {
	resp := &core.RunResponse{Repo: st.req.Repo, Pr: st.req.Pr, At: core.NowUTC(ended)}
	if res != nil && ref.Code == codeAgentFailed {
		resp.Exit = failedExit(res)
	}
	return resp
}

func (st *state) verdict(ctx context.Context, args *launchArgs, spawn spawned, spawnErr error,
	art artifactState,
) *core.RefusalError {
	res := spawn.res
	reason, detail, streamFailed := spawn.streamFailure()
	policy, policyFailed := errors.AsType[*policyError](spawnErr)
	seed, unsafeSeed := errors.AsType[*seedPathError](spawnErr)
	switch {
	case ctx.Err() != nil:
		return st.refuse(codeCanceled, msgCanceled)
	case errors.Is(spawnErr, errSnapshotTimeout):
		ref := st.refuse(codeAgentTimeout, fmt.Sprintf(
			"Git timed out while reading the repository for %s's review snapshot; the agent did not start", args.def.Name))
		ref.SnapshotTimedOut = true
		return ref
	case policyFailed:
		return st.policyRefused(policy)
	case unsafeSeed:
		return st.refuse(codeSeedPathUnsafe, fmt.Sprintf("%v — nothing ran", seed))
	case spawnErr != nil:
		ref := st.refuse(codeAgentSpawnFailed, fmt.Sprintf(
			"could not start agent '%s': %v", args.def.Name, spawnErr))
		if jobless, ok := errors.AsType[*core.JobObjectError](spawnErr); ok {
			ref.JobObjectCode = uint32(jobless.Errno) //nolint:gosec // G115: Win32 error codes are DWORDs
		}
		return ref
	case res == nil:
		return st.refuse(codeAgentSpawnFailed, fmt.Sprintf("could not start agent '%s'", args.def.Name))
	case res.Unended:
		return st.refuse(codeAgentFailed, args.def.Name+
			" exited but left processes running that verdict could not end, so what it wrote may still change — end them, then run again")
	case res.TimedOut:
		return st.refuse(codeAgentTimeout, fmt.Sprintf(
			"%s ran past the %ds watchdog and was killed (raise --timeout)",
			args.def.Name, args.timeout))
	case spawn.brokeOff():
		return st.agentFailed(args, spawn)
	case streamFailed:
		return st.streamFailed(args, res, reason, detail)
	}
	return st.artifactRefusal(args, art, spawn)
}

func (s spawned) brokeOff() bool {
	return s.res.ExitCode != 0 || agentusage.EndedInError(s.tap) != ""
}

func (s spawned) end() string {
	if s.res.ExitCode == 0 {
		return core.Msgf("exited 0, but reports that it broke off (%s)", agentusage.EndedInError(s.tap))
	}
	return core.Msgf("exited %d", s.res.ExitCode)
}

func (st *state) agentFailed(args *launchArgs, out spawned) *core.RefusalError {
	if args.purse != nil && agentusage.StoppedAtCost(out.tap) {
		return st.stoppedAtCost(args)
	}
	res := out.res
	binary := limitName(args)
	limited := agentUsageLimited(binary, len(args.usage) != 0 || (binary == nameCodex && codexJSON(args.argv)), res)
	var hint core.Trusted
	if !limited {
		hint = st.signInHint(args)
	}
	if hint != "" {
		hint = newline + hint
	}
	return &core.RefusalError{Code: codeAgentFailed, AgentUsageLimited: limited, Message: core.Msgf("%s %s%s%s",
		args.def.Name, core.Trusted(out.end()), core.Trusted(st.agentOutput(args, out)), hint)}
}

// Windows installs the same CLI behind an extension.
func limitName(args *launchArgs) string {
	binary := strings.ToLower(filepath.Base(args.def.Binary))
	switch ext := filepath.Ext(binary); ext {
	case ".exe", ".cmd", ".bat", ".ps1":
		return strings.TrimSuffix(binary, ext)
	}
	return binary
}

// pi's JSON mode names the failure in the stream, so the wait code alone would
// read as a clean round. A usage limit pi reports only in the failed response
// reaches no stderr line.
func (st *state) streamFailed(args *launchArgs, res *core.Result, reason, detail string) *core.RefusalError {
	binary := limitName(args)
	limited := agentUsageLimited(binary, len(args.usage) != 0, res) || limitDiagnostic(binary, detail)
	shown := st.redact(args, reason)
	if len(shown) > messageTailCap {
		shown = strings.ToValidUTF8(shown[:messageTailCap], "") + "…"
	}
	return &core.RefusalError{Code: codeAgentFailed, AgentUsageLimited: limited, Message: core.Msgf(
		"%s reported a failed run in its output — %s — its structured mode exits 0 on a failed response, "+
			"so the round is a failed agent, not a review", args.def.Name, shown)}
}

func (st *state) redact(args *launchArgs, text string) string {
	_, argSecrets := st.displayArgv(args)
	return st.redactAll(text, argSecrets)
}

func (st *state) redactAll(text string, argSecrets []string) string {
	argSecrets = verifycore.StripControlledSecrets(argSecrets)
	return throughEscapes(text, func(text string) string {
		return scrubSecrets(verifycore.SanitizeTail(text, st.req.Environ), st.req.Environ, argSecrets)
	})
}

func (st *state) signInHint(args *launchArgs) core.Trusted {
	if !st.box.sandboxed() || args.def.SandboxSignIn == agentcatalog.SignInVerified {
		return ""
	}
	return core.Trusted(core.Msgf("%s's sign-in hasn't been verified inside verdict's review sandbox, "+
		"which may hide its login; report it, and until then review with one that is verified there: %s", args.def.Name,
		agentsWith(func(def *agentcatalog.Launch) bool { return def.SandboxSignIn == agentcatalog.SignInVerified })))
}

// stderrTailCap keeps far more than is ever shown, so that a secret the cut
// goes through is not near the end that is.
const stderrTailCap = 256 << 10

// readable is what the agent printed, for a person and redacted: all of it, or
// its own words where verdict asked it for the machine format that carries its
// cost. A commander puts both streams into [core.Result.Stdout], so the words
// come from the tap, which saw stdout alone.
func (st *state) readable(out spawned, argSecrets []string) string {
	if out.res == nil {
		return ""
	}
	if out.tap == nil {
		return st.redactAll(out.res.Stdout+out.res.Stderr, argSecrets)
	}
	said, diagnostics := st.redactAll(agentusage.Said(out.tap), argSecrets), st.diagnostics(out.res, argSecrets)
	if said != "" && diagnostics != "" {
		said += newline
	}
	return said + diagnostics
}

// diagnostics is the redacted end of stderr.
func (st *state) diagnostics(res *core.Result, argSecrets []string) string {
	text := cmp.Or(res.StderrTail, tailOf(res.Stderr, tailCap))
	if res.StderrTailCut {
		text = afterCut(text, slices.Concat(secretValues(st.req.Environ), argSecrets))
	}
	return st.redactAll(text, argSecrets)
}

const messageTailCap = 600

const agentOutputTag = "  agent: "

func (st *state) agentOutput(args *launchArgs, out spawned) string {
	_, argSecrets := st.displayArgv(args)
	clean := st.readable(out, argSecrets)
	tail := strings.TrimSpace(strings.ToValidUTF8(tailOf(clean, messageTailCap), ""))
	if tail == "" {
		return ""
	}
	return "\nagent output (tail, redacted):\n" + strings.TrimSuffix(untrusted.Passthrough(agentOutputTag, tail), "\n")
}

func (st *state) artifactRefusal(args *launchArgs, art artifactState, out spawned) *core.RefusalError {
	switch {
	case !art.exists:
		return &core.RefusalError{Code: codeNoArtifact, Message: core.Msgf("%s exited 0 but wrote no %s%s%s",
			args.def.Name, args.artifact, core.Trusted(twice(args)+st.denied(args, out)), core.Trusted(st.agentOutput(args, out)))}
	case !art.regular:
		return st.refuse(codeNoArtifact, args.artifact+" is not a regular file — the artifact must be one JSON file")
	case !art.fresh:
		return &core.RefusalError{Code: codeStaleArtifact, Message: core.Msgf(
			"%s predates this run (written %s, launched %s): the agent did not write it%s%s",
			args.artifact, core.NowUTC(art.mtime), core.NowUTC(art.launched),
			core.Trusted(twice(args)+st.denied(args, out)), core.Trusted(st.agentOutput(args, out)))}
	}
	return nil
}

func (st *state) recordOutcome(rec *launcher, dir string, ended, started time.Time,
	out spawned, art artifactState, rep *core.RunRepair, argSecrets []string,
) *core.RefusalError {
	if res := out.res; res != nil {
		output := res.Stdout + res.Stderr
		if err := writeRunOutput(filepath.Join(dir, runOutputFile), output); err != nil {
			st.warn(err.Error())
		}
		rec.OutputTail = strings.ToValidUTF8(tailOf(st.readable(out, argSecrets), tailCap), "")
		rec.Exit = &res.ExitCode
		rec.TimedOut = &res.TimedOut
	}
	ms := int(ended.Sub(started).Milliseconds())
	rec.DurationMS = &ms
	rec.EndedAt = core.NowUTC(ended)
	rec.ArtifactFresh = &art.fresh
	if art.exists && art.regular {
		rec.ArtifactBytes = &art.size
	}
	if rep != nil {
		rec.Repair = &launcherRepair{Rounds: rep.Rounds, RoundsToValid: rep.RoundsToValid, FinalValid: rep.FinalValid}
		rec.Attempts = rep.Attempts
	}
	_, ref := writeLauncher(filepath.Join(dir, launcherFile), rec)
	return ref
}

func (st *state) response(args *launchArgs, rec *launcher, res *core.Result, art artifactState,
	started, ended time.Time, rep *core.RunRepair,
) *core.RunResponse {
	st.human(core.Msgf("» exit=%d timed_out=%s duration=%s",
		res.ExitCode, strconv.FormatBool(res.TimedOut), ended.Sub(started).Round(time.Millisecond)))
	st.human(core.Msgf("» wrote %s (fresh, %d bytes)", args.artifact, art.size))
	st.human(core.Msgf("» recorded %s", st.display(rec.path(args.dir))))
	return &core.RunResponse{
		Repo: st.req.Repo,
		Pr:   st.req.Pr,
		At:   core.NowUTC(ended),
		Data: &core.RunData{
			Agent:      args.def.Name,
			Binary:     rec.Binary,
			Argv:       rec.Argv,
			Bundle:     rec.Bundle,
			Artifact:   rec.Artifact,
			Recipe:     args.plan,
			StartedAt:  rec.StartedAt,
			EndedAt:    rec.EndedAt,
			DurationMS: durationMS(rec.DurationMS),
			Exit:       res.ExitCode,
			TimedOut:   res.TimedOut,
			Timeout:    rec.Timeout,
			Fresh:      art.fresh,
			Record:     st.display(rec.path(args.dir)),
			Repair:     rep,
			Budget:     st.budget,
		},
		Next: st.next(args.dir),
	}
}

func durationMS(ms *int) int {
	if ms == nil {
		return 0
	}
	return *ms
}

func (st *state) display(path string) string {
	return readcommon.DisplayPath(st.req.RepoRootPath(), path)
}

func (st *state) next(dir string) string {
	if st.drainDigest != "" {
		return "inspect the drafts in " + st.display(filepath.Join(dir, drainFile))
	}
	if readcommon.IsLocalBundleDir(dir) {
		return "record the review with verdict record " + st.req.Repo + " " + readcommon.BundleName(dir)
	}
	// Following next must never publish a review nobody asked to publish.
	bundle := st.req.Repo + " " + st.req.Pr
	return "record the review with verdict record " + bundle + ", then read it with verdict report " + bundle +
		"; to publish it on the pull request instead, run verdict post " + bundle
}

type artifactState struct {
	launched time.Time
	mtime    time.Time
	size     int64
	exists   bool
	regular  bool
	fresh    bool
}

// The comparison is second-granularity on filesystems that store whole
// seconds: a leftover artifact stamped in the same second as the launch record
// reads as fresh.
func inspectArtifact(path string, launched time.Time) artifactState {
	art := artifactState{launched: launched}
	info, err := os.Lstat(path)
	if err != nil {
		return art
	}
	art.exists = true
	art.regular = info.Mode().IsRegular()
	art.mtime = info.ModTime()
	art.size = info.Size()
	art.fresh = art.regular && !art.mtime.Before(launched)
	return art
}

func (a *launchArgs) checkReview(review []byte) (recordcore.CheckResult, *core.RefusalError) {
	dir := a.target.evidence
	if dir == "" {
		dir = a.dir
	}
	var check recordcore.CheckResult
	var ref *core.RefusalError
	if a.target.checker != nil {
		check, ref = a.target.checker(a.target.evidence, review)
	} else {
		check, ref = repair.Check(dir, review)
	}
	if ref != nil || !a.coverage {
		return check, ref
	}
	return withCoverage(dir, review, check), nil
}

func (st *state) phaseSpend(ctx context.Context, dir string, rounds int) *core.RefusalError {
	if st.twoFinders {
		return nil
	}
	return st.authorizeSpend(ctx, dir, rounds)
}

func (a *launchArgs) checkpoint() *core.RefusalError {
	if a.guard != nil {
		return a.guard()
	}
	return nil
}
