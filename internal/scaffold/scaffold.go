// Package scaffold is the init verb's CLI adapter: argv parsing, the guided
// interactive picker, the stdin confirm seam, one call into the initcore
// service, envelope rendering, and exit mapping. Domain logic — the preset
// matrix, control-file writes, and check-tree validation — lives in
// internal/core/init.
package scaffold

import (
	"bufio"
	"context"
	"os"
	"strings"

	"github.com/stainless-code/verdict/internal/cli"
	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	initcore "github.com/stainless-code/verdict/internal/core/init"
	"github.com/stainless-code/verdict/internal/readcommon"
)

// Run executes
// `init [--preset <chill|standard|strict>] [--ci github|forgejo|gitlab
// [--agent <name>] [--key-secret <NAME>] [--print] [--comment-trigger]]
// [--yes] [--force] [--json]`, returning the process exit code.
func Run(ctx context.Context, r *cli.Runner, args []string, req readcommon.Request) int {
	return run(ctx, r, args, &req, nil)
}

func run(ctx context.Context, r *cli.Runner, args []string, req *readcommon.Request, picker *Picker) int {
	r.Repo, r.Pr = "", ""
	flags, code, done := parseFlags(r, args)
	if done {
		return code
	}
	return runResolved(ctx, r, req, picker, flags)
}

func runResolved(ctx context.Context, r *cli.Runner, req *readcommon.Request, picker *Picker, flags flags) int {
	if code, done := pickIfInteractive(ctx, r, req, picker, &flags); done {
		return code
	}
	if code, done := revalidate(r, &flags); done {
		return code
	}
	r.Rentry = flags.rentry(r.JSONMode)
	if code, done := r.Canceled(ctx, "init"); done {
		return code
	}
	return runService(ctx, r, req, flags)
}

func runService(ctx context.Context, r *cli.Runner, req *readcommon.Request, flags flags) int {
	resp, ref := initcore.Run(ctx, initRequest(r, req, flags))
	if ref != nil {
		if ref.Code == initcore.CodeNeedsConfirm {
			if initcore.YesHelps(ref) {
				flags.yes = true
			} else {
				flags.print = true
			}
			r.Rentry = flags.rentry(r.JSONMode)
		}
		return r.RefuseTyped(ref)
	}
	r.Warnings = resp.Warnings
	if resp.ExitCode != 0 {
		return resp.ExitCode
	}
	r.Emit("init", "", "", resp.At, resp.Next,
		resp.Warnings, resp.Data.Wire())
	return cli.ExitOK
}

func revalidate(r *cli.Runner, f *flags) (int, bool) {
	if u := scopedFlagError(f); u != nil {
		return r.ReportUsage(u), true
	}
	return 0, false
}

func initRequest(r *cli.Runner, req *readcommon.Request, f flags) *initcore.Request {
	out := &initcore.Request{
		Preset:         f.preset,
		CI:             f.ci,
		Agent:          f.agent,
		KeySecret:      f.keySecret,
		Yes:            f.yes,
		Force:          f.force,
		Interactive:    !r.JSONMode && cli.IsTerminal(os.Stdin),
		Print:          f.print,
		CommentTrigger: f.commentTrigger,
		Machine:        r.JSONMode,
		Human:          r.Human,
		Diag:           r.Diag,
		ReadAnswer:     readAnswer,
	}
	out.ReadRequest = r.Read(*req, coreexec.Runner{OutputCap: coreexec.FetchOutputCap, MissingTool: true})
	return out
}

func readAnswer() string {
	rd := bufio.NewReader(os.Stdin)
	line, err := rd.ReadString('\n')
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(line, "\n")
}

type flags struct {
	preset         string
	ci             string
	agent          string
	keySecret      string
	yes            bool
	force          bool
	print          bool
	commentTrigger bool
	given          bool
}

func (f flags) rentry(machine bool) string {
	argv := []string{"verdict init", flagPreset, f.preset}
	for _, given := range []struct{ name, value string }{
		{flagCI, f.ci}, {flagAgent, f.agent}, {flagKeySecret, f.keySecret},
	} {
		if given.value != "" {
			argv = append(argv, given.name, given.value)
		}
	}
	for _, given := range []struct {
		name string
		on   bool
	}{
		{flagCommentTrigger, f.commentTrigger},
		{flagPrint, f.print},
		{flagYes, f.yes},
		{flagForce, f.force},
		{"--json", machine},
	} {
		if given.on {
			argv = append(argv, given.name)
		}
	}
	return strings.Join(argv, " ")
}

const (
	flagPreset         = "--preset"
	flagCI             = "--ci"
	flagAgent          = "--agent"
	flagKeySecret      = "--key-secret"
	flagCommentTrigger = "--comment-trigger"
	flagPrint          = "--print"
	flagYes            = "--yes"
	flagForce          = "--force"
	providerGithub     = "github"
)

func parseFlags(r *cli.Runner, args []string) (flags, int, bool) {
	f := flags{preset: "standard"}
	for i := 0; i < len(args); {
		next, u, handled := parseOne(args, i, &f)
		if u != nil {
			return f, r.ReportUsage(u), true
		}
		if !handled {
			return f, r.ReportUsage(unknownInitFlag(args[i])), true
		}
		i = next
	}
	if u := scopedFlagError(&f); u != nil {
		return f, r.ReportUsage(u), true
	}
	return f, 0, false
}

func unknownInitFlag(name string) *cli.UsageError {
	return &cli.UsageError{Message: core.Msgf(
		"unknown flag '%s' for init (want --preset <chill|standard|strict>, "+
			"--ci %s, --agent <name>, --key-secret <NAME>, "+
			flagCommentTrigger+", --print, --yes, --force, --json)", name, initcore.CIValues())}
}

func selectionFlag(token string) bool {
	name, _, _ := strings.Cut(token, "=")
	switch name {
	case flagPreset, flagCI, flagAgent, flagKeySecret, flagCommentTrigger,
		flagPrint, flagYes, "-y", flagForce:
		return true
	default:
		return false
	}
}

func parseOne(args []string, i int, f *flags) (int, *cli.UsageError, bool) {
	a := args[i]
	if selectionFlag(a) {
		f.given = true
	}
	switch a {
	case flagPrint:
		f.print = true
	case flagCommentTrigger:
		f.commentTrigger = true
	case flagYes, "-y":
		f.yes = true
	case flagForce:
		f.force = true
	default:
		if name, value, ok := strings.Cut(a, "="); ok {
			if u, known := equalFlag(name, value, f); known {
				return i + 1, u, true
			}
		}
		return parseValueFlag(args, i, f)
	}
	return i + 1, nil, true
}

func equalFlag(name, value string, f *flags) (u *cli.UsageError, known bool) {
	switch name {
	case flagPreset:
		return storeEqual(value, name, "chill|standard|strict", &f.preset), true
	case flagCI:
		return storeEqual(value, name, initcore.CIValues(), &f.ci), true
	case flagAgent:
		return storeEqual(value, name, "<name>", &f.agent), true
	case flagKeySecret:
		return storeEqual(value, name, "<NAME>", &f.keySecret), true
	default:
		return nil, false
	}
}

func storeEqual(value, name, want string, dst *string) *cli.UsageError {
	if value == "" {
		return cli.MissingValue(name, want)
	}
	*dst = value
	return nil
}

func parseValueFlag(args []string, i int, f *flags) (int, *cli.UsageError, bool) {
	switch args[i] {
	case flagPreset:
		return flagValue(args, i, flagPreset, "chill|standard|strict", &f.preset)
	case flagCI:
		return flagValue(args, i, flagCI, initcore.CIValues(), &f.ci)
	case flagAgent:
		return flagValue(args, i, flagAgent, "<name>", &f.agent)
	case flagKeySecret:
		return flagValue(args, i, flagKeySecret, "<NAME>", &f.keySecret)
	}
	return i, nil, false
}

func flagValue(args []string, i int, name, want string, dst *string) (int, *cli.UsageError, bool) {
	v, next, u := cli.FlagValue(args, i, name, want)
	if u != nil {
		return i, u, true
	}
	if u := storeEqual(v, name, want, dst); u != nil {
		return i, u, true
	}
	return next + 1, nil, true
}

func scopedFlagError(f *flags) *cli.UsageError {
	if f.ci == "" {
		return unscopeError(f)
	}
	if _, ok := initcore.LookupCI(f.ci); !ok {
		return &cli.UsageError{Message: core.Msgf(
			"unknown --ci '%s' for init (want %s)", f.ci, initcore.CIValues())}
	}
	if f.commentTrigger && f.ci != providerGithub {
		return &cli.UsageError{Message: flagCommentTrigger + " needs --ci github: " +
			"the /verdict trigger is a GitHub issue comment"}
	}
	return nil
}

func unscopeError(f *flags) *cli.UsageError {
	if f.commentTrigger {
		return &cli.UsageError{Message: flagCommentTrigger + " needs --ci github"}
	}
	for _, scoped := range []struct {
		name  string
		given bool
	}{{flagAgent, f.agent != ""}, {flagKeySecret, f.keySecret != ""}, {flagPrint, f.print}} {
		if scoped.given {
			return &cli.UsageError{Message: core.Msgf("%s needs --ci %s", scoped.name, initcore.CIValues())}
		}
	}
	return nil
}
