package pack

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/gitcmd"
	"github.com/stainless-code/verdict/internal/gitsource"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/storepath"
)

const (
	sourceDirPrefix = "dir:"
	sourceGitPrefix = "git:"
	refSep          = "@"
	invalidSource   = "<invalid source>"
	packDirPerm     = 0o755
	shaHexLen       = 40
	stagingDot      = "."
	revParseArgs    = 3
	revParseIndex   = 1
)

const packCloneTimeout = 5 * time.Minute

// CodeBadPackSource is the refusal for a remote-shaped source the git
// allowlist rejects.
const CodeBadPackSource = "bad-pack-source"

// CodePackGitFailed is the refusal for a git call the pack clone could not
// complete.
const CodePackGitFailed = "pack-git-failed"

// CodePackStagingStale is the refusal for a crashed re-add's staging or
// backup sibling the sweep cannot remove.
const CodePackStagingStale = "pack-staging-stale"

// AddRequest wires one `pack add <dir|git-url>[@ref]` run.
type AddRequest struct {
	core.ReadRequest
	Source string
}

// AddData is the pack add --json data profile.
type AddData struct {
	Pack         Entry   `json:"pack"`
	PreviousHash *string `json:"previous_hash"`
	Replaced     bool    `json:"replaced"`
}

// Wire renders the add data in published wire order.
func (d *AddData) Wire() *jq.Obj {
	if d == nil {
		return jq.NewObj("pack", nil, "replaced", false, "previous_hash", nil)
	}
	return jq.NewObj(
		"pack", core.Wire(&d.Pack),
		"replaced", d.Replaced,
		"previous_hash", d.PreviousHash,
	)
}

// AddResponse carries the envelope inputs and the human lines.
//
//nolint:govet // the envelope fields read in render order
type AddResponse struct {
	Data     *AddData
	Human    []string
	Warnings []string
	At       string
	Next     string
}

// RunAdd vendors one validated pack under .verdict/packs/<slug>/ and pins it
// in .verdict/verdict.lock.
func RunAdd(ctx context.Context, req *AddRequest) (*AddResponse, *core.RefusalError) {
	if err := ctx.Err(); err != nil {
		return nil, &core.RefusalError{Code: canceledCode, Message: "canceled before pack add completed"}
	}
	src, ref := addSource(ctx, req)
	if ref != nil {
		return nil, ref
	}
	defer src.cleanup()
	root := req.RepoRootPath()
	lock, p, old, ref := loadAdd(root, src)
	if ref != nil {
		return nil, ref
	}
	slug := packSlug(p.Name)
	entry := LockEntry{
		Name: p.Name, Source: src.label, Version: p.Version, Hash: p.Hash,
	}
	entry.Sig = LockSig(&entry)
	next := upsertLock(lock, &entry)
	if _, ref := encodeLock(next); ref != nil {
		return nil, ref
	}
	backup, ref := vendorPack(root, src.dir, slug, p)
	if ref != nil {
		return nil, ref
	}
	warning, ref := commitAdd(root, slug, backup, next)
	if ref != nil {
		return nil, ref
	}
	resp := addResponse(p, &entry, old, slug)
	if warning != "" {
		resp.Warnings = []string{warning}
		req.Warn(warning)
	}
	return resp, nil
}

func commitAdd(root, slug, backup string, lock *Lock) (string, *core.RefusalError) {
	if ref := writeLock(root, lock); ref != nil {
		if err := undoVendored(root, slug, backup); err != nil {
			return "", cleanupStageFailure(ref, err)
		}
		return "", ref
	}
	if err := dropVendoredBackup(root, backup); err != nil {
		leftover := path.Join(RepoPacksDir, backup)
		return fmt.Sprintf(
			"pack add installed %s/%s, but the previous tree at %s could not be removed: %v — delete it by hand; the loader ignores it",
			RepoPacksDir, slug, leftover, err), nil
	}
	return "", nil
}

func loadAdd(root string, src *packSource) (*Lock, *Pack, *LockEntry, *core.RefusalError) {
	if sameTree(filepath.Join(root, filepath.FromSlash(RepoPacksDir)), src.dir) {
		return nil, nil, nil, badPack(fmt.Sprintf(
			"pack source %q is inside %s — it is already vendored", displaySource(src.label), RepoPacksDir))
	}
	p, ref := LoadDir(src.dir)
	if ref != nil {
		return nil, nil, nil, ref
	}
	if p == nil {
		return nil, nil, nil, badPack(fmt.Sprintf("pack source %q carries no %s", displaySource(src.label), ManifestFile))
	}
	if ref := checkReservedNamespace(Origin{Layer: LayerRepo, Pack: p}); ref != nil {
		return nil, nil, nil, ref
	}
	lock, ref := loadLock(root)
	if ref != nil {
		return nil, nil, nil, ref
	}
	slug := packSlug(p.Name)
	if ref := checkSlugOwner(root, lock, p.Name, slug); ref != nil {
		return nil, nil, nil, ref
	}
	var old *LockEntry
	if existing := lockEntry(lock, p.Name); existing != nil {
		previous := *existing
		old = &previous
	}
	return lock, p, old, nil
}

func checkSlugOwner(root string, lock *Lock, name, slug string) *core.RefusalError {
	if ref := lockSlugConflict(lock, name, slug); ref != nil {
		return ref
	}
	dir := filepath.Join(root, filepath.FromSlash(RepoPacksDir), slug)
	if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return badPack(fmt.Sprintf("inspect %s/%s: %v", RepoPacksDir, slug, err))
	}
	if lockEntry(lock, name) != nil {
		return nil
	}
	existing, ref := LoadDir(dir)
	if ref == nil && existing != nil && existing.Name == name {
		return nil
	}
	return badPack(fmt.Sprintf(
		"%s/%s is not named by %s — remove it or re-add the pack it holds",
		RepoPacksDir, slug, LockFile))
}

func lockSlugConflict(lock *Lock, name, slug string) *core.RefusalError {
	if lock == nil {
		return nil
	}
	for i := range lock.Packs {
		other := &lock.Packs[i]
		if other.Name != name && packSlug(other.Name) == slug {
			return badPack(fmt.Sprintf(
				"pack %s would vendor over %s at %s/%s — rename one pack",
				name, other.Name, RepoPacksDir, slug))
		}
	}
	return nil
}

func addResponse(p *Pack, entry *LockEntry, old *LockEntry, slug string) *AddResponse {
	data := &AddData{
		Pack: Entry{
			Name: p.Name, Version: p.Version, Layer: string(LayerRepo),
			Source: path.Join(RepoPacksDir, slug), Hash: p.Hash,
			Lenses: lensIDsOf(p), Rules: ruleIDsOf(p),
		},
	}
	source := displaySource(entry.Source)
	line := fmt.Sprintf("added %s@%s source=%s sha256:%s", p.Name, p.Version, source, p.Hash)
	if old != nil {
		data.Replaced = true
		previous := old.Hash
		data.PreviousHash = &previous
		line = fmt.Sprintf("updated %s@%s source=%s sha256:%s -> sha256:%s",
			p.Name, p.Version, source, previous, p.Hash)
	}
	return &AddResponse{
		Next:  "commit .verdict/verdict.lock with the vendored pack, then run 'verdict pack list'",
		Human: []string{line},
		Data:  data,
	}
}

func lensIDsOf(p *Pack) []string {
	ids := make([]string, len(p.Lenses))
	for i := range p.Lenses {
		ids[i] = p.Lenses[i].ID
	}
	return ids
}

func ruleIDsOf(p *Pack) []string {
	ids := make([]string, len(p.Rules))
	for i := range p.Rules {
		ids[i] = p.Rules[i].ID
	}
	return ids
}

type packSource struct {
	cleanup func()
	dir     string
	label   string
}

func addSource(ctx context.Context, req *AddRequest) (*packSource, *core.RefusalError) {
	source := strings.TrimSpace(req.Source)
	if src, ok := parseGitSource(source); ok {
		return cloneSource(ctx, req, src.url, src.ref, refByName, rootSelf)
	}
	if strings.HasPrefix(source, "-") {
		return nil, badPack(fmt.Sprintf("pack source %q starts with '-'", displaySource(source)))
	}
	if looksLikeGitSource(source) || secretShaped(source) {
		return nil, badPackSource(fmt.Sprintf(
			"pack source %q is not an allowlisted git remote", displaySource(source)))
	}
	dir, err := filepath.Abs(source)
	if err != nil {
		return nil, badPack(fmt.Sprintf("pack source %q cannot be resolved: %v", displaySource(source), err))
	}
	label := sourceDirPrefix + filepath.ToSlash(source)
	if !validLockSource(label) {
		return nil, badPack(fmt.Sprintf("pack source %q cannot be recorded in %s", displaySource(label), LockFile))
	}
	return &packSource{dir: dir, label: label, cleanup: func() {}}, nil
}

func badPackGitFailed(reason string) *core.RefusalError {
	return &core.RefusalError{Code: CodePackGitFailed, Message: core.Msgf("%s", reason)}
}

func badPackSource(reason string) *core.RefusalError {
	return &core.RefusalError{Code: CodeBadPackSource, Message: core.Msgf("%s", reason)}
}

type gitSource struct {
	url string
	ref string
}

func parseGitSource(s string) (gitSource, bool) {
	src, ok := gitsource.Parse(s)
	if !ok {
		return gitSource{}, false
	}
	return gitSource{url: src.URL, ref: src.Ref}, true
}

func looksLikeGitSource(s string) bool { return gitsource.LooksLike(s) }

func secretShaped(s string) bool { return gitsource.SecretShaped(s) }

func displaySource(raw string) string {
	switch {
	case raw == "builtin" || strings.HasPrefix(raw, "builtin:") || strings.HasPrefix(raw, RepoPacksDir+"/"):
		return raw
	case strings.HasPrefix(raw, sourceDirPrefix):
		return displayDirSource(raw)
	case strings.HasPrefix(raw, sourceGitPrefix):
		return displayGitSource(raw)
	}
	if g, ok := parseGitSource(raw); ok {
		return g.url
	}
	if validDirSource(raw) && !secretShaped(raw) {
		return sourceDirPrefix + raw
	}
	return invalidSource
}

func displayDirSource(raw string) string {
	dir, _ := strings.CutPrefix(raw, sourceDirPrefix)
	if validDirSource(dir) && !secretShaped(dir) {
		return raw
	}
	return invalidSource
}

func displayGitSource(raw string) string {
	rest, _ := strings.CutPrefix(raw, sourceGitPrefix)
	at := strings.LastIndex(rest, refSep)
	if at <= 0 || !hex40(rest[at+1:]) {
		return invalidSource
	}
	g, ok := parseGitSource(rest[:at])
	if !ok || g.ref != "" || raw != sourceGitPrefix+g.url+rest[at:] {
		return invalidSource
	}
	return raw
}

const checkoutSub = "checkout"

const gitFatalExit = 128

func gitFailure(sub string, exit int) string {
	switch {
	case sub == "clone" && exit == gitFatalExit:
		return "the remote refused the clone (the repository or ref was not found, " +
			"authentication failed, or the network is down) — check the source, the ref, and your access"
	case sub == "clone":
		return fmt.Sprintf("the clone exited %d — check the source and your access", exit)
	case sub == "rev-parse":
		return "the clone carries no resolvable HEAD commit"
	case sub == checkoutSub:
		return "the resolved commit could not be checked out"
	}
	return fmt.Sprintf("exit %d", exit)
}

type refMode int

const (
	refByName refMode = iota
	refByGitRef
)

func cloneSource(
	ctx context.Context, req *AddRequest, url, refName string, mode refMode, bound string,
) (*packSource, *core.RefusalError) {
	cmdr := req.Commander
	if cmdr == nil {
		return nil, &core.RefusalError{Code: "internal", Message: "pack add git source needs a command runner"}
	}
	tmp, err := os.MkdirTemp("", "verdict-pack-")
	if err != nil {
		return nil, badPack(fmt.Sprintf("could not create a pack work dir: %v", err))
	}
	if tmp, err = filepath.Abs(tmp); err != nil {
		return nil, badPack(fmt.Sprintf("could not create a pack work dir: %v", err))
	}
	cleanup := func() { _ = storepath.RemoveAll(tmp) }
	if ref := prepareGitEnv(tmp); ref != nil {
		cleanup()
		return nil, ref
	}
	env := gitEnv(runtimeEnv(req), tmp)
	clone := cloneDir(tmp)
	gctx, cancel := context.WithTimeout(ctx, packCloneTimeout)
	defer cancel()
	if ref := gitClone(gctx, cmdr, env, tmp, url, refName, bound, mode); ref != nil {
		cleanup()
		return nil, ref
	}
	sha, ref := resolveClone(gctx, cmdr, env, clone, url, bound)
	if ref != nil {
		cleanup()
		return nil, ref
	}
	return &packSource{
		dir: clone, label: sourceGitPrefix + url + refSep + sha, cleanup: cleanup,
	}, nil
}

func resolveClone(
	ctx context.Context, cmdr core.Commander, env []string, clone, url, bound string,
) (string, *core.RefusalError) {
	sha, ref := runGitPack(ctx, cmdr, env, clone, "rev-parse", "HEAD")
	if ref != nil {
		return "", ref
	}
	if !hex40(sha) {
		return "", badPack(fmt.Sprintf("git remote %q resolved HEAD to %q, not a 40-hex commit",
			displaySource(url), sha))
	}
	if ref := runGitPackOK(ctx, cmdr, env, clone, checkoutSub, "--detach", sha); ref != nil {
		return "", ref
	}
	if err := storepath.RemoveAll(filepath.Join(clone, ".git")); err != nil {
		return "", badPack(fmt.Sprintf("clean the pack clone metadata: %v", err))
	}
	return sha, checkCloneBounds(clone, bound)
}

func prepareGitEnv(tmp string) *core.RefusalError {
	for _, dir := range []string{"home", "cache", "config", "data", "state"} {
		if err := storepath.MkdirAll(filepath.Join(tmp, dir), packDirPerm); err != nil {
			return badPack(fmt.Sprintf("could not create the pack work dir: %v", err))
		}
	}
	return nil
}

func gitClone(
	ctx context.Context, cmdr core.Commander, env []string, tmp, url, refName, bound string, mode refMode,
) *core.RefusalError {
	clone := cloneDir(tmp)
	if mode == refByGitRef || hex40(refName) {
		return gitClonePinned(ctx, cmdr, env, url, refName, bound, clone)
	}
	args := []string{"--depth=1", "--no-tags", "--no-recurse-submodules"}
	if refName != "" {
		args = append(args, "--branch", refName)
	}
	args = append(args, url, clone)
	_, ref := runGitPack(ctx, cmdr, env, "", "clone", args...)
	return ref
}

// `git clone --branch v1.2.3` resolves refs/heads/v1.2.3 before
// refs/tags/v1.2.3, so a branch named after the pin hijacks it.
func gitClonePinned(
	ctx context.Context, cmdr core.Commander, env []string, url, ref, bound, clone string,
) *core.RefusalError {
	if _, got := runGitPack(ctx, cmdr, env, "", "init", clone); got != nil {
		return got
	}
	if got := runGitPackOK(ctx, cmdr, env, clone, "remote", "add", "origin", url); got != nil {
		return got
	}
	if _, got := runGitPack(ctx, cmdr, env, clone, "fetch",
		"--depth=1", "--no-tags", "--no-recurse-submodules", "origin", pinRefspec(ref)); got != nil {
		return got
	}
	if got := sparseCheckoutBound(ctx, cmdr, env, clone, bound); got != nil {
		return got
	}
	return runGitPackOK(ctx, cmdr, env, clone, checkoutSub, "--detach", "FETCH_HEAD")
}

func cloneDir(tmp string) string { return filepath.Join(tmp, "repo") }

const tagsPrefix = "refs/tags/"

func pinRefspec(ref string) string {
	if hex40(ref) {
		return ref
	}
	return tagsPrefix + ref
}

// Cone mode needs git 2.26.
func sparseCheckoutBound(
	ctx context.Context, cmdr core.Commander, env []string, clone, bound string,
) *core.RefusalError {
	if bound == "" || bound == rootSelf {
		return nil
	}
	if _, ref := runGitPack(ctx, cmdr, env, clone, "sparse-checkout", "init", "--cone"); ref != nil {
		return ref
	}
	return runGitPackOK(ctx, cmdr, env, clone, "sparse-checkout", "set", bound)
}

var gitOptions = []string{"-c", "protocol.file.allow=never"}

func runtimeEnv(req *AddRequest) []string {
	if req.Runtime == nil {
		return nil
	}
	out := make([]string, 0, len(req.Env))
	for key, value := range req.Env {
		out = append(out, key+"="+value)
	}
	return out
}

func gitEnv(base []string, tmp string) []string {
	out := make([]string, 0, len(base))
	for _, pair := range base {
		key, _, _ := strings.Cut(pair, "=")
		if scrubGitEnv(key) {
			continue
		}
		out = append(out, pair)
	}
	out = append(out,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
		"HOME="+filepath.Join(tmp, "home"),
		"XDG_CACHE_HOME="+filepath.Join(tmp, "cache"),
		"XDG_CONFIG_HOME="+filepath.Join(tmp, "config"),
		"XDG_DATA_HOME="+filepath.Join(tmp, "data"),
		"XDG_STATE_HOME="+filepath.Join(tmp, "state"),
	)
	slices.Sort(out)
	return out
}

func scrubGitEnv(key string) bool {
	switch key {
	case "HOME", "XDG_CACHE_HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME",
		"GIT_TERMINAL_PROMPT", "GIT_TEMPLATE_DIR":
		return true
	}
	return gitcmd.Inherited(key) || gitcmd.TransportHelper(key) || strings.HasPrefix(key, "GIT_CONFIG_")
}

func runGitPack(
	ctx context.Context, cmdr core.Commander, env []string, dir, sub string, args ...string,
) (string, *core.RefusalError) {
	argv := gitcmd.Argv(dir, slices.Concat(gitOptions, []string{sub}, args)...)
	res, err := cmdr.Run(ctx, &core.Command{Argv: argv, Env: gitcmd.Env(env), OutputCap: MaxPackBytes})
	if err != nil {
		if _, ok := errors.AsType[*core.MissingToolError](err); ok {
			return "", &core.RefusalError{Code: "missing-tool", Message: "git is not on PATH"}
		}
		return "", badPackGitFailed(fmt.Sprintf(
			"git %s could not run — check that git works in this shell, then re-run", sub))
	}
	if res.TimedOut {
		return "", badPackGitFailed(fmt.Sprintf(
			"git %s ran out of the five-minute pack budget — check the network and re-run", sub))
	}
	if res.ExitCode != 0 {
		return "", badPackGitFailed(fmt.Sprintf("git %s failed: %s", sub, gitFailure(sub, res.ExitCode)))
	}
	if res.StdoutTruncated {
		return "", tooLarge("git " + sub + " output is over its cap")
	}
	return strings.TrimSpace(res.Stdout), nil
}

func runGitPackOK(
	ctx context.Context, cmdr core.Commander, env []string, dir, sub string, args ...string,
) *core.RefusalError {
	_, ref := runGitPack(ctx, cmdr, env, dir, sub, args...)
	return ref
}

func checkCloneBounds(dir, bound string) *core.RefusalError {
	if ref := checkBoundComponents(dir, bound); ref != nil {
		return ref
	}
	root, ok, ref := cloneBoundRoot(dir, bound)
	if ref != nil {
		return ref
	}
	if !ok {
		return nil
	}
	count := 0
	var total int64
	err := filepath.WalkDir(root, func(_ string, entry fs.DirEntry, walkErr error) error {
		return chargeCloneEntry(entry, walkErr, &count, &total)
	})
	if err == nil {
		return nil
	}
	if ref, ok := errors.AsType[*core.RefusalError](err); ok {
		return ref
	}
	return badPack(fmt.Sprintf("inspect the git clone: %v", err))
}

func cloneBoundRoot(dir, bound string) (string, bool, *core.RefusalError) {
	root := dir
	if bound != "" && bound != rootSelf {
		root = filepath.Join(dir, filepath.FromSlash(bound))
	}
	if _, err := os.Lstat(root); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", false, nil
		}
		return "", false, badPack(fmt.Sprintf("inspect the git clone: %v", err))
	}
	return root, true, nil
}

func checkBoundComponents(dir, bound string) *core.RefusalError {
	if bound == "" || bound == rootSelf {
		return nil
	}
	cur := dir
	for seg := range strings.SplitSeq(bound, "/") {
		cur = filepath.Join(cur, seg)
		if ref, stop := checkBoundComponent(cur, bound); stop {
			return ref
		}
	}
	return nil
}

func checkBoundComponent(component, bound string) (*core.RefusalError, bool) {
	info, err := os.Lstat(component)
	switch {
	case err != nil && errors.Is(err, fs.ErrNotExist):
		return nil, true
	case err != nil:
		return badPack(fmt.Sprintf("inspect the git clone: %v", err)), true
	case !info.IsDir():
		return &core.RefusalError{Code: CodePackUnsafePath, Message: core.Msgf(
			"the git clone's %q is not a real directory under the clone root — "+
				"symlinked and special pack roots are refused", filepath.ToSlash(bound))}, true
	}
	return nil, false
}

func chargeCloneEntry(entry fs.DirEntry, walkErr error, count *int, total *int64) error {
	if walkErr != nil {
		return walkErr
	}
	if entry.IsDir() {
		return nil
	}
	info, err := entry.Info()
	if err != nil {
		return jq.Sealed("inspect "+entry.Name(), err)
	}
	if !info.Mode().IsRegular() {
		return nil
	}
	*count++
	*total += info.Size()
	if *count > MaxFiles {
		return tooLarge(fmt.Sprintf("the git clone carries more than %d files", MaxFiles))
	}
	if *total > MaxPackBytes {
		return tooLarge(fmt.Sprintf("the git clone is over the %d-byte total cap", MaxPackBytes))
	}
	return nil
}

func vendorPack(root, srcDir, slug string, p *Pack) (string, *core.RefusalError) {
	src, err := os.OpenRoot(srcDir)
	if err != nil {
		return "", badPack(fmt.Sprintf("open pack source %s: %v", srcDir, err))
	}
	defer func() { _ = src.Close() }()
	dest, packsDir, ref := openPacksRoot(root)
	if ref != nil {
		return "", ref
	}
	defer func() { _ = dest.Close() }()
	if ref := sweepStaleVendored(packsDir, slug); ref != nil {
		return "", ref
	}
	stage, ref := stageVendored(src, packsDir, slug, p)
	if ref != nil {
		return "", ref
	}
	backup, swapRef := swapVendored(dest, packsDir, slug, stage)
	if cleanupErr := storepath.RemoveAll(stage); cleanupErr != nil {
		if swapRef != nil {
			return "", cleanupStageFailure(swapRef, cleanupErr)
		}
		return "", badPack(fmt.Sprintf("remove the %s staging tree: %v", RepoPacksDir, cleanupErr))
	}
	return backup, swapRef
}

func sweepStaleVendored(packsDir, slug string) *core.RefusalError {
	entries, err := os.ReadDir(packsDir)
	if err != nil {
		return badPack(fmt.Sprintf("read %s: %v", RepoPacksDir, err))
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, stagingDot+slug+".tmp-") && !strings.HasPrefix(name, stagingDot+slug+".old-") {
			continue
		}
		if err := storepath.RemoveAll(filepath.Join(packsDir, name)); err != nil {
			return &core.RefusalError{
				Code: CodePackStagingStale,
				Message: core.Msgf("remove the stale %s/%s: %v — delete that path by hand, then re-run",
					RepoPacksDir, name, err),
			}
		}
	}
	return nil
}

// Windows refuses to delete a directory with an open handle.
func stageVendored(src *os.Root, packsDir, slug string, p *Pack) (string, *core.RefusalError) {
	stage, err := storepath.MkdirTemp(packsDir, stagingDot+slug+".tmp-")
	if err != nil {
		return "", badPack(fmt.Sprintf("create a staging directory under %s: %v", RepoPacksDir, err))
	}
	stageRoot, err := os.OpenRoot(stage)
	if err != nil {
		return "", cleanupStageFailure(badPack(
			fmt.Sprintf("open the pack staging directory: %v", err)), storepath.RemoveAll(stage))
	}
	if ref := writeVendored(stageRoot, src, rootSelf, p); ref != nil {
		return "", cleanupStageFailure(ref, closeStage(stageRoot, stage))
	}
	if ref := verifyVendored(stage, rootSelf, p); ref != nil {
		return "", cleanupStageFailure(ref, closeStage(stageRoot, stage))
	}
	if err := stageRoot.Close(); err != nil {
		return "", cleanupStageFailure(badPack(
			fmt.Sprintf("close the pack staging directory: %v", err)), storepath.RemoveAll(stage))
	}
	return stage, nil
}

func closeStage(root *os.Root, stage string) error {
	return errors.Join( //nolint:wrapcheck // wrapOp names each cause; Join only combines them
		wrapOp("close the staging root", root.Close()),
		wrapOp("remove the staging tree", storepath.RemoveAll(stage)),
	)
}

func wrapOp(op string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", op, err) //nolint:wrapcheck // %w preserves the cause; wrapcheck reads the constructor
}

func cleanupStageFailure(ref *core.RefusalError, err error) *core.RefusalError {
	if err == nil {
		return ref
	}
	return &core.RefusalError{
		Code:    ref.Code,
		Message: core.Msgf("%s (staging cleanup failed: %v)", ref.Message, err),
	}
}

func swapVendored(dest *os.Root, packsDir, slug, stage string) (string, *core.RefusalError) {
	backup, ref := backupVendored(dest, packsDir, slug)
	if ref != nil {
		return "", ref
	}
	if err := dest.Rename(filepath.Base(stage), slug); err != nil {
		if backup != "" {
			_ = dest.Rename(backup, slug) //nolint:errcheck // best-effort restore while the refusal is formed
		}
		return "", badPack(fmt.Sprintf("install %s/%s: %v", RepoPacksDir, slug, err))
	}
	return backup, nil
}

func undoVendored(root, slug, backup string) error {
	dest, err := storepath.OpenRoot(filepath.Join(root, filepath.FromSlash(RepoPacksDir)))
	if err != nil {
		return wrapOp("open the pack root", err)
	}
	defer func() { _ = dest.Close() }()
	if backup == "" {
		return wrapOp("remove the new pack tree", dest.RemoveAll(slug))
	}
	if err := dest.RemoveAll(slug); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return wrapOp("remove the new pack tree", err)
	}
	return wrapOp("restore the previous pack tree", dest.Rename(backup, slug))
}

func dropVendoredBackup(root, backup string) error {
	if backup == "" {
		return nil
	}
	dest, err := storepath.OpenRoot(filepath.Join(root, filepath.FromSlash(RepoPacksDir)))
	if err != nil {
		return wrapOp("open the pack root", err)
	}
	defer func() { _ = dest.Close() }()
	return wrapOp("remove the previous pack tree", dest.RemoveAll(backup))
}

func backupVendored(dest *os.Root, packsDir, slug string) (string, *core.RefusalError) {
	if _, err := dest.Lstat(slug); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		return "", badPack(fmt.Sprintf("inspect %s/%s: %v", RepoPacksDir, slug, err))
	}
	holder, err := storepath.MkdirTemp(packsDir, stagingDot+slug+".old-")
	if err != nil {
		return "", badPack(fmt.Sprintf("create a backup directory under %s: %v", RepoPacksDir, err))
	}
	backup := filepath.Base(holder)
	if err := storepath.Remove(holder); err != nil {
		return "", badPack(fmt.Sprintf("prepare the %s/%s backup: %v", RepoPacksDir, slug, err))
	}
	if err := dest.Rename(slug, backup); err != nil {
		return "", badPack(fmt.Sprintf("move the previous %s/%s aside: %v", RepoPacksDir, slug, err))
	}
	return backup, nil
}

func verifyVendored(packsDir, slug string, p *Pack) *core.RefusalError {
	check, ref := LoadAt(packsDir, slug)
	if ref != nil {
		return ref
	}
	if check == nil || check.Hash != p.Hash {
		return badPack(fmt.Sprintf("vendored %s/%s does not reproduce the loaded tree", RepoPacksDir, slug))
	}
	return nil
}

func openPacksRoot(root string) (*os.Root, string, *core.RefusalError) {
	dir := filepath.Join(root, filepath.FromSlash(RepoPacksDir))
	if err := storepath.MkdirAll(dir, packDirPerm); err != nil {
		return nil, "", badPack(fmt.Sprintf("create %s: %v", RepoPacksDir, err))
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, "", badPack(fmt.Sprintf("inspect %s: %v", RepoPacksDir, err))
	}
	if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
		return nil, "", unsafePath(dir)
	}
	handle, err := storepath.OpenRoot(dir)
	if err != nil {
		return nil, "", badPack(fmt.Sprintf("open %s: %v", RepoPacksDir, err))
	}
	return handle, dir, nil
}

func writeVendored(dest, src *os.Root, slug string, p *Pack) *core.RefusalError {
	manifest, err := src.ReadFile(ManifestFile)
	if err != nil {
		return badPack(fmt.Sprintf("read %s from the pack source: %v", ManifestFile, err))
	}
	if err := dest.MkdirAll(slug, packDirPerm); err != nil {
		return badPack(fmt.Sprintf("create %s/%s: %v", RepoPacksDir, slug, err))
	}
	if ref := writeVendoredFile(dest, slug, ManifestFile, manifest); ref != nil {
		return ref
	}
	if ref := writeVendoredLenses(dest, slug, p.Lenses); ref != nil {
		return ref
	}
	if ref := writeVendoredRules(dest, slug, p.Rules); ref != nil {
		return ref
	}
	return writeVendoredExtras(dest, slug, p.files)
}

func writeVendoredLenses(dest *os.Root, slug string, lenses []Lens) *core.RefusalError {
	if ref := writeVendoredDir(dest, slug, LensesDir); ref != nil {
		return ref
	}
	for i := range lenses {
		rel := path.Join(LensesDir, lenses[i].ID+mdExt)
		if ref := writeVendoredFile(dest, slug, rel, lenses[i].Body); ref != nil {
			return ref
		}
	}
	return nil
}

func writeVendoredRules(dest *os.Root, slug string, rules []Rule) *core.RefusalError {
	if ref := writeVendoredDir(dest, slug, RulesDir); ref != nil {
		return ref
	}
	for i := range rules {
		rel := path.Join(RulesDir, rules[i].ID+mdExt)
		if ref := writeVendoredFile(dest, slug, rel, rules[i].Body); ref != nil {
			return ref
		}
	}
	return nil
}

func writeVendoredExtras(dest *os.Root, slug string, files []packFile) *core.RefusalError {
	for i := range files {
		if ref := writeVendoredFile(dest, slug, files[i].path, files[i].body); ref != nil {
			return ref
		}
	}
	return nil
}

func writeVendoredDir(dest *os.Root, slug, dir string) *core.RefusalError {
	if err := dest.MkdirAll(filepath.Join(slug, dir), packDirPerm); err != nil {
		return badPack(fmt.Sprintf("create %s/%s/%s: %v", RepoPacksDir, slug, dir, err))
	}
	return nil
}

func writeVendoredFile(dest *os.Root, slug, rel string, body []byte) *core.RefusalError {
	name := filepath.Join(slug, filepath.FromSlash(rel))
	if err := dest.MkdirAll(filepath.Dir(name), packDirPerm); err != nil {
		return badPack(fmt.Sprintf("create %s/%s/%s: %v", RepoPacksDir, slug, rel, err))
	}
	if err := atomic.WriteFileIn(dest, name, body); err != nil {
		return badPack(fmt.Sprintf("write %s/%s/%s: %v", RepoPacksDir, slug, rel, err))
	}
	return nil
}

func sameTree(dir, target string) bool {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return false
	}
	absPath, err := filepath.Abs(target)
	if err != nil {
		return false
	}
	if rel, relErr := filepath.Rel(absDir, absPath); relErr == nil && insideRel(rel, relErr) {
		return true
	}
	realDir, err := filepath.EvalSymlinks(absDir)
	if err != nil {
		return false
	}
	realPath, err := filepath.EvalSymlinks(absPath)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(realDir, realPath)
	return insideRel(rel, err)
}
