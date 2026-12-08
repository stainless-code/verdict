package verifycore

// verify --rerun: replay the commands verify-history.json recorded, offline.
// A recorded command is untrusted input, so it passes the same gate and
// sandbox rules as any verify run, runs only on the content it ran on, and
// never gets a broader posture than the run that recorded it: the record can
// only narrow what the operator's flags and the base controls allow.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"runtime"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/readcommon"
)

const (
	codeNoVerifyHistory = "no-verify-history"
	codePostureBroader  = "posture-broader"
	// staleExit is the exit a stale result carries: no command ran, so no
	// reader can take it for a pass.
	staleExit = -1
)

// rerun replays every recorded check and reports each one's status.
func rerun(ctx context.Context, req *Request, dir, now string) (*Response, *core.RefusalError) {
	st := &state{req: req, warnings: append([]string{}, req.Warnings...)}
	checks, ref := recordedChecks(dir)
	if ref == nil {
		ref = replayRefusal(req, checks)
	}
	if ref != nil {
		return nil, st.withWarnings(ref)
	}
	data := &core.VerifyData{Patch: dir, Status: core.VerifyFreshPass}
	for i := range checks {
		if ctx.Err() != nil {
			return nil, st.withWarnings(canceledRefusal())
		}
		resp, ref := replayOne(ctx, req, dir, now, &checks[i])
		if ref != nil {
			ref.Warnings = append(st.warnings, ref.Warnings...)
			return nil, ref
		}
		st.warnings = append(st.warnings, resp.Warnings...)
		row := checkRow(&checks[i], resp)
		data.Checks = append(data.Checks, row)
		st.human(checkLine(&row))
		fold(data, resp.Data)
	}
	return &Response{
		Repo: req.Repo, Pr: req.Pr, At: now, Data: data, Warnings: st.warnings, Next: rerunNext(data.Status),
		Exit: data.Exit, TimedOut: data.TimedOut, Tail: data.OutputTail, PatchDir: dir,
	}, nil
}

// fold carries the worst status so far, fail over stale over fresh-pass, with
// the exit and tail of the check that set it.
func fold(into, one *core.VerifyData) {
	rank := map[string]int{core.VerifyFreshPass: 0, core.VerifyStale: 1, core.VerifyFail: 2}
	if rank[one.Status] < rank[into.Status] || (one.Status == into.Status && one.Status != core.VerifyFreshPass) {
		return
	}
	into.Status, into.Exit, into.TimedOut, into.OutputTail = one.Status, one.Exit, one.TimedOut, one.OutputTail
}

func checkRow(recorded *core.VerifyRun, resp *Response) core.VerifyCheck {
	row := core.VerifyCheck{
		Group: recorded.Group, Command: recorded.Command, Status: resp.Data.Status,
		Tree: resp.Data.Tree, RecordedTree: recorded.Tree, SandboxMechanism: resp.Data.SandboxMechanism,
		Stale: resp.stale, PostureDiffers: resp.differs,
	}
	if row.Status != core.VerifyStale {
		row.Exit, row.TimedOut = new(resp.Data.Exit), resp.Data.TimedOut
	}
	return row
}

func checkLine(row *core.VerifyCheck) string {
	if row.Stale != "" {
		return core.Msgf("» rerun %s: %s — %s; nothing ran", checkName(row.Group), row.Status, row.Stale)
	}
	return core.Msgf("» rerun %s: %s", checkName(row.Group), row.Status)
}

// checkName labels a check in lines and refusals.
func checkName(group string) string {
	if group == "" {
		return "patch.json check"
	}
	return "group " + group
}

func rerunNext(status string) string {
	switch status {
	case core.VerifyFreshPass:
		return "recorded proofs reproduce on this content"
	case core.VerifyStale:
		return "stale proof is not a pass — re-fetch the bundle if the content moved on purpose, then run verdict verify"
	}
	return "a recorded proof no longer holds — fix, do not claim"
}

// recordedChecks lists each check's newest executed run: the patch path
// first, then the deep groups by id.
func recordedChecks(dir string) ([]core.VerifyRun, *core.RefusalError) {
	none := &core.RefusalError{Code: codeNoVerifyHistory, Message: core.Msgf(
		"%s/%s records no verify run to replay — run verdict verify first", dir, HistoryFile)}
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return nil, none
	}
	bundle, ref := openBundle(dir)
	if ref != nil {
		return nil, ref
	}
	defer bundle.close()
	history, ref := bundle.history()
	if ref != nil {
		return nil, ref
	}
	checks := newestExecuted(history.Runs)
	if len(checks) == 0 {
		return nil, none
	}
	return checks, nil
}

// newestExecuted is each check's newest run that executed, the patch path
// first.
func newestExecuted(runs []core.VerifyRun) []core.VerifyRun {
	var checks []core.VerifyRun
	seen := map[string]bool{}
	for i := range slices.Backward(runs) {
		if r := &runs[i]; r.Status != core.VerifyStale && !seen[r.Group] {
			seen[r.Group] = true
			checks = append(checks, *r)
		}
	}
	slices.SortFunc(checks, func(a, b core.VerifyRun) int { return strings.Compare(a.Group, b.Group) })
	return checks
}

// replayRefusal holds every recorded command to the run's rules before any of
// them runs: the budget, the command gate, and a posture no broader than the
// record's.
func replayRefusal(req *Request, checks []core.VerifyRun) *core.RefusalError {
	if _, ref := validationTimeout(req.TimeoutRaw); ref != nil {
		return ref
	}
	for i := range checks {
		if ref := cmp.Or(Check(checks[i].Command), broaderSandbox(req, &checks[i])); ref != nil {
			return ref
		}
	}
	if ref := broaderSockets(runtime.GOOS, req, checks); ref != nil {
		return ref
	}
	return broaderEnv(req, checks)
}

// broaderSockets refuses a replay that would open unix sockets a recorded
// wrapper kept shut. Only the Linux sandbox reads the allowance, and a run
// recorded under no sandbox, or the network-only one, had them already.
func broaderSockets(goos string, req *Request, checks []core.VerifyRun) *core.RefusalError {
	if goos != goosLinux || !req.Sandbox {
		return nil
	}
	shut := slices.IndexFunc(checks, func(c core.VerifyRun) bool { return keptSocketsShut(&c) })
	if shut < 0 {
		return nil
	}
	rules, ref := filterRules(sandboxInputs{hostEnv: req.Environ})
	if ref != nil || !rules.UnixSockets {
		return ref
	}
	return socketsRefusal(&checks[shut])
}

// keptSocketsShut reports a record whose full sandbox shut unix sockets: one
// recorded before the field existed counts.
func keptSocketsShut(c *core.VerifyRun) bool {
	return isolation(c.SandboxMechanism) == isolationFull && !c.SandboxUnixSockets
}

// socketsWidened refuses a replayed check whose wrapper took the unix socket
// allowance its record kept shut. [broaderSockets] read the setting before
// anything ran; this holds the rules each wrapper actually took, so a setting
// changed since cannot widen a later check.
func (st *state) socketsWidened(sb *sandbox) *core.RefusalError {
	if recorded := st.req.replay; recorded != nil && sb.unixSockets() && keptSocketsShut(recorded) {
		return socketsRefusal(recorded)
	}
	return nil
}

func socketsRefusal(recorded *core.VerifyRun) *core.RefusalError {
	return &core.RefusalError{Code: codePostureBroader, Message: core.Msgf(
		"the recorded run of the %s had unix sockets shut, and sandbox.verify_unix_sockets now opens them — "+
			"a re-run gets no broader posture, so the %s did not run; remove the setting, or run verdict verify to "+
			"record a new run", checkName(recorded.Group), checkName(recorded.Group))}
}

// broaderEnv refuses an --env-allowlist name no recorded run passed.
func broaderEnv(req *Request, checks []core.VerifyRun) *core.RefusalError {
	if ref := validateEnvNames("--env-allowlist", req.EnvAllowlist); ref != nil {
		return ref
	}
	for _, name := range req.EnvAllowlist {
		if !slices.ContainsFunc(checks, func(c core.VerifyRun) bool { return hasName(c.EnvAllowlist, name) }) {
			return &core.RefusalError{Code: codePostureBroader, Message: core.Msgf(
				"--env-allowlist names %s, which no recorded run passed — a re-run gets no broader environment, "+
					"so nothing ran; drop it, or run verdict verify to record a new run", name)}
		}
	}
	return nil
}

// broaderSandbox refuses flags that would isolate less than the recorded run.
func broaderSandbox(req *Request, recorded *core.VerifyRun) *core.RefusalError {
	requested := 0
	switch {
	case req.Sandbox:
		requested = isolationFull
	case req.SandboxNetworkOnly:
		requested = isolationNetwork
	}
	if requested >= isolation(recorded.SandboxMechanism) {
		return nil
	}
	flags := "--sandbox"
	if isolation(recorded.SandboxMechanism) == isolationNetwork {
		flags = "--sandbox or --sandbox-network-only"
	}
	return &core.RefusalError{Code: codePostureBroader, Message: core.Msgf(
		"the recorded run of the %s used %s, and these flags isolate less — a re-run gets no broader posture, "+
			"so nothing ran; pass %s", checkName(recorded.Group), recorded.SandboxMechanism, flags)}
}

// The isolation levels, loosest first.
const (
	isolationNetwork = 1
	isolationFull    = 2
)

func isolation(mechanism string) int {
	switch mechanism {
	case "":
		return 0
	case sandboxMechanismUnshareNet:
		return isolationNetwork
	}
	return isolationFull
}

func knownMechanism(mechanism string) bool {
	switch mechanism {
	case "", sandboxMechanismBwrap, sandboxMechanismSandboxExec, sandboxMechanismUnshareNet:
		return true
	}
	return false
}

// replayOne runs one recorded check through the same path that recorded it.
func replayOne(ctx context.Context, req *Request, dir, now string, recorded *core.VerifyRun,
) (*Response, *core.RefusalError) {
	one := *req
	one.Rerun, one.replay, one.Warnings = false, recorded, nil
	one.EnvAllowlist = slices.DeleteFunc(slices.Clone(req.EnvAllowlist), func(name string) bool {
		return !hasName(recorded.EnvAllowlist, name)
	})
	st := &state{req: &one}
	if recorded.Group == "" {
		bundle, ref := openBundle(dir)
		if ref != nil {
			return nil, ref
		}
		defer bundle.close()
		bundle.sig = recorded.Sig
		timeout, ref := validationTimeout(one.TimeoutRaw)
		if ref != nil {
			return nil, ref
		}
		return st.execute(ctx, bundle, now, recorded.Command, timeout)
	}
	one.Group, one.Command = recorded.Group, recorded.Command
	resp, ref := RunGroup(ctx, &one, dir, now)
	if ref != nil && ref.Code == codeUnknownGroup {
		// The bundle was re-planned: the recorded group is gone, not passing.
		return st.staleCheck(ctx, dir, now, "", "the bundle's plan has no group "+recorded.Group+" any more")
	}
	return resp, ref
}

// replayStale answers a replay whose content moved; done is false outside a
// replay and when the command should run.
func (st *state) replayStale(ctx context.Context, commander core.Commander, dir, now, tree string,
) (*Response, *core.RefusalError, bool) {
	if st.req.replay == nil {
		return nil, nil, false
	}
	reason, ref := st.moved(ctx, commander, dir, tree)
	if ref != nil {
		return nil, st.withWarnings(ref), true
	}
	if reason == "" {
		return nil, nil, false
	}
	resp, ref := st.staleCheck(ctx, dir, now, tree, reason)
	return resp, ref, true
}

// moved says why a replay's content is not what its record, or the bundle,
// vouches for; "" when it is.
func (st *state) moved(ctx context.Context, commander core.Commander, dir, tree string,
) (string, *core.RefusalError) {
	if recorded := st.req.replay; tree != recorded.Tree {
		return fmt.Sprintf("the content here is tree %s, not the %s the recorded run tested",
			readcommon.ShortSHA(tree), readcommon.ShortSHA(recorded.Tree)), nil
	}
	graded, _, err := BundleGradedTree(ctx, commander, st.req.RepoRootPath(), dir)
	if err != nil {
		return "", canceledRefusal()
	}
	if graded != "" && graded != tree {
		return fmt.Sprintf("the bundle grades tree %s, not the %s here",
			readcommon.ShortSHA(graded), readcommon.ShortSHA(tree)), nil
	}
	return "", nil
}

// staleCheck records that a replay found its content moved. Nothing ran, and
// the receipt of the run that did is left as it is.
func (st *state) staleCheck(ctx context.Context, dir, now, tree, reason string) (*Response, *core.RefusalError) {
	bundle, ref := openBundle(dir)
	if ref != nil {
		return nil, st.withWarnings(ref)
	}
	defer bundle.close()
	recorded := st.req.replay
	if ref := st.appendHistory(ctx, bundle, &core.VerifyRun{
		At: now, Group: recorded.Group, Command: recorded.Command, Sig: recorded.Sig, Tree: tree,
		Status: core.VerifyStale, Rerun: true,
	}); ref != nil {
		return nil, st.withWarnings(ref)
	}
	return &Response{
		Data:     &core.VerifyData{Exit: staleExit, Patch: dir, Tree: tree, Status: core.VerifyStale},
		Warnings: st.warnings, Exit: staleExit, PatchDir: dir, stale: reason,
	}, nil
}

// narrow cuts what the base controls and flags would allow down to what the
// recorded run had.
func (st *state) narrow(recorded *core.VerifyRun, env, share []string) (keptEnv, keptShare []string) {
	return st.narrowEnv(recorded.EnvAllowlist, env), st.narrowShare(recorded.Shared, share)
}

func (st *state) narrowEnv(recorded, now []string) (kept []string) {
	for _, name := range now {
		if hasName(recorded, name) {
			kept = append(kept, name)
		} else {
			st.differ("env " + name + " is allowed now but was not passed then, so it is withheld")
		}
	}
	for _, name := range recorded {
		if !hasName(kept, name) {
			st.differ("env " + name + " was passed then and is not now (to record a run that passes it, " +
				"run verdict verify --env-allowlist " + name + " without --rerun)")
		}
	}
	return kept
}

func (st *state) narrowShare(recorded, now []string) (kept []string) {
	for _, dir := range now {
		if slices.Contains(recorded, dir) {
			kept = append(kept, dir)
		} else {
			st.differ("verify.share lists " + dir + " now but the recorded run did not share it, so it is withheld")
		}
	}
	return kept
}

// notePosture records how a replay's wrapper and shares differ from the
// record's; broader ones were refused or withheld before this.
func (st *state) notePosture(sb *sandbox) {
	recorded := st.req.replay
	if recorded == nil {
		return
	}
	if sb.name() != recorded.SandboxMechanism {
		st.differ("sandbox was " + mechanismName(recorded.SandboxMechanism) + " then and is " + mechanismName(sb.name()) + " now")
	}
	if recorded.SandboxUnixSockets && !sb.unixSockets() {
		st.differ("unix sockets were open then and are not now")
	}
	now := sharedRels(st.shared)
	for _, dir := range recorded.Shared {
		if !slices.Contains(now, dir) {
			st.differ(dir + " was shared then and is not now")
		}
	}
}

func mechanismName(mechanism string) string {
	if mechanism == "" {
		return "none"
	}
	return mechanism
}

func (st *state) differ(what string) {
	st.differs = append(st.differs, what)
	st.warn("posture differs from the recorded run: " + what)
}

// hasName matches environment names as the platform does.
func hasName(names []string, name string) bool {
	windows := runtime.GOOS == "windows"
	return slices.ContainsFunc(names, func(n string) bool { return envKey(n, windows) == envKey(name, windows) })
}
