package contenttree

import (
	"context"
	"io"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/gitcmd"
	"github.com/stainless-code/verdict/internal/jq"
)

// outputCap bounds a git read that carries one id or an error line.
const outputCap = 64 << 10

// listCap bounds a path listing or a batch of ids.
const listCap = 256 << 20

// The git subcommands and flags used more than once.
const (
	cmdLsFiles    = "ls-files"
	cmdHashObject = "hash-object"
	cmdWorktree   = "worktree"
	flagZ         = "-z"
	nul           = "\x00"
)

// quiet is the configuration every git call here adds to the shared
// hook-free settings ([gitcmd.Env]): an irreversible line-ending conversion
// neither warns nor fails, so content git would clean is named, not
// refused. It rides GIT_CONFIG_COUNT, which outranks every config file. The
// operator's core.autocrlf and core.eol stay in force: the clean step
// ([Git.cleaned]) names content as their `git add` would. No call here runs
// a filter program: the clean step switches every driver off, the other
// hashing is --no-filters, and no call writes a working tree.
var quiet = []string{"core.safecrlf", "false"}

// hashStdin writes the bytes r yields as one blob, unfiltered.
func (g Git) hashStdin(ctx context.Context, r io.Reader) (string, error) {
	cmd := g.command("", cmdHashObject, "-w", "--no-filters", "--stdin")
	cmd.Stdin = r
	res, err := g.check(ctx, cmd)
	if err != nil {
		return "", err
	}
	return objectID(cmdHashObject, res.Stdout)
}

// run runs git against the throwaway index (none when index is empty) and
// turns a nonzero exit into an error naming git's reason.
func (g Git) run(ctx context.Context, index string, args ...string) (core.Result, error) {
	return g.check(ctx, g.command(index, args...))
}

// runEnv runs git with extra added to the environment and turns a nonzero
// exit into an error naming git's reason.
func (g Git) runEnv(ctx context.Context, extra []string, args ...string) (core.Result, error) {
	cmd := g.command("", args...)
	cmd.Env = append(cmd.Env, extra...)
	return g.check(ctx, cmd)
}

func (g Git) check(ctx context.Context, cmd *core.Command) (core.Result, error) {
	sub := gitcmd.Subcommand(cmd.Argv)
	res, err := g.capture(ctx, cmd)
	switch {
	case err != nil:
		return res, jq.Sealed("git "+sub, err)
	case res.ExitCode != 0:
		return res, jq.NewErrf("git %s exited %d: %s", sub, res.ExitCode, reason(res))
	case res.StdoutTruncated:
		return res, overCap(sub, cmd)
	}
	return res, nil
}

// exec runs git and leaves a nonzero exit for the caller to read.
func (g Git) exec(ctx context.Context, args ...string) (core.Result, error) {
	cmd := g.command("", args...)
	res, err := g.capture(ctx, cmd)
	if err != nil {
		return res, jq.Sealed("git "+args[0], err)
	}
	if res.StdoutTruncated {
		return res, overCap(args[0], cmd)
	}
	return res, nil
}

func overCap(sub string, cmd *core.Command) error {
	return jq.NewErrf("git %s printed more than %d bytes", sub, cmd.OutputCap)
}

// capture runs cmd and holds its stdout, up to cmd.OutputCap bytes, apart
// from its stderr: stdout is parsed, so a warning git prints must not reach it.
func (g Git) capture(ctx context.Context, cmd *core.Command) (core.Result, error) {
	out := &cappedBuffer{limit: cmd.OutputCap}
	res, err := g.stream(ctx, cmd, out)
	res.Stdout, res.StdoutTruncated = out.buf.String(), res.StdoutTruncated || out.over
	return res, err
}

// stream runs cmd with its stdout going to dst as it arrives. A failed write
// there is the error returned, ahead of how git then ended.
func (g Git) stream(ctx context.Context, cmd *core.Command, dst io.Writer) (core.Result, error) {
	sink := &stickyWriter{to: dst}
	cmd.StdoutSink = sink
	res, err := g.Cmdr.Run(ctx, cmd)
	if err == nil && !res.StdoutStreamed {
		_, _ = io.WriteString(sink, res.Stdout) //nolint:errcheck // a failure stays in sink.err
	}
	if sink.err != nil {
		return res, sink.err
	}
	return res, err //nolint:wrapcheck // callers seal it with the git subcommand
}

// stickyWriter keeps the first write error, which a commander reports only as
// the way the child ended.
type stickyWriter struct {
	to  io.Writer
	err error
}

// Write implements [io.Writer].
func (w *stickyWriter) Write(p []byte) (int, error) {
	n, err := w.to.Write(p)
	if err != nil && w.err == nil {
		w.err = jq.Sealed("write git's output", err)
	}
	return n, err //nolint:wrapcheck // io.Writer contract; stream seals the first one
}

// cappedBuffer keeps the first limit bytes and records that more arrived,
// accepting them so the child still finishes.
type cappedBuffer struct {
	buf   strings.Builder
	limit int
	over  bool
}

// Write implements [io.Writer].
func (b *cappedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if room := b.limit - b.buf.Len(); n > room {
		p, b.over = p[:max(room, 0)], true
	}
	b.buf.Write(p)
	return n, nil
}

// command builds the hook-free `git -C <root> args...` ([gitcmd.Argv]) with
// the quiet configuration and, when index is set, the throwaway index.
// The inherited location variables are gone ([gitcmd.Env]), so the index
// set here is the only one any call reads or writes.
func (g Git) command(index string, args ...string) *core.Command {
	env := gitcmd.WithConfig(gitcmd.Env(g.Env), quiet...)
	if index != "" {
		env = append(env, "GIT_INDEX_FILE="+index)
	}
	if g.recheck != nil && g.recheck.gitDir != "" {
		env = append(env, "GIT_DIR="+g.recheck.gitDir, "GIT_WORK_TREE="+g.Root)
	}
	return &core.Command{Argv: gitcmd.Argv(g.Root, args...), Env: env, OutputCap: outputCap}
}

// reason is git's reason for a failed call: the fatal line it printed to
// stderr, which a warning can precede, else the first line.
func reason(res core.Result) string {
	line := firstLine(res.Stderr)
	for next := range strings.Lines(res.Stderr) {
		if strings.HasPrefix(next, "fatal: ") {
			line = strings.TrimSpace(next)
			break
		}
	}
	if len(line) > reasonMax {
		line = line[:reasonMax] + "…"
	}
	return line
}

// reasonMax bounds the reason an error carries.
const reasonMax = 512
