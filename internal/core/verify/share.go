package verifycore

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/contenttree"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/storepath"
)

type sharedDir struct {
	dir  *os.File
	rel  string
	real string
}

const sharedDirMode = 0o755

func sharedRels(shared []sharedDir) []string {
	if len(shared) == 0 {
		return nil
	}
	rels := make([]string, 0, len(shared))
	for _, s := range shared {
		rels = append(rels, s.rel)
	}
	slices.Sort(rels)
	return rels
}

func (st *state) resolveShares(ctx context.Context, g contenttree.Git) ([]sharedDir, *core.RefusalError) {
	if len(st.share) == 0 {
		return nil, nil
	}
	root, ref := canonicalRoot(g.Root)
	if ref != nil {
		return nil, ref
	}
	checkout, err := hostsandbox.Hold(root)
	if err != nil {
		return nil, failed(err)
	}
	defer checkout.Close()
	g.Root = root
	var shared []sharedDir
	for _, rel := range st.share {
		dir, skip, ref := resolveShare(ctx, g, checkout.Info, rel)
		switch {
		case ref != nil:
			closeShares(shared)
			return nil, ref
		case skip:
			st.warn(fmt.Sprintf("verify.share: %s is not in the checkout, so the command runs without it "+
				"(install it, or remove the entry from %s)", rel, config.ConfigPath))
		default:
			shared = append(shared, dir)
		}
	}
	slices.SortFunc(shared, func(a, b sharedDir) int { return strings.Compare(a.rel, b.rel) })
	return shared, nil
}

func resolveShare(ctx context.Context, g contenttree.Git, rootID os.FileInfo, rel string) (sharedDir, bool, *core.RefusalError) {
	literal := filepath.Join(g.Root, filepath.FromSlash(rel))
	target, err := filepath.EvalSymlinks(literal)
	if errors.Is(err, fs.ErrNotExist) {
		return sharedDir{}, true, nil
	}
	if err != nil {
		return sharedDir{}, false, shareRefusal(rel, fmt.Sprintf("cannot be resolved (%v)", err))
	}
	if ref := shareInRoot(g.Root, rootID, rel, target); ref != nil {
		return sharedDir{}, false, ref
	}
	if target != literal {
		return sharedDir{}, false, shareRefusal(rel, "passes through a symbolic link (to "+target+
			") — share the directory itself")
	}
	dir, err := pinShare(g.Root, rootID, rel)
	if err != nil {
		return sharedDir{}, false, shareRefusal(rel, fmt.Sprintf("changed while verify checked it (%v)", err))
	}
	if ref := shareOutsideContent(ctx, g, rel); ref != nil {
		_ = dir.Close()
		return sharedDir{}, false, ref
	}
	return sharedDir{dir: dir, rel: rel, real: target}, false, nil
}

func shareInRoot(root string, rootID os.FileInfo, rel, target string) *core.RefusalError {
	if !sandboxAncestorIs(filepath.Dir(target), rootID) {
		return shareRefusal(rel, "resolves outside the checkout, to "+target)
	}
	if _, ok := sandboxRelInside(root, target); !ok {
		return shareRefusal(rel, "is inside the checkout only under another spelling ("+target+
			"), so no sandbox rule in the checkout's spelling would hold for it")
	}
	if info, err := os.Stat(target); err != nil || !info.IsDir() {
		return shareRefusal(rel, "is not a directory")
	}
	return nil
}

func pinShare(root string, rootID os.FileInfo, rel string) (*os.File, error) {
	cur, err := os.OpenRoot(root)
	if err != nil {
		return nil, jq.Sealed("open the checkout", err)
	}
	defer func() { _ = cur.Close() }()
	if info, err := cur.Stat("."); err != nil || !hostsandbox.SameFile(info, rootID) {
		return nil, jq.NewErr("the checkout moved")
	}
	segs := strings.Split(rel, "/")
	for _, seg := range segs[:len(segs)-1] {
		next, err := pinStep(cur, seg)
		if err != nil {
			return nil, err
		}
		_ = cur.Close()
		cur = next
	}
	return pinLast(cur, segs[len(segs)-1])
}

func pinStep(parent *os.Root, seg string) (*os.Root, error) {
	want, err := realDirEntry(parent, seg)
	if err != nil {
		return nil, err
	}
	defer want.Close()
	next, err := parent.OpenRoot(seg)
	if err != nil {
		return nil, jq.Sealed("open "+seg, err)
	}
	if got, err := next.Stat("."); err != nil || !hostsandbox.SameFile(got, want.Info) {
		_ = next.Close()
		return nil, jq.NewErrf("%s was replaced while it was opened", seg)
	}
	return next, nil
}

func pinLast(parent *os.Root, seg string) (*os.File, error) {
	want, err := realDirEntry(parent, seg)
	if err != nil {
		return nil, err
	}
	defer want.Close()
	dir, err := parent.Open(seg)
	if err != nil {
		return nil, jq.Sealed("open "+seg, err)
	}
	if got, err := dir.Stat(); err != nil || !hostsandbox.SameFile(got, want.Info) {
		_ = dir.Close()
		return nil, jq.NewErrf("%s was replaced while it was opened", seg)
	}
	return dir, nil
}

var shareStepOpening = func(string) {}

func realDirEntry(parent *os.Root, seg string) (*hostsandbox.Held, error) {
	held, err := hostsandbox.HoldIn(parent, seg)
	if err != nil {
		return nil, jq.Sealed("inspect "+seg, err)
	}
	if !held.Info.IsDir() {
		held.Close()
		return nil, jq.NewErrf("%s is not a directory", seg)
	}
	shareStepOpening(filepath.Join(parent.Name(), seg))
	return held, nil
}

func closeShares(shared []sharedDir) {
	for _, s := range shared {
		if s.dir != nil {
			_ = s.dir.Close()
		}
	}
}

func shareOutsideContent(ctx context.Context, g contenttree.Git, rel string) *core.RefusalError {
	tracked, err := g.Tracked(ctx, rel)
	if err != nil {
		return failed(err)
	}
	if tracked {
		return shareRefusal(rel, "holds tracked content — shared bytes would shadow what the receipt names; "+
			"share only gitignored dependency directories")
	}
	ignored, err := g.Ignored(ctx, rel)
	if err != nil {
		return failed(err)
	}
	if !ignored {
		return shareRefusal(rel, "is not gitignored — share only directories .gitignore excludes")
	}
	return nil
}

func shareRefusal(rel, why string) *core.RefusalError {
	return &core.RefusalError{Code: config.CodeBadConfig, Message: core.Msgf(
		"%s verify.share entry %q %s; nothing ran", config.ConfigPath, rel, why)}
}

func (st *state) reportShares(sb *sandbox) {
	if len(st.shared) == 0 {
		return
	}
	names := strings.Join(sharedRels(st.shared), ", ")
	if sb.full() {
		st.human(core.Msgf("» verified with shared directories: %s (read-only under --sandbox)", names))
		return
	}
	st.human(core.Msgf("» verified with shared directories: %s (writable: no --sandbox)", names))
	st.warn("verify.share: " + names + " was writable during the run — only --sandbox makes a shared directory " +
		"read-only, so a stub planted there could make the command pass")
}

func (st *state) bindsShares() bool {
	return st.req.Sandbox && runtime.GOOS == goosLinux
}

func exposeShares(snapDir string, shared []sharedDir, mountPoints bool) error {
	if len(shared) == 0 {
		return nil
	}
	root, err := storepath.OpenRoot(snapDir)
	if err != nil {
		return jq.Sealed("open the snapshot", err)
	}
	defer func() { _ = root.Close() }()
	for _, s := range shared {
		if err := exposeShare(root, s, mountPoints); err != nil {
			return jq.Sealed("share "+s.rel, err)
		}
	}
	return nil
}

func exposeShare(root *os.Root, s sharedDir, mountPoint bool) error {
	rel := filepath.FromSlash(s.rel)
	if parent := filepath.Dir(rel); parent != "." {
		if err := root.MkdirAll(parent, sharedDirMode); err != nil {
			return err //nolint:wrapcheck // sealed by exposeShares with the entry's name
		}
	}
	if mountPoint {
		return root.Mkdir(rel, sharedDirMode) //nolint:wrapcheck // sealed by exposeShares
	}
	return root.Symlink(s.real, rel) //nolint:wrapcheck // sealed by exposeShares
}

func bwrapShareBinds(repo string, shared []sharedDir) []string {
	var argv []string
	for i, s := range shared {
		argv = append(argv, bwrapROBindFD, strconv.Itoa(firstExtraFD+i), filepath.Join(repo, filepath.FromSlash(s.rel)))
	}
	return argv
}

func shareFiles(shared []sharedDir) []*os.File {
	files := make([]*os.File, 0, len(shared))
	for _, s := range shared {
		files = append(files, s.dir)
	}
	return files
}

const firstExtraFD = 3

const bwrapROBindFD = "--ro-bind-fd"

func sharedReals(shared []sharedDir) []string {
	reals := make([]string, 0, len(shared))
	for _, s := range shared {
		reals = append(reals, s.real)
	}
	return reals
}
