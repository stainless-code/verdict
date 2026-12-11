package query

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/gitcmd"
)

const (
	modeSymlink = "120000"
	modeGitlink = "160000"
)

const gateTimeout = 10 * time.Second

type trustGate struct {
	base  context.Context //nolint:containedctx // see above: the cache outlives any request
	roots map[string]gateState
	run   func(ctx context.Context, root string, args ...string) (*core.Result, error)
	mu    sync.Mutex
}

type gateState struct {
	ref   *core.RefusalError
	index string
	stamp indexStamp
}

type indexStamp struct {
	mod     int64
	size    int64
	present bool
}

func newTrustGate() *trustGate {
	return &trustGate{base: context.Background(), roots: map[string]gateState{}, run: runGit}
}

func runGit(ctx context.Context, root string, args ...string) (*core.Result, error) {
	probe, stop := context.WithTimeout(ctx, gateTimeout)
	defer stop()
	res, err := (coreexec.Runner{OutputCap: coreexec.ReadOutputCap}).Run(probe, &core.Command{
		Argv: gitcmd.Argv(root, args...), Env: gitcmd.Env(nil), OutputCap: coreexec.ReadOutputCap,
	})
	//nolint:wrapcheck // the caller names the git call in its refusal
	return &res, err
}

var gate = newTrustGate()

func (l *Layer) rootTrust(root Root) *core.RefusalError {
	raw := gate.check(root.Path)
	if raw == nil {
		return nil
	}
	out := *raw
	out.Message = core.Msgf("%s: %s", l.verb, raw.Message)
	return &out
}

func (g *trustGate) check(root string) *core.RefusalError {
	if !insideCheckout(root) {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	state := g.roots[root]
	if state.index == "" {
		index, ref := g.indexPath(root)
		if ref != nil {
			return ref
		}
		state.index = index
	}
	stamp := stampIndex(state.index)
	if cached, ok := g.roots[root]; ok && cached.index == state.index && cached.stamp == stamp {
		return cached.ref
	}
	state.stamp, state.ref = stamp, g.scan(root)
	g.roots[root] = state
	return state.ref
}

func (g *trustGate) indexPath(root string) (string, *core.RefusalError) {
	res, ref := g.git(root, "rev-parse", "--git-path", "index")
	if ref != nil {
		return "", ref
	}
	index := strings.TrimSpace(res.Stdout)
	if !filepath.IsAbs(index) {
		index = filepath.Join(root, index)
	}
	return index, nil
}

func (g *trustGate) scan(root string) *core.RefusalError {
	// Case-insensitive: on a case-insensitive filesystem a tracked .Verdict is
	// the directory the readers open as .verdict.
	res, ref := g.git(root, "--icase-pathspecs", "ls-files", "-s", "-z", "--", config.VerdictDir)
	if ref != nil {
		return ref
	}
	for entry := range bytes.SplitSeq([]byte(res.Stdout), []byte{0}) {
		meta, name, ok := bytes.Cut(entry, []byte{'\t'})
		if !ok {
			continue
		}
		mode, _, _ := bytes.Cut(meta, []byte{' '})
		if m := string(mode); m == modeSymlink || m == modeGitlink {
			return &core.RefusalError{Code: config.CodeBadConfig, Message: core.Msgf(
				"%s is a tracked link in this checkout — verdict data under .verdict is not read "+
					"while the repository commits a symlink there; remove it from the index", string(name))}
		}
	}
	return nil
}

func (g *trustGate) git(root string, args ...string) (*core.Result, *core.RefusalError) {
	res, err := g.run(g.base, root, args...)
	sub := gitcmd.Subcommand(gitcmd.Argv(root, args...))
	switch {
	case err != nil:
		return nil, gateFailure(sub, err.Error())
	case res.StdoutTruncated:
		return nil, gateFailure(sub, "output exceeds the read cap")
	case res.ExitCode != 0:
		return nil, gateFailure(sub, strings.TrimSpace(res.Stderr))
	}
	return res, nil
}

func gateFailure(sub, cause string) *core.RefusalError {
	return &core.RefusalError{Code: config.CodeBadConfig, Message: core.Msgf(
		"cannot verify this checkout's .verdict holds no tracked symlink — git %s failed: %s", sub, cause)}
}

func stampIndex(path string) indexStamp {
	info, err := os.Stat(path)
	if err != nil {
		return indexStamp{}
	}
	return indexStamp{mod: info.ModTime().UnixNano(), size: info.Size(), present: true}
}

func insideCheckout(root string) bool {
	dir := root
	for {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}
