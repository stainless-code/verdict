package scaffold

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/cli"
	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	initcore "github.com/stainless-code/verdict/internal/core/init"
	"github.com/stainless-code/verdict/internal/gitcmd"
	"github.com/stainless-code/verdict/internal/readcommon"
)

const (
	defaultPreset    = "standard"
	defaultAgentName = "claude"
	ciNone           = "none"
	pickerIntro      = "verdict init: three questions, Enter keeps the default.\n"
	presetLabel      = "preset"
	workflowLabel    = "ci workflow"
	triggerLabel     = "/verdict comment re-run?"
	agentLabel       = "agent"
)

// Picker is the guided `verdict init` session: the stream the answers come
// from, the stream the questions go to, whether both endpoints are terminals,
// and the two probes its defaults read. It resolves flags, not files — every
// answer lands in the same `flags` a `--preset`, `--ci`, `--comment-trigger`,
// or `--agent` argv populates, so a picked run writes the bytes the explicit
// invocation writes. The shipped CLI fills the seam from the real terminal; a
// test scripts every field, so grading needs neither a pseudo-terminal nor a
// network.
type Picker struct {
	In        io.Reader
	Out       io.Writer
	LookPath  func(string) (string, error)
	Remote    func(context.Context) (string, error)
	StdinTTY  bool
	StdoutTTY bool
}

func pickIfInteractive(ctx context.Context, r *cli.Runner, req *readcommon.Request, picker *Picker, f *flags) (int, bool) {
	if f.given || r.JSONMode {
		return 0, false
	}
	if picker == nil {
		picker = productionPicker(r, req)
	}
	if !picker.StdinTTY || !picker.StdoutTTY {
		return 0, false
	}
	picked, err := pickFlags(ctx, picker)
	if err != nil {
		return pickerFailed(ctx, r)
	}
	*f = picked
	return 0, false
}

func pickerFailed(ctx context.Context, r *cli.Runner) (int, bool) {
	if ctx.Err() != nil {
		return r.Canceled(ctx, "init")
	}
	fmt.Fprint(r.Diag, "init: aborted (nothing written)\n")
	return cli.ExitRefused, true
}

type pickAbortedError string

// Error is the sentinel's fixed text.
func (e pickAbortedError) Error() string { return string(e) }

var errPickAborted error = pickAbortedError("init picker: input closed")

func pickFlags(ctx context.Context, p *Picker) (flags, error) {
	ask := &asker{in: bufio.NewReader(p.In), out: p.Out}
	seen := detect(ctx, p)
	fmt.Fprint(ask.out, pickerIntro)
	f := flags{preset: defaultPreset}
	if err := askPreset(ctx, ask, &f); err != nil {
		return f, err
	}
	if err := askSetup(ctx, ask, seen, &f); err != nil {
		return f, err
	}
	if ref := scopedFlagError(&f); ref != nil {
		return flags{preset: defaultPreset}, errPickAborted
	}
	return f, nil
}

func askPreset(ctx context.Context, ask *asker, f *flags) error {
	preset, err := ask.value(ctx, presetLabel, defaultPreset, initcore.PresetValues())
	if err != nil {
		return err
	}
	f.preset = preset
	return nil
}

func askSetup(ctx context.Context, ask *asker, seen detection, f *flags) error {
	ci, err := askWorkflow(ctx, ask, seen)
	if err != nil {
		return err
	}
	f.ci = ci
	if ci == "" {
		return nil
	}
	if ci == providerGithub {
		if err := askTrigger(ctx, ask, f); err != nil {
			return err
		}
	}
	return askAgent(ctx, ask, seen, f)
}

func askWorkflow(ctx context.Context, ask *asker, seen detection) (string, error) {
	values := append([]string{ciNone}, initcore.ProviderNames()...)
	choice, err := ask.value(ctx, workflowLabel, seen.ciDefault(), values)
	if err != nil {
		return "", err
	}
	if choice == ciNone {
		return "", nil
	}
	return choice, nil
}

func askTrigger(ctx context.Context, ask *asker, f *flags) error {
	choice, err := ask.value(ctx, triggerLabel, "n", []string{"y", "n"})
	if err != nil {
		return err
	}
	f.commentTrigger = choice == "y"
	return nil
}

func askAgent(ctx context.Context, ask *asker, seen detection, f *flags) error {
	if len(seen.agents) == 0 {
		return nil
	}
	choice, err := ask.value(ctx, agentLabel, seen.agents[0], seen.agents)
	if err != nil {
		return err
	}
	f.agent = choice
	return nil
}

type asker struct {
	in  *bufio.Reader
	out io.Writer
}

func (a *asker) value(ctx context.Context, label, def string, values []string) (string, error) {
	for {
		answer, err := a.ask(ctx, label, def, values)
		if err != nil {
			return "", err
		}
		if answer == "" {
			return def, nil
		}
		if slices.Contains(values, answer) {
			return answer, nil
		}
		a.reask(values, def)
	}
}

func (a *asker) ask(ctx context.Context, label, def string, values []string) (string, error) {
	fmt.Fprintf(a.out, "%s (%s) [%s]: ", label, strings.Join(values, "|"), def)
	line, err := a.line(ctx)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

func (a *asker) reask(values []string, def string) {
	fmt.Fprintf(a.out, "choose one of %s, or press Enter for %s\n",
		strings.Join(values, "|"), def)
}

func (a *asker) line(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	type answer struct {
		err  error
		line string
	}
	answers := make(chan answer, 1)
	go func() {
		line, err := a.in.ReadString('\n')
		answers <- answer{line: line, err: err}
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case got := <-answers:
		if got.line == "" && got.err != nil {
			return "", errPickAborted
		}
		return strings.TrimRight(got.line, "\r\n"), nil
	}
}

type detection struct {
	host   string
	agents []string
}

func detect(ctx context.Context, p *Picker) detection {
	var seen detection
	if p.Remote != nil {
		if remote, err := p.Remote(ctx); err == nil {
			seen.host = hostFromRemote(remote)
		}
	}
	seen.agents = installedAgents(p.LookPath)
	return seen
}

func (d detection) ciDefault() string {
	if _, ok := initcore.LookupCI(d.host); ok {
		return d.host
	}
	return ciNone
}

func installedAgents(look func(string) (string, error)) []string {
	if look == nil {
		return nil
	}
	var found []string
	for _, row := range agentcatalog.All() {
		if row.Launch == nil || row.Launch.Binary == "" || row.Launch.KeyEnv == "" {
			continue
		}
		if _, err := look(row.Launch.Binary); err == nil {
			found = append(found, row.Name)
		}
	}
	return found
}

func hostFromRemote(remote string) string {
	host := strings.ToLower(remoteHost(strings.TrimSpace(remote)))
	switch {
	case host == "github.com":
		return providerGithub
	case strings.Contains(host, "gitlab"):
		return "gitlab"
	case strings.Contains(host, "forgejo") || host == "codeberg.org":
		return "forgejo"
	default:
		return ""
	}
}

func remoteHost(remote string) string {
	if rest, ok := cutScheme(remote); ok {
		return cutAuthority(rest)
	}
	if _, after, ok := strings.Cut(remote, "@"); ok {
		host, _, _ := strings.Cut(after, ":")
		return host
	}
	host, _, _ := strings.Cut(remote, "/")
	return host
}

func cutScheme(remote string) (string, bool) {
	_, rest, ok := strings.Cut(remote, "://")
	return rest, ok
}

func cutAuthority(rest string) string {
	authority, _, _ := strings.Cut(rest, "/")
	if _, after, ok := strings.Cut(authority, "@"); ok {
		authority = after
	}
	host, _, _ := strings.Cut(authority, ":")
	return host
}

func productionPicker(r *cli.Runner, req *readcommon.Request) *Picker {
	return &Picker{
		In:        os.Stdin,
		Out:       r.Diag,
		LookPath:  exec.LookPath,
		Remote:    gitRemote(req.RepoRoot),
		StdinTTY:  cli.IsTerminal(os.Stdin),
		StdoutTTY: cli.IsTerminal(os.Stdout),
	}
}

func gitRemote(repoRoot string) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		res, err := (coreexec.Runner{OutputCap: coreexec.FetchOutputCap}).Run(ctx, &core.Command{
			Argv: gitcmd.Argv(repoRoot, "remote", "get-url", "origin"), Env: gitcmd.Env(nil),
		})
		if err != nil {
			return "", fmt.Errorf("read the origin remote: %w", err)
		}
		if res.ExitCode != 0 {
			return "", res.ExitFailure("git")
		}
		return res.Stdout, nil
	}
}
