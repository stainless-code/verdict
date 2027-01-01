package contenttree

import (
	"context"
	"io"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/gitcmd"
	"github.com/stainless-code/verdict/internal/jq"
)

const outputCap = 64 << 10

const listCap = 256 << 20

const (
	cmdLsFiles    = "ls-files"
	cmdHashObject = "hash-object"
	cmdWorktree   = "worktree"
	flagZ         = "-z"
	nul           = "\x00"
)

var quiet = []string{"core.safecrlf", "false"}

func (g Git) hashStdin(ctx context.Context, r io.Reader) (string, error) {
	cmd := g.command("", cmdHashObject, "-w", "--no-filters", "--stdin")
	cmd.Stdin = r
	res, err := g.check(ctx, cmd)
	if err != nil {
		return "", err
	}
	return objectID(cmdHashObject, res.Stdout)
}

func (g Git) run(ctx context.Context, index string, args ...string) (core.Result, error) {
	return g.check(ctx, g.command(index, args...))
}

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

func (g Git) capture(ctx context.Context, cmd *core.Command) (core.Result, error) {
	out := &cappedBuffer{limit: cmd.OutputCap}
	res, err := g.stream(ctx, cmd, out)
	res.Stdout, res.StdoutTruncated = out.buf.String(), res.StdoutTruncated || out.over
	return res, err
}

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

func (g Git) command(index string, args ...string) *core.Command {
	config := quiet
	if g.recheck != nil && g.recheck.attributes != "" {
		config = append(slices.Clip(config), keyAttributesFile, g.recheck.attributes)
	}
	env := gitcmd.WithConfig(gitcmd.Env(g.Env), config...)
	if index != "" {
		env = append(env, "GIT_INDEX_FILE="+index)
	}
	if g.recheck != nil && g.recheck.gitDir != "" {
		env = append(env, "GIT_DIR="+g.recheck.gitDir, "GIT_WORK_TREE="+g.Root)
	}
	return &core.Command{Argv: gitcmd.Argv(g.Root, args...), Env: env, OutputCap: outputCap}
}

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

const reasonMax = 512
