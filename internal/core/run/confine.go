package run

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/agentusage"
	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/contenttree"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/gitcmd"
	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/storelock"
	"github.com/stainless-code/verdict/internal/storepath"
)

const stateRel = config.VerdictDir + "/" + config.StateDirName

const (
	slash = "/"
	here  = "."
	up    = ".."
)

const (
	maxArtifactBytes  = 32 << 20
	maxChunkCostBytes = 1 << 20
	mebibyte          = 1 << 20
)

const (
	treeHashFileBytes = mebibyte
	treeHashBytes     = 64 * mebibyte
	treeHashFiles     = 16_384
)

type hashBudget struct {
	bytes int64
	files int
}

func newHashBudget() *hashBudget {
	return &hashBudget{bytes: treeHashBytes, files: treeHashFiles}
}

func (b *hashBudget) sum(_ string, size int64) bool {
	if size == 0 || size > treeHashFileBytes || size > b.bytes || b.files == 0 {
		return false
	}
	b.bytes -= size
	b.files--
	return true
}

const (
	viewDirMode  = 0o700
	viewFileMode = 0o600
)

const (
	opCreate = "create "
	opOpen   = "open "
)

const shownStrays = 10

const snapshotSlack = time.Hour

const (
	gitDir     = ".git"
	privateTmp = "tmp"
)

const (
	whyUnreadable = "unreadable"
	whyNotRegular = "not a regular file"
)

type workspace struct {
	err      error
	bare     func() bool
	env      map[string]string
	deadline time.Time
	base     string
	tree     string
	name     string
	print    string
	dropped  []string
	masked   maskedConfig
	secrets  maskedConfig
	git      contenttree.Git
	mu       sync.Mutex
	taken    bool
}

func (st *state) newWorkspace(timeout, rounds int) *workspace {
	if st.req.Print {
		return nil
	}
	root := st.workDir()
	spawn := time.Duration(timeout)*time.Second + agentGracePeriod
	var env map[string]string
	if st.req.Runtime != nil {
		env = st.req.Env
	}
	return &workspace{
		bare:     func() bool { return !st.box.sandboxed() && core.StartsHostProcesses(st.commander()) },
		git:      contenttree.Git{Cmdr: st.commander(), Root: root, Env: st.req.Environ},
		env:      env,
		deadline: time.Now().Add(time.Duration(2*rounds+2)*spawn + snapshotSlack),
		name:     viewName(root),
	}
}

func viewName(root string) string {
	name := filepath.Base(contenttree.Resolved(root))
	if name == "" || name == here || name == up || strings.ContainsAny(name, `/\:`) ||
		strings.EqualFold(name, privateTmp) {
		return "tree"
	}
	return name
}

func (w *workspace) canonical(ctx context.Context, secrets *withheld, timeout int) (string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.taken {
		w.taken = true
		sctx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
		defer cancel()
		w.tree, w.err = w.take(sctx, secrets)
		if errors.Is(sctx.Err(), context.DeadlineExceeded) {
			w.err = errSnapshotTimeout
			if w.tree != "" && contenttree.RemoveTree(w.tree) == nil {
				w.tree = ""
			}
		}
	}
	return w.tree, w.err
}

func (w *workspace) take(ctx context.Context, secrets *withheld) (string, error) {
	git := contenttree.InCheckout(w.git.Root)
	base, err := snapshotBase(w.git.Root, contenttree.Resolved(tempDir(w.env, runtime.GOOS)), w.env, git)
	if err != nil {
		return "", err
	}
	base = w.place(base)
	w.base = base
	if !git {
		contenttree.SweepStranded(w.git.Root, base, time.Now())
		return "", nil
	}
	if w.git.Cmdr == nil {
		return "", errNoCommander
	}
	contenttree.SweepSnapshots(ctx, w.git, base, time.Now())
	dir, _, err := w.git.SnapshotUnder(ctx, base, w.deadline)
	if err != nil {
		return "", jq.Sealed("snapshot the reviewed tree", err)
	}
	if err := w.detach(ctx, dir); err != nil {
		return "", jq.Sealed("detach the snapshot", errors.Join(err, w.git.RemoveCheckout(ctx, dir)))
	}
	if err := w.seal(dir, secrets); err != nil {
		return "", jq.Sealed("seal the snapshot", errors.Join(err, contenttree.RemoveTree(dir)))
	}
	return dir, nil
}

func (w *workspace) place(base string) string {
	if w.bare == nil || !w.bare() {
		return base
	}
	return privateBase(w.git.Root, base, w.env)
}

func (w *workspace) seal(dir string, secrets *withheld) error {
	dropped, err := stripLinks(dir)
	if err != nil {
		return err
	}
	w.dropped = dropped
	if w.secrets, err = secrets.removeFrom(dir); err != nil {
		return err
	}
	if w.masked, err = maskProjectConfig(dir); err != nil {
		return err
	}
	if err := readOnly(dir); err != nil {
		return err
	}
	w.print, err = fingerprint(dir)
	return err
}

func stripLinks(dir string) ([]string, error) {
	var links []string
	err := walkRel(dir, func(p, rel string, d fs.DirEntry) error {
		if d.Type()&fs.ModeSymlink == 0 {
			return nil
		}
		links = append(links, rel)
		return storepath.Remove(p)
	})
	slices.Sort(links)
	if err != nil {
		return nil, jq.Sealed("drop the snapshot's symlinks", err)
	}
	return links, nil
}

func readOnly(dir string) error {
	dirs := []string{dir}
	err := walkRel(dir, func(p, _ string, d fs.DirEntry) error {
		if d.IsDir() {
			dirs = append(dirs, p)
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err //nolint:wrapcheck // sealed below
		}
		return os.Chmod(p, info.Mode().Perm()&ownerBits&^writeBits)
	})
	for i := len(dirs) - 1; i >= 0 && err == nil; i-- {
		err = os.Chmod(dirs[i], readOnlyDirMode)
	}
	if err != nil {
		return jq.Sealed("make the snapshot read-only", err)
	}
	return nil
}

// Windows applies no directory mode, and only the read-only attribute of a
// file.
const (
	readOnlyDirMode = 0o500
	ownerBits       = 0o700
	writeBits       = 0o222
)

// A write that restores size, mode, and modification time still moves the
// change time, which no user-space call can set; Windows has none.
func fingerprint(dir string) (string, error) {
	h := sha256.New()
	err := walkRel(dir, func(_, rel string, d fs.DirEntry) error {
		info, err := d.Info()
		if err != nil {
			return err //nolint:wrapcheck // sealed below
		}
		fmt.Fprintf(h, "%s\x00%s\x00%d\x00%d\x00%s\n", rel, info.Mode(), info.Size(), info.ModTime().UnixNano(),
			identity(info))
		return nil
	})
	if err != nil {
		return "", jq.Sealed("fingerprint the snapshot", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (w *workspace) detach(ctx context.Context, dir string) error {
	pointer := filepath.Join(dir, gitDir)
	if info, err := os.Lstat(pointer); err != nil || !info.Mode().IsRegular() {
		return jq.NewErrf("%s is not a worktree's .git file", pointer)
	}
	if err := storepath.Remove(pointer); err != nil {
		return jq.Sealed("remove "+pointer, err)
	}
	if err := w.git.Prune(ctx); err != nil {
		return jq.Sealed("prune the snapshot's registration", err)
	}
	return nil
}

func snapshotBase(root, tmp string, env map[string]string, git bool) (string, error) {
	if contenttree.Inside(root, tmp) {
		return "", jq.NewErrf("the temp directory %s is inside the checkout — set TMPDIR outside it", tmp)
	}
	if !git || !contenttree.Inside(tmp, root) {
		return tmp, nil
	}
	return cacheBase(root, tmp, env)
}

func privateBase(root, base string, env map[string]string) string {
	if sharedAbove(filepath.Join(base, "view")) == "" {
		return base
	}
	dir, err := cacheBase(root, contenttree.Resolved(tempDir(env, runtime.GOOS)), env)
	if err != nil {
		return base
	}
	return dir
}

func cacheBase(root, tmp string, env map[string]string) (string, error) {
	dir, err := plannedSnapshotDir(root, tmp, hostsandbox.CacheHome(env, runtime.GOOS))
	if err != nil {
		return "", err
	}
	if err := storepath.MkdirAll(dir, viewDirMode); err != nil {
		return "", jq.Sealed(opCreate+dir, err)
	}
	dir = contenttree.Resolved(dir)
	if apart := apartFrom(dir, root, tmp); apart != "" {
		return "", jq.NewErrf("the snapshot directory %s %s", dir, apart)
	}
	return dir, nil
}

func plannedSnapshotDir(root, tmp, cache string) (string, error) {
	if cache == "" {
		return "", jq.NewErrf("the checkout %s is inside the temp directory %s, and no cache directory "+
			"(XDG_CACHE_HOME, else HOME, or LOCALAPPDATA on Windows) is set to hold its review snapshots "+
			"apart from it", root, tmp)
	}
	base, err := physical(cache)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, "verdict", "snapshots")
	if err := noLinkBelow(base, dir); err != nil {
		return "", err
	}
	if apart := apartFrom(dir, root, tmp); apart != "" {
		return "", jq.NewErrf("the snapshot directory %s %s — set XDG_CACHE_HOME outside both the checkout "+
			"and the temp directory", dir, apart)
	}
	return dir, nil
}

func physical(name string) (string, error) {
	abs, err := filepath.Abs(name)
	if err != nil {
		return "", jq.Sealed("resolve "+name, err)
	}
	at, missing := deepestExisting(abs)
	if at == "" {
		return abs, nil
	}
	resolved, err := filepath.EvalSymlinks(at)
	if err != nil {
		return "", jq.Sealed("resolve "+at, err)
	}
	return filepath.Join(append([]string{resolved}, missing...)...), nil
}

func deepestExisting(abs string) (string, []string) {
	var missing []string
	for at := abs; ; at = filepath.Dir(at) {
		if _, err := os.Lstat(at); err == nil {
			slices.Reverse(missing)
			return at, missing
		}
		if filepath.Dir(at) == at {
			return "", nil
		}
		missing = append(missing, filepath.Base(at))
	}
}

func noLinkBelow(base, dir string) error {
	rel, err := filepath.Rel(base, dir)
	if err != nil {
		return jq.Sealed("place "+dir, err)
	}
	at := base
	for part := range strings.SplitSeq(rel, string(filepath.Separator)) {
		at = filepath.Join(at, part)
		info, err := os.Lstat(at)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return nil
		case err != nil || !info.IsDir():
			return jq.NewErrf("%s is a link or not a directory — verdict creates its review snapshots below it", at)
		}
	}
	return nil
}

func apartFrom(dir, root, tmp string) string {
	switch {
	case contenttree.Inside(root, dir), contenttree.Inside(dir, root):
		return "and the checkout hold one another"
	case contenttree.Inside(tmp, dir):
		return "lies in the temp directory beside the checkout"
	}
	return ""
}

const goosWindows = "windows"

func tempDir(env map[string]string, goos string) string {
	keys := []string{"TMPDIR"}
	if goos == goosWindows {
		keys = []string{"TMP", "TEMP"}
	}
	for _, key := range keys {
		if dir := env[key]; filepath.IsAbs(dir) {
			return dir
		}
	}
	return os.TempDir()
}

func (w *workspace) close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	tree := w.tree
	w.tree = ""
	if tree == "" {
		return nil
	}
	if err := contenttree.RemoveTree(tree); err != nil {
		return jq.Sealed("remove "+tree, err)
	}
	return nil
}

type view struct {
	tree    map[string]stamp
	seed    map[string]stamp
	wrapper string
	cwd     string
	tmp     string
	bundle  string
	answer  string
	rel     string
	dropped []string
	masked  maskedConfig
	secrets *withheld
	omits   [][]string
	root    *os.Root
	pins    []pin
}

type pin struct {
	held *hostsandbox.Held
	path string
}

type stamp struct {
	mtime time.Time
	size  int64
	sum   [sha256.Size]byte
	mode  fs.FileMode
}

func (w *workspace) cleanTree(ctx context.Context, bundle string, timeout int) (string, *withheld, error) {
	secrets, err := newWithheld(bundle)
	if err != nil {
		return "", nil, err
	}
	tree, err := w.canonical(ctx, secrets, timeout)
	if err != nil {
		return "", nil, err
	}
	secrets.left = w.secrets.sorted()
	return tree, secrets, w.unchanged(tree)
}

func (w *workspace) open(ctx context.Context, bundle, own string, expect expectation, timeout int, omits ...string,
) (*view, error) {
	tree, secrets, err := w.cleanTree(ctx, bundle, timeout)
	if err != nil {
		return nil, err
	}
	rel, err := bundleRel(bundle)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(time.Duration(timeout)*time.Second + agentGracePeriod + snapshotSlack)
	wrapper, err := contenttree.NewSnapshotDir(w.git.Root, w.base, deadline)
	if err != nil {
		return nil, jq.Sealed("create the view directory", err)
	}
	v := &view{
		wrapper: wrapper, cwd: filepath.Join(wrapper, w.name), tmp: filepath.Join(wrapper, privateTmp), rel: rel,
		dropped: slices.Clone(w.dropped), masked: w.masked.sorted(), secrets: secrets,
		omits: configPatterns(omits),
	}
	if above := foreignConfigAbove(v.cwd); above != "" {
		return nil, jq.Sealed("place the view", errors.Join(refuseAbove(above, "TMPDIR"), contenttree.RemoveTree(wrapper)))
	}
	v.bundle = filepath.Join(v.cwd, filepath.FromSlash(rel))
	if err := v.fill(tree, bundle, own, expect); err != nil {
		return nil, jq.Sealed("fill the view", errors.Join(err, contenttree.RemoveTree(wrapper)))
	}
	if err := v.pinBundle(); err != nil {
		return nil, jq.Sealed("pin the view", errors.Join(err, v.discard()))
	}
	return v, nil
}

var errSnapshotTimeout = errors.New("review snapshot exceeded its deadline")

func (v *view) pinBundle() error {
	dir := v.cwd
	for part := range strings.SplitSeq(v.rel, slash) {
		dir = filepath.Join(dir, part)
		held, err := hostsandbox.Hold(dir)
		if err != nil {
			return jq.Sealed(opOpen+dir, err)
		}
		v.pins = append(v.pins, pin{path: dir, held: held})
		if !held.Info.IsDir() {
			return jq.NewErrf("%s is not a directory in the review snapshot", dir)
		}
	}
	root, err := pinnedDir(v.bundle)
	if err != nil {
		return err
	}
	v.root = root
	return nil
}

// shutUnless leaves the agent nothing of its copy to write but the answer's
// folder and its TMPDIR, unless open. The review sandbox mounts the copy
// read-only too; where there is none, this is all that holds an agent whose CLI
// has no rule for paths.
func (v *view) shutUnless(open bool) error {
	if open {
		return nil
	}
	dirs := []string{v.wrapper, v.cwd}
	err := walkRel(v.cwd, func(p, rel string, d fs.DirEntry) error {
		switch {
		case p == v.answer:
			return filepath.SkipDir
		case d.IsDir():
			dirs = append(dirs, p)
			return nil
		}
		return v.shutFile(p, rel, d)
	})
	for i := len(dirs) - 1; i >= 0 && err == nil; i-- {
		err = os.Chmod(dirs[i], readOnlyDirMode)
	}
	if err != nil {
		return jq.Sealed("make the review copy read-only", err)
	}
	return nil
}

func (v *view) shutFile(p, rel string, d fs.DirEntry) error {
	info, err := d.Info()
	if err != nil {
		return err //nolint:wrapcheck // sealed by shutUnless
	}
	if err := os.Chmod(p, info.Mode().Perm()&^writeBits); err != nil {
		return err //nolint:wrapcheck // likewise
	}
	shut, err := os.Lstat(p)
	if err != nil {
		return err //nolint:wrapcheck // likewise
	}
	stamps := v.tree
	if inBundle, ok := strings.CutPrefix(rel, v.rel+slash); ok {
		rel, stamps = inBundle, v.seed
	}
	if was, ok := stamps[rel]; ok {
		was.mode = shut.Mode()
		stamps[rel] = was
	}
	return nil
}

func (v *view) replaced() string {
	for _, p := range v.pins {
		now, err := os.Lstat(p.path)
		if err != nil || !hostsandbox.SameFile(now, p.held.Info) {
			rel, _ := filepath.Rel(v.cwd, p.path) //nolint:errcheck // p.path lies below v.cwd
			return filepath.ToSlash(rel)
		}
	}
	return ""
}

func (v *view) closeRoot() {
	for _, p := range v.pins {
		p.held.Close()
	}
	v.pins = nil
	if v.root != nil {
		_ = v.root.Close()
		v.root = nil
	}
}

// Windows refuses to delete a directory a process holds open.
func (v *view) discard() error {
	v.closeRoot()
	return contenttree.RemoveTree(v.wrapper) //nolint:wrapcheck // the caller names the view around the reason
}

func (w *workspace) unchanged(tree string) error {
	if tree == "" {
		return nil
	}
	if now, err := fingerprint(tree); err != nil || now != w.print {
		return jq.NewErrf("the shared review snapshot at %s changed after it was taken — a launch wrote "+
			"outside its own copy, so no later launch is copied from it", tree)
	}
	return nil
}

func bundleRel(bundle string) (string, error) {
	name := filepath.Base(bundle)
	parent := filepath.Dir(contenttree.Resolved(bundle))
	if filepath.Base(parent) != config.StateDirName || filepath.Base(filepath.Dir(parent)) != config.VerdictDir ||
		name == here || name == up || name == "" {
		return "", jq.NewErrf("the bundle %s is not under %s", bundle, stateRel)
	}
	return stateRel + slash + name, nil
}

func (v *view) fill(tree, bundle, own string, expect expectation) error {
	if err := storepath.Mkdir(v.tmp, viewDirMode); err != nil {
		return jq.Sealed(opCreate+v.tmp, err)
	}
	budget := newHashBudget()
	if err := v.copyTree(tree, budget); err != nil {
		return err
	}
	if err := standaloneGit(v.cwd); err != nil {
		return err
	}
	if err := freshBundleDirs(v.cwd, v.rel); err != nil {
		return err
	}
	if err := v.copyBundle(bundle, own, expect, budget); err != nil {
		return err
	}
	v.answer = filepath.Join(v.bundle, filepath.FromSlash(own))
	if err := storepath.MkdirAll(v.answer, viewDirMode); err != nil {
		return jq.Sealed(opCreate+v.answer, err)
	}
	v.masked, v.secrets.left = v.masked.sorted(), v.secrets.left.sorted()
	return nil
}

func walkRel(src string, visit func(p, rel string, d fs.DirEntry) error) error {
	//nolint:wrapcheck // the caller names the walked directory around the reason
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil || rel == here {
			return err
		}
		return visit(p, filepath.ToSlash(rel), d)
	})
}

// Segments compare case-insensitively: APFS and NTFS fold case.
func treeExcluded(rel string, d fs.DirEntry) bool {
	if slices.ContainsFunc(strings.Split(rel, slash), func(seg string) bool { return strings.EqualFold(seg, gitDir) }) {
		return true
	}
	return contenttree.HasPathPrefixFold(rel, stateRel) || (strings.EqualFold(rel, config.VerdictDir) && !d.IsDir())
}

func (v *view) leaveOut(root, rel, shown string, patterns [][]string) bool {
	entry := matchedConfig(root, strings.Split(rel, slash), patterns)
	if entry != "" {
		v.masked.add(shown, entry)
	}
	return entry != ""
}

func (v *view) copyTree(src string, budget *hashBudget) error {
	v.tree = map[string]stamp{}
	if err := storepath.Mkdir(v.cwd, viewDirMode); err != nil {
		return jq.Sealed(opCreate+v.cwd, err)
	}
	if src == "" {
		return nil
	}
	to := copier{stamps: v.tree, summed: budget.sum}
	return walkRel(src, func(p, rel string, d fs.DirEntry) error {
		switch {
		case treeExcluded(rel, d), v.leaveOut(src, rel, rel, v.omits):
			return skipEntry(d)
		case d.Type()&fs.ModeSymlink != 0:
			v.dropped = append(v.dropped, rel)
			return nil
		}
		return to.entry(p, filepath.Join(v.cwd, filepath.FromSlash(rel)), rel, d)
	})
}

// Agent CLIs that look for a git checkout (codex's trust check, opencode's
// project root) need these files to find the view.
var gitFiles = map[string]string{
	"HEAD":   "ref: refs/heads/main\n",
	"config": "[core]\n\trepositoryformatversion = 0\n\tbare = false\n",
}

func standaloneGit(cwd string) error {
	dir := filepath.Join(cwd, gitDir)
	for _, sub := range []string{"", "objects", "refs", filepath.Join("refs", "heads"), filepath.Join("refs", "tags")} {
		if err := storepath.Mkdir(filepath.Join(dir, sub), viewDirMode); err != nil {
			return jq.Sealed(opCreate+dir, err)
		}
	}
	for name, body := range gitFiles {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), viewFileMode); err != nil {
			return jq.Sealed(opCreate+dir, err)
		}
	}
	return nil
}

func (v *view) copyBundle(src, own string, expect expectation, budget *hashBudget) error {
	v.seed = map[string]stamp{}
	ownTop, _, _ := strings.Cut(own, slash)
	left := slices.Concat(configPatterns(agentcatalog.ProjectConfigPaths()), v.omits)
	to := copier{stamps: v.seed, clean: v.secrets.cleaner}
	to.summed = func(rel string, size int64) bool { return expect(rel) > 0 || budget.sum(rel, size) }
	return walkRel(src, func(p, rel string, d fs.DirEntry) error {
		top, _, _ := strings.Cut(rel, slash)
		switch {
		case strings.HasPrefix(top, "x-") && top != ownTop, v.secrets.leaveOut(rel, v.rel+slash+rel, d),
			v.leaveOut(src, rel, v.rel+slash+rel, left):
			return skipEntry(d)
		case strings.HasSuffix(d.Name(), storelock.LockSuffix), d.Name() == rawDiffFile:
			return nil
		}
		return to.entry(p, filepath.Join(v.bundle, filepath.FromSlash(rel)), rel, d)
	})
}

func skipEntry(d fs.DirEntry) error {
	if d.IsDir() {
		return filepath.SkipDir
	}
	return nil
}

func freshBundleDirs(root, rel string) error {
	dir := root
	for i, part := range strings.Split(rel, slash) {
		dir = filepath.Join(dir, part)
		if err := realDir(dir, i == 0); err != nil {
			return err
		}
	}
	return nil
}

func realDir(dir string, mayExist bool) error {
	err := storepath.Mkdir(dir, viewDirMode)
	switch {
	case errors.Is(err, fs.ErrExist) && !mayExist:
		return jq.NewErrf("%s already exists in the review snapshot before verdict copied the bundle there", dir)
	case err != nil && !errors.Is(err, fs.ErrExist):
		return jq.Sealed(opCreate+dir, err)
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return jq.NewErrf("%s is not a directory in the review snapshot", dir)
	}
	return nil
}

// copier copies entries and stamps what it wrote, so that settle can tell what
// the agent changed.
type copier struct {
	stamps map[string]stamp
	summed func(rel string, size int64) bool
	clean  func(rel string) cleaner
}

func (c *copier) entry(src, dst, rel string, d fs.DirEntry) error {
	info, err := d.Info()
	if err != nil {
		return jq.Sealed("stat "+src, err)
	}
	switch {
	case d.IsDir():
		if err := storepath.Mkdir(dst, info.Mode().Perm()|viewDirMode); err != nil && !errors.Is(err, fs.ErrExist) {
			return jq.Sealed(opCreate+dst, err)
		}
	case d.Type().IsRegular():
		held, err := hostsandbox.Hold(src)
		if err != nil {
			return jq.Sealed(opOpen+src, err)
		}
		defer held.Close()
		identityTaken(src)
		return c.file(src, dst, rel, held.Info)
	}
	return nil
}

func (c *copier) file(src, dst, rel string, info fs.FileInfo) error {
	in, err := openWalked(src, info)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	from, size, summed := io.Reader(in), info.Size(), c.summed(rel, info.Size())
	if clean := c.cleanerOf(rel); clean != nil {
		raw, err := clean.read(in)
		if err != nil {
			return jq.Sealed("copy "+src, err)
		}
		from, size, summed = bytes.NewReader(raw), int64(len(raw)), true
	}
	sum, err := writeCopy(dst, from, info, summed)
	if err != nil {
		return err
	}
	// The umask and host can change the copied permissions.
	copied, err := os.Stat(dst)
	if err != nil {
		return jq.Sealed("stat "+dst, err)
	}
	c.stamps[rel] = stamp{mtime: info.ModTime(), size: size, mode: copied.Mode(), sum: sum}
	return nil
}

func (c *copier) cleanerOf(rel string) cleaner {
	if c.clean == nil {
		return nil
	}
	return c.clean(rel)
}

func writeCopy(dst string, in io.Reader, info fs.FileInfo, summed bool) (sum [sha256.Size]byte, err error) {
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm()|viewFileMode)
	if err != nil {
		return sum, jq.Sealed(opCreate+dst, err)
	}
	hash := sha256.New()
	var w io.Writer = out
	if summed {
		w = io.MultiWriter(out, hash)
	}
	_, err = io.Copy(w, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return sum, jq.Sealed("copy to "+dst, err)
	}
	if summed {
		copy(sum[:], hash.Sum(nil))
	}
	if err := os.Chtimes(dst, info.ModTime(), info.ModTime()); err != nil {
		return sum, jq.Sealed("stamp "+dst, err)
	}
	return sum, nil
}

var identityTaken = func(string) {}

func openWalked(src string, info fs.FileInfo) (*os.File, error) {
	in, err := readcommon.OpenNoBlock(src)
	if err != nil {
		return nil, jq.Sealed(opOpen+src, err)
	}
	if opened, err := in.Stat(); err != nil || !opened.Mode().IsRegular() || !hostsandbox.SameFile(opened, info) {
		_ = in.Close()
		return nil, jq.NewErrf("%s changed while it was copied", src)
	}
	return in, nil
}

var droppedEnv = []string{
	"PWD", "OLDPWD", "INIT_CWD", "PROJECT_CWD", "npm_config_local_prefix", "CLAUDE_PROJECT_DIR",
	"GIT_CEILING_DIRECTORIES", "GIT_CONFIG_COUNT", "TMPDIR", "TMP", "TEMP",
}

var droppedEnvPrefixes = []string{"GIT_CONFIG_KEY_", "GIT_CONFIG_VALUE_"}

var configHomes = []string{
	"CLAUDE_CONFIG_DIR", "CODEX_HOME", "PI_CODING_AGENT_DIR", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME",
	"XDG_CONFIG_HOME",
}

func (v *view) env(env []string, def *agentcatalog.Launch) ([]string, error) {
	anchored, err := absConfigHomes(env)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(env)+len(droppedEnv))
	for _, kv := range anchored {
		name, _, _ := strings.Cut(kv, "=")
		if !dropsEnv(name) {
			out = append(out, kv)
		}
	}
	out = append(out, "PWD="+v.cwd, "TMPDIR="+v.tmp, "TMP="+v.tmp, "TEMP="+v.tmp)
	out = stripSocketEnv(out)
	off, err := toolingEnv(out, def, v.answerRel())
	if err != nil {
		return nil, err
	}
	return hostsandbox.OverrideEnv(out, slices.Concat(tempEnv(def, v.tmp), def.ReviewEnv, off)), nil
}

// answerRel is the answer's folder as the agent names it. A probe has none.
func (v *view) answerRel() string {
	rel, err := filepath.Rel(v.cwd, v.answer)
	if v.answer == "" || err != nil {
		return stateRel
	}
	return filepath.ToSlash(rel)
}

func dropsEnv(name string) bool {
	upper := strings.ToUpper(name)
	return gitcmd.Inherited(name) ||
		slices.ContainsFunc(droppedEnv, func(d string) bool { return strings.EqualFold(d, name) }) ||
		slices.ContainsFunc(droppedEnvPrefixes, func(p string) bool { return strings.HasPrefix(upper, p) })
}

type settled struct {
	strays  []string
	refused []string
}

func (v *view) settle(bundle string, expect expectation) settled {
	var out settled
	v.settleBundle(bundle, expect, &out)
	root, err := pinnedDir(v.cwd)
	if err == nil {
		defer func() { _ = root.Close() }()
	}
	v.treeStrays(root, &out)
	v.wrapperStrays(&out)
	slices.Sort(out.strays)
	return out
}

func pinnedDir(dir string) (*os.Root, error) {
	before, err := hostsandbox.Hold(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist) || err == nil && !before.Info.IsDir():
		before.Close()
		return nil, jq.NewErrf("%s is not a directory", dir)
	case err != nil:
		return nil, jq.Sealed(opOpen+dir, err)
	}
	defer before.Close()
	identityTaken(dir)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, jq.Sealed(opOpen+dir, err)
	}
	if after, err := root.Stat(here); err != nil || !hostsandbox.SameFile(after, before.Info) {
		_ = root.Close()
		return nil, jq.NewErrf("%s changed while it was opened", dir)
	}
	return root, nil
}

func (v *view) settleBundle(bundle string, expect expectation, out *settled) {
	if dir := v.replaced(); dir != "" {
		out.refused = append(out.refused, v.rel+" (its directory "+dir+" was replaced while the agent ran; "+
			"nothing was copied back)")
		return
	}
	from := v.root
	to, err := pinnedDir(bundle)
	if err != nil {
		out.refused = append(out.refused, v.rel+" (the bundle changed while the agent ran)")
		return
	}
	defer func() { _ = to.Close() }()
	seen, complete := map[string]bool{}, true
	//nolint:errcheck // best effort: an entry the walk cannot read is never copied back
	_ = fs.WalkDir(from.FS(), here, func(rel string, d fs.DirEntry, err error) error {
		if err != nil {
			complete = false
			out.refused = append(out.refused, path.Join(v.rel, rel)+" (unreadable)")
			return nil //nolint:nilerr // an unreadable entry is never copied back, only named
		}
		if !d.IsDir() {
			seen[rel] = true
			v.settleOne(from, to, rel, d, expect(rel), out)
		}
		return nil
	})
	if complete {
		v.deletedSeeds(seen, out)
	}
}

func (v *view) deletedSeeds(seen map[string]bool, out *settled) {
	for rel := range v.seed {
		if !seen[rel] {
			out.strays = append(out.strays, v.rel+slash+rel)
		}
	}
}

func (v *view) settleOne(from, to *os.Root, rel string, d fs.DirEntry, limit int64, out *settled) {
	shown := v.rel + slash + rel
	info, held, err := walkedEntry(from, rel, d)
	defer held.Close()
	switch {
	case err != nil:
		out.refused = append(out.refused, shown+" ("+whyUnreadable+")")
	case !v.changed(from, rel, info, limit):
	case limit == 0:
		out.strays = append(out.strays, shown)
	default:
		if why := copyBack(from, to, rel, info, limit); why != "" {
			out.refused = append(out.refused, shown+" ("+why+")")
		}
	}
}

func walkedEntry(root *os.Root, rel string, d fs.DirEntry) (fs.FileInfo, *hostsandbox.Held, error) {
	if root == nil || !d.Type().IsRegular() {
		info, err := d.Info()
		return info, nil, err //nolint:wrapcheck // never shown
	}
	held, err := hostsandbox.HoldIn(root, filepath.FromSlash(rel))
	if err != nil {
		return nil, nil, err //nolint:wrapcheck // never shown
	}
	identityTaken(filepath.Join(root.Name(), filepath.FromSlash(rel)))
	return held.Info, held, nil
}

func (v *view) changed(from *os.Root, rel string, info fs.FileInfo, limit int64) bool {
	seed, ok := v.seed[rel]
	if !ok || !info.Mode().IsRegular() || info.Mode() != seed.mode ||
		info.Size() != seed.size || !info.ModTime().Equal(seed.mtime) {
		return true
	}
	if seed.sum == ([sha256.Size]byte{}) {
		return false
	}
	readCap := limit
	if readCap == 0 {
		readCap = seed.size
	}
	raw, _, why := readPinned(from, rel, info, readCap)
	return why != "" || sha256.Sum256(raw) != seed.sum
}

func readPinned(root *os.Root, rel string, walked fs.FileInfo, limit int64) (raw []byte, opened fs.FileInfo, why string) {
	f, err := readcommon.OpenNoFollowIn(root, filepath.FromSlash(rel))
	if err != nil {
		return nil, nil, whyUnreadable
	}
	defer func() { _ = f.Close() }()
	opened, err = f.Stat()
	switch {
	case err != nil:
		return nil, nil, whyUnreadable
	case !opened.Mode().IsRegular():
		return nil, nil, whyNotRegular
	case readcommon.OpenedHasHardLinks(f, opened):
		return nil, nil, "a hard link"
	case !hostsandbox.SameFile(opened, walked):
		return nil, nil, "replaced while it was read"
	case opened.Size() > limit:
		return nil, nil, oversized(limit)
	}
	raw, err = io.ReadAll(io.LimitReader(f, limit+1))
	switch {
	case err != nil:
		return nil, nil, whyUnreadable
	case int64(len(raw)) > limit:
		return nil, nil, oversized(limit)
	}
	return raw, opened, ""
}

func oversized(limit int64) string {
	return fmt.Sprintf("over %d MiB", max(1, limit/mebibyte))
}

func copyBack(from, to *os.Root, rel string, walked fs.FileInfo, limit int64) string {
	switch {
	case walked.Mode()&fs.ModeSymlink != 0:
		return "a symlink"
	case !walked.Mode().IsRegular():
		return whyNotRegular
	}
	raw, opened, why := readPinned(from, rel, walked, limit)
	if why != "" {
		return why
	}
	name := filepath.FromSlash(rel)
	if dirInfo, err := to.Lstat(filepath.Dir(name)); err != nil || !dirInfo.IsDir() {
		return "its bundle directory is missing"
	}
	if err := atomic.WriteFileModeInAt(to, name, raw, roundEvidenceMode, opened.ModTime()); err != nil {
		return "could not be written to the bundle"
	}
	return ""
}

func (v *view) treeStrays(root *os.Root, out *settled) {
	seen := map[string]bool{}
	//nolint:errcheck // best effort: a write the walk cannot read is still discarded
	_ = walkRel(v.cwd, func(_, rel string, d fs.DirEntry) error {
		switch {
		case rel == v.rel, rel == gitDir:
			return filepath.SkipDir
		case d.IsDir():
			return nil
		}
		seen[rel] = true
		if v.treeChanged(root, rel, d) {
			out.strays = append(out.strays, rel)
		}
		return nil
	})
	for rel := range v.tree {
		if !seen[rel] {
			out.strays = append(out.strays, rel)
		}
	}
}

func (v *view) treeChanged(root *os.Root, rel string, d fs.DirEntry) bool {
	want, ok := v.tree[rel]
	info, held, err := walkedEntry(root, rel, d)
	defer held.Close()
	if !ok || err != nil || !info.Mode().IsRegular() || info.Mode() != want.mode ||
		info.Size() != want.size || !info.ModTime().Equal(want.mtime) {
		return true
	}
	if root == nil || want.sum == ([sha256.Size]byte{}) {
		return false
	}
	raw, _, why := readPinned(root, rel, info, want.size)
	return why != "" || sha256.Sum256(raw) != want.sum
}

func (v *view) wrapperStrays(out *settled) {
	entries, err := os.ReadDir(v.wrapper)
	if err != nil {
		return
	}
	for _, e := range entries {
		if p := filepath.Join(v.wrapper, e.Name()); p != v.cwd && p != v.tmp {
			out.strays = append(out.strays, up+slash+e.Name())
		}
	}
}

type expectation func(rel string) int64

func expectedArtifacts(own, artifact string, chunks []string) expectation {
	main := path.Join(own, artifact)
	review := own == here && artifact == reviewFile
	return func(rel string) int64 {
		switch {
		case rel == main:
			return maxArtifactBytes
		case !review:
			return 0
		case rel == readcommon.CostFile, rel == "validation.json", rel == "verification.json":
			return maxArtifactBytes
		}
		dir, name := path.Split(rel)
		if stem, ok := strings.CutSuffix(name, ".cost.json"); ok && dir == "chunks/" && slices.Contains(chunks, stem) {
			return maxChunkCostBytes
		}
		return 0
	}
}

func (st *state) warnSettled(agent string, s *settled) {
	if len(s.strays) > 0 {
		st.warn(core.Msgf("%s wrote outside its review artifacts: %s — none of it was copied back; "+
			"it stayed in the disposable review snapshot, which is deleted", agent, capList(s.strays)))
	}
	if len(s.refused) > 0 {
		st.warn(core.Msgf("%s left %s in the review snapshot — not copied back to the bundle",
			agent, capList(s.refused)))
	}
}

func (st *state) warnDropped(dropped []string) {
	if len(dropped) == 0 {
		return
	}
	msg := core.Msgf("the review snapshot leaves out the tree's %d symlink(s): %s — a review reads files, "+
		"and a link could lead out of the snapshot", len(dropped), capList(dropped))
	if !slices.Contains(st.warnings, msg) {
		st.warn(msg)
	}
}

func capList(items []string) string {
	if len(items) <= shownStrays {
		return strings.Join(items, ", ")
	}
	return strings.Join(items[:shownStrays], ", ") + fmt.Sprintf(", and %d more", len(items)-shownStrays)
}

var errNoWorkspace = jq.NewErr("no review snapshot for this launch")

func (st *state) spawnReview(ctx context.Context, args *launchArgs, argv []string, tap *agentusage.Tap) (*core.Result, error) {
	bundle, own, err := reviewDirs(&args.target)
	if err != nil {
		return nil, &core.StartError{Err: err}
	}
	if st.ws == nil {
		return nil, &core.StartError{Err: errNoWorkspace}
	}
	expect := expectedArtifacts(own, args.target.artifact, readcommon.ManifestChunks(bundle))
	v, err := st.ws.open(ctx, bundle, own, expect, args.timeout, args.def.ReviewOmits.Paths...)
	if err != nil {
		return nil, st.viewFailure(ctx, err)
	}
	defer v.closeRoot()
	if err := st.shut(args, v); err != nil {
		return nil, st.viewFailure(ctx, errors.Join(err, v.discard()))
	}
	st.warnDropped(v.dropped)
	st.warnMasked(v.masked.paths)
	st.warnWithheld(v.secrets.left.paths)
	res, err := st.spawnBoxed(ctx, args, withheldNote(maskedNote(argv, v.masked.entries), v.secrets.left.entries), tap, v)
	if res != nil {
		s := v.settle(bundle, expect)
		st.warnSettled(args.def.Name, &s)
	}
	if rerr := v.discard(); rerr != nil {
		st.warn(fmt.Sprintf("review snapshot cleanup: %s was not fully removed (%v); remove it by hand", v.wrapper, rerr))
	}
	return res, err
}

func unbuiltSandbox(err error) error {
	if policy, refused := errors.AsType[*policyError](err); refused {
		return &core.StartError{Err: policy}
	}
	return &core.StartError{Err: jq.NewErrf("could not build its review sandbox (%v) — nothing ran", err)}
}

func (st *state) spawnBoxed(ctx context.Context, args *launchArgs, argv []string, tap *agentusage.Tap, v *view,
) (*core.Result, error) {
	env, err := v.env(st.childEnv(), &args.def)
	if err != nil {
		return nil, &core.StartError{Err: &policyError{err: err}}
	}
	if st.box == nil && core.StartsHostProcesses(st.commander()) {
		return nil, &core.StartError{Err: errNoBox}
	}
	env, err = st.throwawayHomes(&args.def, v, env)
	if err != nil {
		return nil, err
	}
	if !st.box.sandboxed() {
		return st.spawnBare(ctx, args, argv, tap, v, env)
	}
	env = hostsandbox.OverrideEnv(env, st.box.trustEnv(env))
	return relaunched(ctx, st.box, func(box *reviewBox) (*core.Result, error) {
		launch, err := box.launch(v.cwd)
		defer st.dropLaunch(launch)
		if err != nil {
			return nil, &core.StartError{Err: jq.NewErrf("could not build its review sandbox (%v) — nothing ran", err)}
		}
		return st.spawnHeld(ctx, args, argv, tap, v, launch.box, env)
	})
}

func (st *state) spawnBare(ctx context.Context, args *launchArgs, argv []string, tap *agentusage.Tap, v *view,
	env []string,
) (*core.Result, error) {
	if err := st.refuseShared(v.cwd); err != nil {
		return nil, &core.StartError{Err: err}
	}
	if err := st.checkOwnBox(ctx, args, v, env); err != nil {
		return nil, err
	}
	return st.spawnAt(ctx, args.bin, argv, args.timeout, tap, v.cwd, env, false)
}

// answers are the folders of the copy that stay writable, none for all of it.
func (v *view) answers(treeOpen bool) []string {
	if treeOpen {
		return nil
	}
	return []string{v.answer, v.tmp}
}

func (st *state) spawnHeld(ctx context.Context, args *launchArgs, argv []string, tap *agentusage.Tap, v *view,
	box *reviewBox, env []string,
) (*core.Result, error) {
	hidden, err := box.hiddenFiles()
	if err != nil {
		return nil, unbuiltSandbox(err)
	}
	attach := st.attachesServer(box, &args.def)
	launch, err := st.wrapLaunch(ctx, box, env, func(own *reviewBox) ([]string, error) {
		inner := resolvedArgv(args, argv)
		if attach {
			port, perr := pickLoopbackPort(ctx)
			if perr != nil {
				return nil, jq.Sealed("choose the private server's port", perr)
			}
			own.serverPort = port
			inner = attachArgv(&args.def, inner, port)
		}
		own.answers = v.answers(own.treeOpen)
		return own.wrap(v.wrapper, args.bin, inner)
	})
	if err != nil {
		return nil, unbuiltSandbox(err)
	}
	defer launch.close(args.def.Name)
	st.warnOnce(launch.box.notes)
	return gatedStart(launch.box, hidden, launch.argv, func(held []string, files []*os.File) (*core.Result, error) {
		return st.spawnAt(ctx, "", held, args.timeout, tap, v.cwd, launch.env, true, files...)
	})
}

func (st *state) warnOnce(notes []string) {
	for _, note := range notes {
		if !slices.Contains(st.warnings, note) {
			st.warn(note)
		}
	}
}

func gatedStart(box *reviewBox, hidden *hostsandbox.Hidden, argv []string,
	spawn func(held []string, files []*os.File) (*core.Result, error),
) (*core.Result, error) {
	var res *core.Result
	var runErr error
	err := box.gated(hidden, argv, func(held []string, files []*os.File) (string, error) {
		res, runErr = spawn(held, files)
		if res == nil {
			return "", runErr
		}
		return res.OwnOutput(), runErr
	})
	if err != nil {
		return nil, &core.StartError{Err: err}
	}
	return res, runErr
}

func resolvedArgv(args *launchArgs, argv []string) []string {
	inner := slices.Clone(argv)
	if args.bin != "" {
		inner[0] = args.bin
	}
	return inner
}

var errNoBox = jq.NewErr("no review sandbox decision for this launch")

func reviewDirs(target *launchTarget) (bundle, own string, err error) {
	bundle = target.evidence
	if bundle == "" {
		bundle = target.output
	}
	own, err = filepath.Rel(bundle, target.output)
	if err != nil || own == up || strings.HasPrefix(own, up+string(filepath.Separator)) {
		return "", "", jq.NewErrf("its output %s is outside the bundle", target.output)
	}
	return bundle, filepath.ToSlash(own), nil
}

func (st *state) viewFailure(ctx context.Context, err error) error {
	if errors.Is(err, errSnapshotTimeout) {
		return &core.StartError{Err: errSnapshotTimeout}
	}
	if ctx.Err() != nil {
		return &core.StartError{Err: ctx.Err()}
	}
	return &core.StartError{Err: jq.NewErrf("could not make its review snapshot of %s (%v) — a review "+
		"runs only in a disposable snapshot of the reviewed tree, never in your checkout; nothing ran",
		contenttree.Resolved(st.workDir()), err)}
}

func (st *state) closeWorkspace(context.Context) {
	if st.ws == nil {
		return
	}
	if err := st.ws.close(); err != nil {
		st.warn(fmt.Sprintf("review snapshot cleanup: the snapshot was not fully removed (%v); "+
			"a later run sweeps it", err))
	}
}
