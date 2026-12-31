// Package demo is the demo verb's CLI adapter: argv parsing, the caller's
// repository probe, the PATH and environment injection, human rendering of the
// review record produced, envelope rendering, and exit mapping. Domain logic
// lives in internal/core/demo.
//
// The adapter owns the two process facts the service may not read itself: the
// checkout the operator stands in, and the ordered child environment the agent
// inherits. It also owns the human layout — the review body is the only thing
// on stdout, so every composed verb's progress line goes to stderr.
package demo

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/stainless-code/verdict/internal/cli"
	"github.com/stainless-code/verdict/internal/core"
	democore "github.com/stainless-code/verdict/internal/core/demo"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	runcore "github.com/stainless-code/verdict/internal/core/run"
	"github.com/stainless-code/verdict/internal/readcommon"
)

const (
	verb            = "demo"
	agentFlag       = "--agent"
	keepFlag        = "--keep"
	shellFlag       = "--allow-agent-shell"
	timeoutFlag     = "--timeout"
	toolingFlag     = "--allow-agent-tooling"
	flagSeparator   = "--"
	flagAssign      = "="
	codeMissingTool = "missing-tool"
	msgUnknownFlag  = "unknown flag '%s' for demo (want --agent <name>, --keep, --timeout <secs>, " +
		"--allow-agent-tooling, --allow-agent-shell, --json)"
	msgEmptyAgent   = "flag '--agent' needs a value (want a name from the agent catalog)"
	msgEmptyTimeout = "flag '--timeout' needs a value (want a positive number of seconds)"
	msgTooMany      = "demo takes one <public-github-pr-url> positional, not %d (want %s)"
	urlShape        = "https://github.com/<owner>/<repo>/pull/<n>"
)

type flags struct {
	target       string
	agent        string
	timeout      string
	keep         bool
	agentTooling bool
	agentShell   bool
}

// Run executes `demo [<public-github-pr-url>] [--agent <name>] [--keep]
// [--timeout <secs>] [--allow-agent-tooling] [--allow-agent-shell] [--json]`,
// returning the process exit code.
func Run(ctx context.Context, r *cli.Runner, args []string, req readcommon.Request) int {
	r.Human = r.Diag
	f, code, done := parseFlags(r, args)
	if done {
		return code
	}
	r.Rentry = rentry(f.target, f.agent)
	r.Rentry += f.optIns()
	if code, done := r.Canceled(ctx, verb); done {
		return code
	}
	_, policy, ref := runcore.Personal(req.Env)
	if ref != nil {
		return refuse(r, ref)
	}
	request := demoRequest(ctx, r, &req, f)
	request.SpendPolicy = policy
	resp, ref := democore.Run(ctx, request)
	if ref != nil {
		return refuse(r, ref)
	}
	r.Warnings = resp.Warnings
	if r.JSONMode {
		r.Emit(verb, resp.Repo, resp.Pr, resp.At, resp.Next, resp.Warnings, core.Wire(resp.Data))
		return cli.ExitOK
	}
	renderHuman(r, resp)
	return cli.ExitOK
}

func (f *flags) optIns() string {
	var out strings.Builder
	for _, optIn := range []struct {
		flag string
		set  bool
	}{{toolingFlag, f.agentTooling}, {shellFlag, f.agentShell}} {
		if optIn.set {
			out.WriteString(" " + optIn.flag)
		}
	}
	return out.String()
}

func parseFlags(r *cli.Runner, args []string) (flags, int, bool) {
	var f flags
	var positionals []string
	for i := 0; i < len(args); i++ {
		next, code, done := parseToken(r, &f, args, i, &positionals)
		if done {
			return f, code, true
		}
		i = next
	}
	return finishFlags(r, &f, positionals)
}

func parseToken(
	r *cli.Runner, f *flags, args []string, i int, positionals *[]string,
) (next, code int, done bool) {
	a := args[i]
	switch {
	case a == agentFlag || strings.HasPrefix(a, agentFlag+flagAssign):
		v, next, code, done := parseValueToken(r, args, i, agentFlag, "<name>", msgEmptyAgent)
		if !done {
			f.agent = v
		}
		return next, code, done
	case a == timeoutFlag || strings.HasPrefix(a, timeoutFlag+flagAssign):
		v, next, code, done := parseValueToken(r, args, i, timeoutFlag, "<secs>", msgEmptyTimeout)
		if !done {
			f.timeout = v
		}
		return next, code, done
	case f.takeSwitch(a):
	case a == flagSeparator:
		*positionals = append(*positionals, args[i+1:]...)
		return len(args), 0, false
	case strings.HasPrefix(a, "-"):
		return i, r.ReportUsage(&cli.UsageError{Message: core.Msgf(msgUnknownFlag, a)}), true
	default:
		*positionals = append(*positionals, a)
	}
	return i, 0, false
}

func (f *flags) takeSwitch(a string) bool {
	switch a {
	case keepFlag:
		f.keep = true
	case toolingFlag:
		f.agentTooling = true
	case shellFlag:
		f.agentShell = true
	default:
		return false
	}
	return true
}

func parseValueToken(
	r *cli.Runner, args []string, i int, name, operand, emptyMsg string,
) (value string, next, code int, done bool) {
	if a := args[i]; a == name {
		v, n, u := cli.FlagValue(args, i, a, operand)
		if u != nil {
			return "", i, r.ReportUsage(u), true
		}
		if v == "" || strings.HasPrefix(v, flagSeparator) {
			return "", i, r.ReportUsage(&cli.UsageError{Message: core.Msgf("%s", emptyMsg)}), true
		}
		return v, n, 0, false
	}
	v := strings.TrimPrefix(args[i], name+flagAssign)
	if v == "" {
		return "", i, r.ReportUsage(&cli.UsageError{Message: core.Msgf("%s", emptyMsg)}), true
	}
	return v, i, 0, false
}

func finishFlags(r *cli.Runner, f *flags, positionals []string) (flags, int, bool) {
	if len(positionals) > 1 {
		return *f, r.ReportUsage(&cli.UsageError{
			Message: core.Msgf(msgTooMany, len(positionals), urlShape),
		}), true
	}
	if len(positionals) == 1 {
		f.target = positionals[0]
	}
	return *f, 0, false
}

func demoRequest(ctx context.Context, r *cli.Runner, req *readcommon.Request, f flags) *democore.Request {
	callerRoot := ""
	if root, err := readcommon.RepoRoot(ctx); err == nil {
		callerRoot = root
	}
	checkout := ""
	if f.target == "" {
		checkout = callerRoot
	}
	out := &democore.Request{
		Target:         f.target,
		Agent:          f.agent,
		TimeoutRaw:     f.timeout,
		Checkout:       checkout,
		CallerRoot:     callerRoot,
		LookPath:       exec.LookPath,
		Commander:      coreexec.Runner{OutputCap: coreexec.FetchOutputCap, MissingTool: true},
		AgentCommander: coreexec.Watchdog{},
		Environ:        os.Environ(),
		Human:          r.Human,
		Diag:           r.Diag,
		Warnings:       append([]string{}, r.Warnings...),
		JSONMode:       r.JSONMode,
		Keep:           f.keep,
		SettingsPath:   cli.SettingsPath(req.Env["HOME"], req.Env["XDG_CONFIG_HOME"]),
		Effective:      r.Effective,

		AllowAgentTooling: f.agentTooling,
		AllowAgentShell:   f.agentShell,
	}
	out.ReadRequest = r.Read(*req, coreexec.Runner{OutputCap: coreexec.FetchOutputCap, MissingTool: true})
	return out
}

func renderHuman(r *cli.Runner, resp *democore.Response) {
	fmt.Fprintln(r.Out, resp.Header)
	if resp.Facts != "" {
		fmt.Fprintln(r.Out, "  "+resp.Facts)
	}
	fmt.Fprintln(r.Out)
	fmt.Fprint(r.Out, ensureNewline(resp.Body))
	if resp.TopologyAppended {
		fmt.Fprintln(r.Out)
		fmt.Fprintln(r.Out, resp.Topology)
	}
	fmt.Fprintln(r.Out)
	for i, step := range resp.Steps {
		if i == 0 {
			fmt.Fprintln(r.Out, "next:  "+step)
			continue
		}
		fmt.Fprintln(r.Out, "       "+step)
	}
	fmt.Fprintln(r.Out, bundleLine(resp))
}

func bundleLine(resp *democore.Response) string {
	if resp.Data == nil {
		return ""
	}
	if resp.Data.Kept {
		return "bundle: " + resp.Data.BundleDir + " (kept: --keep)"
	}
	return "bundle: " + resp.Data.BundleDir + " (removed; pass --keep to inspect)"
}

func ensureNewline(body string) string {
	if body == "" || strings.HasSuffix(body, "\n") {
		return body
	}
	return body + "\n"
}

func refuse(r *cli.Runner, ref *core.RefusalError) int {
	if ref.Code == codeMissingTool && !r.JSONMode {
		fmt.Fprintln(r.Diag, ref.Message)
		r.WriteRentry()
		return cli.ExitRefused
	}
	return r.RefuseTyped(ref)
}

func rentry(target, agent string) string {
	return "verdict demo " + urlOrPlaceholder(target) + agentFlag + " " + agentOrPlaceholder(agent)
}

func urlOrPlaceholder(target string) string {
	if target == "" {
		return ""
	}
	return target + " "
}

func agentOrPlaceholder(agent string) string {
	if agent == "" {
		return "<name>"
	}
	return agent
}
