// Command verdict is the only front door: it owns every verb, every usage
// error, and the arity matrix.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"

	"github.com/stainless-code/verdict/internal/cli"
	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	journalcore "github.com/stainless-code/verdict/internal/core/journal"
	"github.com/stainless-code/verdict/internal/core/upgrade"
	"github.com/stainless-code/verdict/internal/dashboard"
	drainverb "github.com/stainless-code/verdict/internal/drain"
	"github.com/stainless-code/verdict/internal/egress"
	"github.com/stainless-code/verdict/internal/fetch"
	"github.com/stainless-code/verdict/internal/provenance"
	"github.com/stainless-code/verdict/internal/prwait"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/ready"
	"github.com/stainless-code/verdict/internal/schemacheck"
	"github.com/stainless-code/verdict/internal/serve"
	"github.com/stainless-code/verdict/internal/target"
	"github.com/stainless-code/verdict/internal/threads"
)

var version string

const envHome = "HOME"

const (
	verbSkill     = "skill"
	verbDoctor    = "doctor"
	verbACP       = "acp"
	verbLSP       = "lsp"
	verbMCP       = "mcp"
	verbDashboard = "dashboard"
)

func main() {
	//nolint:forbidigo // GO-LAYOUT-02: main is the only os.Exit caller by design
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, os.Getenv, os.ReadFile))
}

//nolint:revive // the hidden transport dispatch adds one branch to the front door
func run(args []string, stdout, stderr *os.File, getenv func(string) string, readFile func(string) ([]byte, error)) int {
	if code, ok := dispatchHidden(args, stderr); ok {
		return code
	}
	provenance.SetBuildVersion(strings.TrimPrefix(version, "v"))
	if len(args) > 0 && args[0] == verbMCP {
		return runMCP(args[1:], stdout, stderr, getenv, readFile)
	}
	if done := handleMetaFlags(args, stdout, readFile); done {
		return cli.ExitOK
	}
	if block, ok := verbHelp(args); ok {
		fmt.Fprint(stdout, block)
		return cli.ExitOK
	}
	root := exeRoot()
	stripped, forces, uerr, ref := cli.StripGlobal(args)
	failed := uerr != nil || ref != nil
	cmd, repo, pr, rest := splitCommand(stripped)
	env := envMap(getenv)
	uverb := usageVerbFor(cmd, repo)
	if failed {
		cmd, repo, pr = envelopeTarget(args)
	}
	r := newRunner(cmd, repo, pr, stdout, stderr, getenv)
	r.Verb = uverb
	defer r.Flush()
	peekJSONMode(r, args)
	if failed {
		return reportStripFailure(r, env, readFile, uerr, ref)
	}
	if code, bad := checkHostFlags(r, forces, env, readFile, cmd, repo, pr, rest); bad {
		return code
	}
	tgt := resolveTarget(cmd, repo, pr, rest, env, getenv)
	r.Repo, r.Pr = tgt.Repo, tgt.Pr
	if code, done := gateInvocation(r, uverb, &tgt, forces, env, readFile, stderr); done {
		return code
	}
	return dispatch(cmd, r, &tgt, root, env, forces, args, stderr, readFile)
}

func gateInvocation(
	r *cli.Runner, verb string, tgt *target.Resolved, forces *cli.GlobalForces, env map[string]string,
	readFile func(string) ([]byte, error), stderr *os.File,
) (code int, done bool) {
	if ref := tgt.Refusal; ref != nil && (ref.Code == core.CodeTargetUnresolved || ref.Code == cli.CodeCanceled) {
		return refuseEarly(r, verb, ref, forces, env, readFile, stderr), true
	}
	if tgt.Refusal == nil && invocationArityUsage(r.Cmd, tgt.Repo, tgt.Pr, tgt.Rest) {
		fmt.Fprint(stderr, usageText())
		return cli.ExitUsage, true
	}
	return settleInvocation(r, tgt, forces, env, readFile, stderr)
}

func settleInvocation(
	r *cli.Runner, tgt *target.Resolved, forces *cli.GlobalForces, env map[string]string,
	readFile func(string) ([]byte, error), stderr *os.File,
) (code int, done bool) {
	if code, done := resolveRunnerPrefs(r, env, readFile); done {
		return code, true
	}
	if err := cli.ApplyGlobalForces(r, forces, noColorForFallback(r, env)); err != nil {
		r.RouteHuman()
		return r.Refuse(err), true
	}
	if tgt.Refusal != nil {
		r.RouteHuman()
		return r.Refuse(tgt.Refusal), true
	}
	if tgt.Note != "" && !r.JSONMode {
		fmt.Fprintln(stderr, tgt.Note)
	}
	return 0, false
}

func refuseEarly(
	r *cli.Runner, verb string, ref *core.RefusalError, forces *cli.GlobalForces,
	env map[string]string, readFile func(string) ([]byte, error), stderr *os.File,
) int {
	if code, failed := prepareRender(r, forces, env, readFile); failed {
		return code
	}
	r.RouteHuman()
	code := r.RefuseExit(ref, cli.ExitUsage)
	if !r.JSONMode && ref.Code == core.CodeTargetUnresolved {
		fmt.Fprintln(stderr, usageLine(verb))
	}
	return code
}

func usageVerbFor(cmd, repo string) string {
	if cmd == cmdThreads && repo == subverbResolve {
		return threadsResolve
	}
	return cmd
}

func usageLine(verb string) string {
	for line := range strings.SplitSeq(verbUsage(verb), "\n") {
		if strings.Contains(line, "<owner/repo>") {
			return "usage: verdict " + strings.Join(strings.Fields(line), " ")
		}
	}
	return "usage: verdict " + verb + " <owner/repo> <pr> [opts]"
}

func handleMetaFlags(args []string, stdout *os.File, readFile func(string) ([]byte, error)) bool {
	if len(args) > 0 && (args[0] == flagShortHelp || args[0] == flagHelp) {
		fmt.Fprint(stdout, usageText())
		return true
	}
	if len(args) > 0 && args[0] == "--version" {
		if v := strings.TrimPrefix(version, "v"); v != "" {
			fmt.Fprintln(stdout, v)
			return true
		}
		fmt.Fprintln(stdout, versionOf(exeRoot(), readFile))
		return true
	}
	return false
}

func peekJSONMode(r *cli.Runner, args []string) {
	r.JSONPeeked = cli.PeekJSON(args)
	if r.JSONPeeked {
		r.JSONMode = true
	}
}

func noColorForFallback(r *cli.Runner, env map[string]string) bool {
	if r.EnvNoColor {
		return true
	}
	if _, set := env["NO_COLOR"]; !set && r.JSONMode {
		return true
	}
	return false
}

func dispatchHidden(args []string, stderr *os.File) (code int, ok bool) {
	if len(args) == 0 {
		return 0, false
	}
	switch args[0] {
	case upgrade.HelperCommand:
		return upgrade.RunHelper(context.Background(), args[1:], stderr), true
	case schemacheck.Command:
		return schemacheck.Run(args[1:], stderr), true
	case egress.RelayFlag:
		return egress.Relay(args[1:], stderr), true
	default:
		return 0, false
	}
}

type readHandler func(context.Context, *cli.Runner, []string, readcommon.Request) int

const cmdFetchLocal = "fetch-local"

const (
	cmdFetch  = "fetch"
	cmdReady  = "ready"
	cmdPRWait = "pr-wait"
	cmdDrain  = "drain"
)

const (
	cmdThreads     = "threads"
	subverbResolve = "resolve"
	threadsResolve = cmdThreads + " " + subverbResolve
)

const flagPrefix = "-"

const cmdDemo = "demo"

var repoFreeVerbs = map[string]bool{verbDoctor: true, verbSkill: true, cmdDemo: true}

func shutdownSignalContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

func dispatch(
	cmd string, r *cli.Runner, tgt *target.Resolved, root string, env map[string]string,
	forces *cli.GlobalForces, args []string, stderr *os.File,
	readFile func(string) ([]byte, error),
) int {
	repo, pr, rest := tgt.Repo, tgt.Pr, tgt.Rest
	r.RouteHuman()
	ctx, stop := shutdownSignalContext()
	defer stop()
	ctx = core.WithHost(ctx, tgt.Host)
	if htmlInvocation(cmd, rest) {
		return serve.RunHTML(ctx, r, rest, cliVersion(root, readFile))
	}
	switch cmd {
	case "upgrade":
		return runUpgrade(ctx, r, rest, env)
	case "uninstall":
		return runUninstall(ctx, r, rest, env)
	case "serve":
		return serve.Run(ctx, r, rest, serve.Request{Version: cliVersion(root, readFile), Env: env, InstallRoot: root})
	case verbDashboard:
		return dashboard.Run(ctx, r, rest, dashboard.Request{
			In: os.Stdin, Term: os.Getenv("TERM"), Version: cliVersion(root, readFile),
		})
	case verbACP:
		return runACP(ctx, r, rest, cliVersion(root, readFile))
	case verbLSP:
		return runLSP(ctx, r, rest, cliVersion(root, readFile), env)
	}
	repoRoot, code, ok := resolveRepoRoot(ctx, r, cmd)
	if !ok {
		return code
	}
	scan, restore := cli.InstallNextScanner(r)
	defer restore()
	return journalcore.Guard(&journalcore.Invocation{
		Verb:     cmd,
		Channel:  journalcore.ChannelCLI,
		RepoRoot: repoRoot,
		Pr:       pr,
		Env:      env,
		Argv:     args,
		Environ:  os.Environ(),
		Version:  cliVersion(root, readFile),
		Now:      r.Now,
		Warn:     r.Warn,
		Refusal:  r.RefusalCode,
		Warnings: func() int { return len(r.Warnings) },
		Next:     func() string { return scan.Next(r.JSONMode) },
	}, func() int {
		return dispatchVerb(ctx, cmd, r, repo, pr, root, repoRoot, env, forces, rest, stderr)
	})
}

func dispatchVerb(
	ctx context.Context, cmd string, r *cli.Runner, repo, pr, root, repoRoot string,
	env map[string]string, forces *cli.GlobalForces, rest []string, stderr *os.File,
) int {
	spec, ok := verbIndex[cmd]
	if !ok || spec.Run == nil {
		fmt.Fprintf(stderr, "%s\n", unknownCmdMessage(cmd))
		return cli.ExitUsage
	}
	return spec.Run(ctx, r, rest, readcommon.Request{
		Runtime: &core.Runtime{Env: env, Now: r.Now},
		Repo:    repo, Pr: pr, Forces: forces, Root: &root,
		RepoRoot: repoRoot,
	})
}

func resolveRepoRoot(ctx context.Context, r *cli.Runner, cmd string) (root string, code int, ok bool) {
	root, err := readcommon.RepoRoot(ctx)
	if err == nil {
		return root, 0, true
	}
	if exit, done := r.Canceled(ctx, cmd); done {
		return "", exit, false
	}
	if !repoFreeVerbs[cmd] {
		return "", r.Refuse(&cli.RefusalError{Code: "not-a-repo", Message: core.Msgf("%v", err)}), false
	}
	return ".", 0, true
}

func splitCommand(args []string) (cmd, repo, pr string, rest []string) {
	if len(args) == 0 {
		return "", "", "", args
	}
	cmd, args = args[0], args[1:]
	if noPositionalPair(cmd, args) {
		return cmd, "", "", args
	}
	if arityOf(cmd) == arityRepo {
		if len(args) > 0 && !strings.HasPrefix(args[0], flagPrefix) {
			repo, args = args[0], args[1:]
		}
		return cmd, repo, "", args
	}
	repo, pr, rest = splitPositionals(args)
	return cmd, repo, pr, rest
}

func noPositionalPair(cmd string, args []string) bool {
	return htmlInvocation(cmd, args) || arityOf(cmd) == arityBare || arityOf(cmd) == arityOptional
}

func splitPositionals(args []string) (repo, pr string, rest []string) {
	for i, a := range args {
		if a == flagSeparator || (i < 2 && strings.HasPrefix(a, flagPrefix)) {
			return repo, pr, append(rest, args[i:]...)
		}
		switch i {
		case 0:
			repo = a
		case 1:
			pr = a
		default:
			rest = append(rest, a)
		}
	}
	return repo, pr, rest
}

func newRunner(cmd, repo, pr string, stdout, stderr *os.File, getenv func(string) string) *cli.Runner {
	return cli.NewRunner(cmd, repo, pr, stdout, stderr, getenv)
}

func resolveRunnerPrefs(r *cli.Runner, env map[string]string, readFile func(string) ([]byte, error)) (int, bool) {
	prefs, ref := cli.ResolvePrefs(r, env, readFile)
	if ref != nil {
		r.Effective = cli.Defaults()
		r.RouteHuman()
		return r.Refuse(ref), true
	}
	r.Effective = prefs.Effective
	return 0, false
}

func reportStripFailure(
	r *cli.Runner, env map[string]string, readFile func(string) ([]byte, error),
	uerr *cli.UsageError, ref error,
) int {
	if code, done := resolveRunnerPrefs(r, env, readFile); done {
		return code
	}
	r.RouteHuman()
	if uerr != nil {
		return r.ReportUsage(uerr)
	}
	return r.Refuse(ref)
}

func envelopeTarget(args []string) (cmd, repo, pr string) {
	cmd, repo, pr, _ = splitCommand(args)
	if strings.HasPrefix(cmd, flagPrefix) {
		return "", "", ""
	}
	if strings.HasPrefix(repo, flagPrefix) {
		return cmd, "", ""
	}
	if strings.HasPrefix(pr, flagPrefix) {
		return cmd, repo, ""
	}
	return cmd, repo, pr
}

func exeRoot() string {
	exe, err := os.Executable()
	if err != nil {
		return "."
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return checkoutRoot(filepath.Dir(exe))
}

const checkoutDepth = 5

func checkoutRoot(dir string) string {
	root := dir
	for range checkoutDepth {
		if st, err := os.Stat(filepath.Join(root, "package.json")); err == nil && !st.IsDir() {
			return root
		}
		parent := filepath.Dir(root)
		if parent == root {
			break
		}
		root = parent
	}
	return dir
}

func envMap(getenv func(string) string) map[string]string {
	keys := []string{
		"HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "TMPDIR", "TMP", "TEMP", "NO_COLOR",
		"REVIEW_OUTPUT_FORMAT", "REVIEW_LAYOUT_COMPACT", "REVIEW_COLOR_MODE",
		"REVIEW_PUBLISH_DIAGRAMS_STRUCTURAL", "REVIEW_PUBLISH_DIAGRAMS_ANCHORED",
		"REVIEW_PUBLISH_FOOTER",
		"REVIEW_PUBLISH_ATTRIBUTION", "REVIEW_PUBLISH_ATTRIBUTION_TEXT",
		"REVIEW_PUBLISH_COPYRIGHT", "REVIEW_PUBLISH_LOGO", "REVIEW_PUBLISH_LOGO_URL",
		"REVIEW_PUBLISH_OVERVIEW", "REVIEW_PUBLISH_FIX_PROMPT", "REVIEW_MODEL",
		"REVIEW_MAX_BYTES", "REVIEW_BUDGET_USD", "REVIEW_PANEL",
		"REVIEW_STRICT_INPUT",
		"FORGEJO_HOST", "FORGEJO_TOKEN",
		"BITBUCKET_TOKEN", "BITBUCKET_USERNAME", "BITBUCKET_PASSWORD",
		"AZURE_DEVOPS_ORG", "AZURE_DEVOPS_EXT_PAT",
		"REVIEW_KB_MIN_JUDGED", "REVIEW_KB_MAX_FP_RATE",
		"VERDICT_INSTALL", "VERDICT_INSTALL_METHOD", "VERDICT_NPM_MANAGED",
		"VERDICT_MANAGED", "VERDICT_DOWNLOAD_URL", "VERDICT_COSIGN",
		"VERDICT_REQUIRE_SIGNATURE", "VERDICT_USAGE", "SHELL", "ZDOTDIR", "PATH",
		"APPDATA", "LOCALAPPDATA", "PNPM_HOME", "BUN_INSTALL",
		"CLAUDE_CONFIG_DIR", "CODEX_HOME", envCI,
		"NPM_CONFIG_PREFIX", "HOMEBREW_PREFIX",
	}
	env := make(map[string]string, len(keys)+len(hostEnv))
	for _, k := range slices.Concat(keys, hostEnv) {
		if v := getenv(k); v != "" {
			env[k] = v
		}
	}
	// Windows shells set USERPROFILE, not HOME. An unset home stays unset: any
	// stand-in, the working directory above all, would be read as the
	// operator's own.
	if env[envHome] == "" && runtime.GOOS == "windows" {
		if profile := getenv("USERPROFILE"); profile != "" {
			env[envHome] = profile
		}
	}
	return env
}

func cliVersion(root string, readFile func(string) ([]byte, error)) string {
	if v := strings.TrimPrefix(version, "v"); v != "" {
		return v
	}
	return versionOf(root, readFile)
}

func versionOf(root string, readFile func(string) ([]byte, error)) string {
	raw, err := readFile(filepath.Join(root, "package.json"))
	if err != nil {
		return core.VersionUnknown
	}
	var doc struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil || doc.Version == "" {
		return core.VersionUnknown
	}
	return doc.Version
}

func htmlInvocation(cmd string, args []string) bool {
	return cmd == "report" && len(args) > 0 && args[0] == "--html"
}

func invocationArityUsage(cmd, repo, pr string, args []string) bool {
	return arityUsage(cmd, repo, pr) && !htmlInvocation(cmd, args)
}

func resolveTarget(cmd, repo, pr string, rest []string, env map[string]string, getenv func(string) string) target.Resolved {
	if !takesTarget(cmd, rest) {
		return target.Resolved{Repo: repo, Pr: pr, Rest: rest}
	}
	if cmd == cmdThreads && repo == subverbResolve {
		return resolveSubverb(pr, rest, env, getenv)
	}
	return runResolver(cmd, repo, pr, rest, env, getenv)
}

func resolveSubverb(first string, rest []string, env map[string]string, getenv func(string) string) target.Resolved {
	repo, pr, tail := splitSubverb(first, rest)
	got := runResolver(threadsResolve, repo, pr, tail, env, getenv)
	if got.Refusal != nil {
		return got
	}
	got.Repo, got.Pr, got.Rest = subverbResolve, got.Repo, append([]string{got.Pr}, got.Rest...)
	return got
}

// envCI is set by every CI, GitLab's and GitHub's included.
const envCI = "CI"

var hostEnv = []string{"GITLAB_HOST", "GITLAB_API_HOST", "GITLAB_REPO", "GLAB_ENABLE_CI_AUTOLOGIN", "GITLAB_CI", "CI_SERVER_FQDN"}

func runResolver(verb, repo, pr string, rest []string, env map[string]string, getenv func(string) string) target.Resolved {
	targetEnv := maps.Clone(env)
	for _, name := range hostEnv {
		if v := getenv(name); v != "" {
			targetEnv[name] = v
		}
	}
	ctx, stop := shutdownSignalContext()
	defer stop()
	return target.Resolve(ctx, target.Deps{Commander: coreexec.Runner{}, RepoRoot: readcommon.RepoRoot}, &target.Request{
		Verb: verb, Repo: repo, Pr: pr, Rest: rest, RepoOnly: arityOf(verb) == arityRepo, Env: targetEnv,
		HostLookup: talksToHost(verb, rest), PrArg: prArgFor(verb),
	})
}

func prArgFor(verb string) string {
	fields := strings.Fields(usageLine(verb))
	if at := slices.Index(fields, "<owner/repo>"); at >= 0 && at+1 < len(fields) && strings.HasPrefix(fields[at+1], "<") {
		return fields[at+1]
	}
	return "<pr>"
}

func splitSubverb(first string, rest []string) (repo, pr string, tail []string) {
	return splitPositionals(append(nonEmpty(first), rest...))
}

func checkHostFlags(
	r *cli.Runner, forces *cli.GlobalForces, env map[string]string, readFile func(string) ([]byte, error),
	cmd, repo, pr string, rest []string,
) (code int, bad bool) {
	check, args, ok := hostFlagCheck(cmd, repo, pr, rest)
	if !ok {
		return 0, false
	}
	silent := &cli.Runner{Out: io.Discard, Human: io.Discard, Diag: io.Discard, Now: r.Now}
	if _, bad := check(silent, args); !bad {
		return 0, false
	}
	if code, failed := prepareRender(r, forces, env, readFile); failed {
		return code, true
	}
	return check(r, args)
}

func hostFlagCheck(cmd, repo, pr string, rest []string) (check func(*cli.Runner, []string) (int, bool), args []string, ok bool) {
	if !takesTarget(cmd, rest) {
		return nil, nil, false
	}
	verb, args := cmd, rest
	if cmd == cmdThreads && repo == subverbResolve {
		_, _, args = splitSubverb(pr, rest)
		verb = threadsResolve
	}
	if core.IsTargetURL(repo) {
		args = target.SpaceProviderFlag(args)
	}
	check, ok = hostFlagCheckers[verb]
	return check, args, ok && talksToHost(verb, args)
}

func prepareRender(
	r *cli.Runner, forces *cli.GlobalForces, env map[string]string, readFile func(string) ([]byte, error),
) (code int, failed bool) {
	r.Effective = cli.Defaults()
	if prefs, perr := cli.ResolvePrefs(r, env, readFile); perr == nil {
		r.Effective = prefs.Effective
	}
	if err := cli.ApplyGlobalForces(r, forces, noColorForFallback(r, env)); err != nil {
		r.RouteHuman()
		return r.Refuse(err), true
	}
	return 0, false
}

var hostFlagCheckers = map[string]func(*cli.Runner, []string) (int, bool){
	cmdFetch:       fetch.CheckFlags,
	cmdPRWait:      prwait.CheckFlags,
	cmdReady:       ready.CheckFlags,
	cmdThreads:     threads.CheckFlags,
	threadsResolve: threads.CheckResolveFlags,
	cmdDrain:       drainverb.CheckFlags,
}

func nonEmpty(s string) []string {
	if s == "" {
		return nil
	}
	return []string{s}
}

var hostVerbs = map[string]bool{
	cmdFetch: true, cmdPRWait: true, cmdReady: true, cmdThreads: true, threadsResolve: true,
}

func talksToHost(verb string, rest []string) bool {
	if verb == cmdDrain {
		at := slices.Index(rest, flagSeparator)
		if at < 0 {
			at = len(rest)
		}
		return slices.Contains(rest[:at], "--post")
	}
	return hostVerbs[verb]
}

func takesTarget(cmd string, rest []string) bool {
	if cmd == "" || cmd == cmdFetchLocal || noPositionalPair(cmd, rest) {
		return false
	}
	_, known := verbIndex[cmd]
	return known
}
