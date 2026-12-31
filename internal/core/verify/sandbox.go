package verifycore

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/storepath"
)

const (
	codeSandboxUnavailable = "sandbox-unavailable"
	bwrapTool              = hostsandbox.BwrapTool
	unshareTool            = "unshare"
	sandboxExecTool        = hostsandbox.SandboxExecTool
	sandboxExecPath        = hostsandbox.SandboxExecPath
	sandboxTmpfs           = hostsandbox.Tmpfs
	sandboxProbeCap        = 4 << 10
	sandboxShellArgs       = 3
	goosLinux              = "linux"

	sandboxMechanismBwrap       = "bwrap"
	sandboxMechanismUnshareNet  = "unshare-net"
	sandboxMechanismSandboxExec = "sandbox-exec"

	sandboxHostTmpDir = "/tmp"

	sandboxProbeScript = `p=$(mktemp "$TMPDIR/verdict-probe.XXXXXX") && printf ok > "$p" && test -s "$p" && rm -f "$p" && test -r .`

	msgSandboxNetworkOnly = "sandbox network-only: unshare --net isolates the network alone — " +
		"no mount, filesystem, or PID isolation; the host filesystem (credential paths, /tmp), " +
		"the command lines of your other programs in /proc (not their environments), and " +
		"filesystem unix sockets (docker.sock, the ssh-agent socket) stay reachable, and a unix " +
		"socket bypasses the network namespace. Use --sandbox with bubblewrap for the full shape (" +
		core.NetworkOnlyURL + ")"

	msgSandboxUnixSockets = "sandbox.verify_unix_sockets is set: the command can connect to any unix socket in " +
		"its view, a container daemon's or a key agent's among them; remove the setting to close them"

	sandboxGitName = ".git"

	sandboxGitObjectsDir = "objects"

	sandboxGitPayloadDepth = 3

	sandboxGitHooksDir = "hooks"

	sandboxGitModulesDir = "modules"

	sandboxGitdirPrefix = "gitdir: "

	sandboxGitPointerCap = 4 << 10

	seatbeltGitComponent = `/(.*/)?\.[Gg][Ii][Tt](/|$)`
)

// sandboxHostTempDirs are the shared host temp roots macOS denies outside the
// per-run private directory. /tmp and /var/tmp are symlinks into /private on
// macOS; both spellings are denied because Seatbelt matches the resolved
// vnode path.
var sandboxHostTempDirs = []string{sandboxHostTmpDir, "/private/tmp", "/var/tmp", "/private/var/tmp"}

// sandboxRuntimeDir is mounted empty because connect() on a unix socket there
// ignores --unshare-net: /run/docker.sock reaches a daemon with its own
// network and root, and /run/user/<uid> holds the session and agent sockets.
const sandboxRuntimeDir = "/run"

const sandboxVarRunDir = "/var/run"

type sandboxInputs struct {
	checkout    *checkoutInputs
	accountHome string
	childEnv    []string
	hostEnv     []string
}

// checkoutInputs are what the sandbox lends from the checkout and what it hides
// there.
type checkoutInputs struct {
	shared  *[]sharedDir
	secrets *checkoutSecrets
}

func (in sandboxInputs) sharedDirs() []sharedDir {
	if in.checkout == nil || in.checkout.shared == nil {
		return nil
	}
	return *in.checkout.shared
}

func (in sandboxInputs) secrets() *checkoutSecrets {
	if in.checkout == nil {
		return nil
	}
	return in.checkout.secrets
}

func (in sandboxInputs) host() hostsandbox.Inputs {
	return hostsandbox.Inputs{AccountHome: in.accountHome, ChildEnv: in.childEnv, HostEnv: in.hostEnv}
}

func (in sandboxInputs) homes() ([]string, *core.RefusalError) {
	homes, err := in.host().Homes()
	return homes, unavailable(err)
}

func (in sandboxInputs) credentialLocations(root string, expandHomes bool) ([]string, *core.RefusalError) {
	locations, err := in.host().CredentialLocations(root, expandHomes)
	return locations, unavailable(err)
}

func unavailable(err error) *core.RefusalError {
	if err == nil {
		return nil
	}
	return sandboxUnavailable(err.Error())
}

func seatbeltLiteral(path string) (string, *core.RefusalError) {
	literal, err := hostsandbox.SeatbeltLiteral(path)
	return literal, unavailable(err)
}

type sandbox struct {
	cleanup     func() error
	unmoved     func() error
	again       func() (*sandbox, *core.RefusalError)
	hidden      *hostsandbox.Hidden
	files       []*os.File
	tool        string
	mechanism   string
	prefix      []string
	env         []string
	networkOnly bool
	rules       hostsandbox.Rules
}

func (sb *sandbox) argv(vcmd string) []string {
	argv := make([]string, 0, len(sb.prefix)+sandboxShellArgs)
	argv = append(argv, sb.prefix...)
	return append(argv, "bash", "-c", vcmd)
}

func (sb *sandbox) probeArgv() []string {
	if sb.tool == sandboxExecTool {
		return append(slices.Clone(sb.prefix), "bash", "-c", sandboxProbeScript)
	}
	return append(slices.Clone(sb.prefix), "true")
}

func (sb *sandbox) spawn(ctx context.Context, commander core.Commander, cmd *core.Command,
) (core.Result, *core.RefusalError, error) {
	if sb == nil || sb.tool != bwrapTool {
		res, err := commander.Run(ctx, cmd)
		return res, nil, err //nolint:wrapcheck // the caller words the failure
	}
	launch := sb.launch(cmd.Argv[len(sb.prefix):], cmd.ExtraFiles)
	res, refused, err := hostsandbox.Run(ctx, launch, func(argv []string, files []*os.File) (core.Result, error) {
		held := *cmd
		held.Argv, held.ExtraFiles = argv, files
		return commander.Run(ctx, &held)
	}, core.Result.OwnOutput)
	if refused != nil {
		return res, unavailable(refused), nil
	}
	return res, nil, err //nolint:wrapcheck // as above
}

func (sb *sandbox) launch(command []string, extra []*os.File) *hostsandbox.Launch {
	launch := &hostsandbox.Launch{
		Argv: slices.Concat(sb.prefix, command), Extra: extra, Hidden: sb.hidden, Unmoved: sb.unmoved, Rules: sb.rules,
		Remedy: "shrink the environment or verify.share, or move files out of the directories the sandbox rebuilds",
	}
	if sb.again != nil {
		launch.Again = func() (*hostsandbox.Launch, error) {
			planned, ref := sb.again()
			if ref != nil {
				return nil, jq.NewErr(ref.Message)
			}
			planned.rules = sb.rules
			return planned.launch(command, extra), nil
		}
	}
	return launch
}

func (sb *sandbox) childEnv(base []string) []string {
	if sb == nil || len(sb.env) == 0 {
		return base
	}
	return hostsandbox.OverrideEnv(base, sb.env)
}

func (sb *sandbox) close() error {
	if sb == nil || sb.cleanup == nil {
		return nil
	}
	cleanup := sb.cleanup
	sb.cleanup = nil
	return cleanup()
}

func (sb *sandbox) name() string {
	if sb == nil {
		return ""
	}
	return sb.mechanism
}

func (sb *sandbox) unixSockets() bool {
	return sb != nil && sb.rules.UnixSockets
}

func (sb *sandbox) full() bool {
	return sb != nil && !sb.networkOnly
}

func prepareSandbox(
	ctx context.Context, commander core.Commander, workDir, root string, in sandboxInputs, networkOnly bool,
) (*sandbox, *core.RefusalError) {
	sb, ref := sandboxMechanism(runtime.GOOS, root, in, networkOnly)
	if ref != nil {
		return nil, ref
	}
	if ref := sb.probe(ctx, commander, workDir, in.childEnv); ref != nil {
		return sb, ref
	}
	return sb, nil
}

func sandboxMechanism(goos, root string, in sandboxInputs, networkOnly bool) (*sandbox, *core.RefusalError) {
	switch goos {
	case goosLinux:
		return linuxSandboxMechanism(root, in, networkOnly)
	case "darwin":
		if networkOnly {
			return nil, networkOnlyRefusal(goos)
		}
		return sandboxExecMechanism(root, in, "")
	default:
		return unsupportedMechanism(goos, networkOnly)
	}
}

func linuxSandboxMechanism(root string, in sandboxInputs, networkOnly bool) (*sandbox, *core.RefusalError) {
	if networkOnly {
		return unshareNetMechanism(), nil
	}
	written, unresolved := in.credentialLocations(root, true)
	hidden, err := hostsandbox.NewHidden(written, nil)
	resolved, moved := hostsandbox.ResolvePaths(written, false)
	prefix, ref := bwrapArgv(root, in)
	rules, settings := filterRules(in)
	if ref = cmp.Or(ref, unresolved, unavailable(err), unavailable(moved), settings); ref != nil {
		return nil, ref
	}
	return &sandbox{
		tool: bwrapTool, mechanism: sandboxMechanismBwrap, prefix: prefix, files: shareFiles(in.sharedDirs()),
		hidden: hidden, rules: rules, unmoved: func() error { return hostsandbox.Unmoved(written, resolved) },
		again: func() (*sandbox, *core.RefusalError) { return linuxSandboxMechanism(root, in, networkOnly) },
	}, nil
}

func filterRules(in sandboxInputs) (hostsandbox.Rules, *core.RefusalError) {
	home, ok := hostsandbox.Home(in.hostEnv)
	if !ok || !filepath.IsAbs(home) {
		return hostsandbox.Rules{}, nil
	}
	settings, ref := config.LoadPersonal(config.SettingsPath(home, hostsandbox.EnvLookup(in.hostEnv, "XDG_CONFIG_HOME")))
	if ref != nil {
		return hostsandbox.Rules{}, sandboxUnavailable(ref.Message)
	}
	return hostsandbox.Rules{UnixSockets: settings.Sandbox.VerifyUnixSockets}, nil
}

func unsupportedMechanism(goos string, networkOnly bool) (*sandbox, *core.RefusalError) {
	if networkOnly {
		return nil, networkOnlyRefusal(goos)
	}
	return nil, sandboxUnavailable(goos +
		" has no enforced sandbox — --sandbox needs Linux with bubblewrap, or macOS with sandbox-exec")
}

func networkOnlyRefusal(goos string) *core.RefusalError {
	linuxOnly := " — --sandbox-network-only is a Linux unshare --net opt-in"
	if goos == "darwin" {
		return sandboxUnavailable(goos + " has no unshare network-only sandbox" + linuxOnly +
			"; use --sandbox here for sandbox-exec (no network, no Mach services, writes only to the reviewed root " +
			"and a private TMPDIR, credential paths and host /tmp denied)")
	}
	return sandboxUnavailable(goos + " has no unshare network-only sandbox" + linuxOnly)
}

func unshareNetMechanism() *sandbox {
	return &sandbox{
		tool:        unshareTool,
		mechanism:   sandboxMechanismUnshareNet,
		prefix:      []string{unshareTool, "--user", "--map-root-user", "--net", "--"},
		networkOnly: true,
	}
}

func bwrapArgv(root string, in sandboxInputs) ([]string, *core.RefusalError) {
	repo, err := filepath.Abs(root)
	if err != nil {
		return nil, sandboxUnavailable(fmt.Sprintf("could not resolve the reviewed root %s: %v", root, err))
	}
	if ref := sandboxFilesystemRootRefusal(repo, "bind"); ref != nil {
		return nil, ref
	}
	locations, ref := in.credentialLocations(repo, true)
	if ref != nil {
		return nil, ref
	}
	gitBinds, ref := sandboxGitBindTargets(repo)
	if ref != nil {
		return nil, ref
	}
	varRun := sandboxVarRunMount(lstatMode)
	view, mounts, rebuilt, ref := bwrapHostMounts(in, repo, locations, varRun)
	if ref != nil {
		return nil, ref
	}
	argv := slices.Concat([]string{bwrapTool, bwrapROBind, "/", "/"}, mounts, []string{
		"--dev", "/dev",
		"--proc", "/proc",
		"--unshare-pid",
		hostsandbox.CapDrop, "ALL",
		sandboxTmpfs, sandboxHostTmpDir,
		sandboxTmpfs, sandboxRuntimeDir,
	}, varRun)
	argv = append(argv, bwrapBind, repo, repo)
	argv = append(argv, gitBinds.argv()...)
	gitReads, ref := bwrapGitReads(view, repo)
	if ref != nil {
		return nil, ref
	}
	argv = append(argv, gitReads...)
	argv = append(argv, bwrapShareBinds(repo, in.sharedDirs())...)
	covers, sealed := bwrapCredentialMounts(locations)
	sealed = append(sealed, rebuilt...)
	argv = slices.Concat(argv, covers, view.Remounts([]string{repo}), sealed)
	return append(argv, "--unshare-net", "--new-session", "--die-with-parent", "--"), nil
}

// bwrapHostMounts are the mounts over the host's root: the view of the
// credential stores, and then what hides the checkout's secrets, with what
// turns the rebuilt folders read-only once every other mount is made.
func bwrapHostMounts(in sandboxInputs, repo string, locations, varRun []string,
) (view *hostsandbox.View, mounts, sealed []string, ref *core.RefusalError) {
	view, mounts, ref = bwrapView(in, repo, locations, varRun)
	if ref != nil {
		return nil, nil, nil, ref
	}
	hidden := slices.Concat(locations, replacedRoots(varRun))
	secrets, ref := in.secrets().withhold(view, in.readable(repo), hidden)
	if ref != nil {
		return nil, nil, nil, ref
	}
	for _, dir := range secrets.Rebuilt {
		sealed = append(sealed, "--remount-ro", dir)
	}
	return view, append(mounts, secrets.Argv...), sealed, nil
}

func bwrapCredentialMounts(locations []string) (covers, sealed []string) {
	for _, mount := range hostsandbox.CredentialMounts(locations) {
		covers = append(covers, mount.Argv()...)
		if mount.Dir {
			sealed = append(sealed, "--remount-ro", mount.Dest)
		}
	}
	return covers, sealed
}

func replacedRoots(varRun []string) []string {
	replaced := []string{sandboxHostTmpDir, sandboxRuntimeDir, "/dev", "/proc"}
	if len(varRun) > 0 {
		replaced = append(replaced, varRun[len(varRun)-1])
	}
	return replaced
}

func bwrapView(in sandboxInputs, repo string, locations, varRun []string,
) (*hostsandbox.View, []string, *core.RefusalError) {
	homes, ref := in.homes()
	if ref != nil {
		return nil, nil, ref
	}
	view, err := hostsandbox.NewView(locations, homes, replacedRoots(varRun), nil)
	if err != nil {
		return nil, nil, unavailable(err)
	}
	if ref := bwrapExposure(view, repo, in.sharedDirs()); ref != nil {
		return nil, nil, ref
	}
	mounts, err := view.Mounts()
	return view, mounts, unavailable(err)
}

func bwrapExposure(view *hostsandbox.View, repo string, shared []sharedDir) *core.RefusalError {
	physical, err := hostsandbox.ResolvePath(repo)
	if err != nil {
		return unavailable(err)
	}
	if location, ok := view.Holds(physical); ok {
		return sandboxUnavailable(fmt.Sprintf("the reviewed root %s holds the credential path %s, which its "+
			"writable bind would show, even one created during the command; verify from a checkout that holds no "+
			"credential store", repo, location))
	}
	return bwrapShareExposure(view, shared)
}

func bwrapShareExposure(view *hostsandbox.View, shared []sharedDir) *core.RefusalError {
	for _, s := range shared {
		location, ok := view.Holds(s.real)
		if !ok {
			location, ok = view.Covering(s.real)
		}
		if ok {
			return sandboxUnavailable(fmt.Sprintf("verify.share entry %q is, holds, or sits in the credential "+
				"path %s, which sharing it would show; share only dependency directories", s.rel, location))
		}
	}
	return nil
}

func bwrapGitReads(view *hostsandbox.View, repo string) ([]string, *core.RefusalError) {
	var argv []string
	for _, dir := range sandboxGitOutsideDirs(repo) {
		shown, err := view.ReadOnly(dir)
		if err != nil {
			return nil, unavailable(err)
		}
		argv = append(argv, shown...)
	}
	return argv, nil
}

func sandboxGitBindTargets(repo string) (sandboxGitBinds, *core.RefusalError) {
	if ref := sandboxGitRootRefusal(repo); ref != nil {
		return sandboxGitBinds{}, ref
	}
	root, ref := newSandboxGitRoot(repo)
	if ref != nil {
		return sandboxGitBinds{}, ref
	}
	walked, gitdir, ref := sandboxGitChainStrict(filepath.Join(repo, sandboxGitName), repo, root)
	if ref != nil {
		return sandboxGitBinds{}, ref
	}
	nested, ref := sandboxFindNested(root, filepath.Join(gitdir, "index"), sandboxNestedMaxDirs)
	if ref != nil {
		return sandboxGitBinds{}, ref
	}
	held := nested.gitlinks
	for _, dotgit := range nested.dotgits {
		paths, _, ref := sandboxGitChainStrict(dotgit, filepath.Dir(dotgit), root)
		if ref != nil {
			return sandboxGitBinds{}, ref
		}
		held, walked = append(held, paths[0]), append(walked, paths[1:]...)
	}
	return sandboxGitBindPlan(root, walked, held), nil
}

const (
	bwrapBind   = "--bind"
	bwrapROBind = "--ro-bind"
)

func (b sandboxGitBinds) argv() []string {
	var argv []string
	for _, dir := range b.pins {
		argv = append(argv, bwrapROBind, dir, dir)
	}
	for _, dir := range b.anchors {
		argv = append(argv, bwrapBind, dir, dir)
	}
	for _, path := range b.held {
		argv = append(argv, bwrapROBind, path, path)
	}
	return argv
}

type sandboxGitBinds struct {
	pins    []string
	anchors []string
	held    []string
}

func sandboxGitBindPlan(root sandboxGitRoot, walked, held []string) sandboxGitBinds {
	var plan sandboxGitBinds
	pinned := map[string]bool{}
	for _, path := range walked {
		if pin, ok := sandboxTopLevel(path, root.repo, root.real); ok {
			plan.pins = append(plan.pins, pin)
			pinned[pin] = true
		}
	}
	for _, path := range held {
		if anchors, ok := sandboxNestedPins(path, root, pinned); ok {
			plan.anchors = append(plan.anchors, anchors...)
			plan.held = append(plan.held, path)
		}
	}
	plan.pins, plan.anchors, plan.held = hostsandbox.CleanUnique(plan.pins), hostsandbox.CleanUnique(plan.anchors),
		hostsandbox.CleanUnique(plan.held)
	return plan
}

type sandboxGitRoot struct {
	id   os.FileInfo
	repo string
	real string
}

func newSandboxGitRoot(repo string) (sandboxGitRoot, *core.RefusalError) {
	realRepo, err := filepath.EvalSymlinks(repo)
	if err != nil {
		return sandboxGitRoot{}, sandboxUnavailable(fmt.Sprintf("could not resolve the reviewed root %s: %v", repo, err))
	}
	id, err := os.Stat(realRepo)
	if err != nil {
		return sandboxGitRoot{}, sandboxGitInspectRefusal(realRepo, err)
	}
	return sandboxGitRoot{id: id, repo: repo, real: realRepo}, nil
}

func (r sandboxGitRoot) inside(pointer, path string) (bool, *core.RefusalError) {
	if _, ok := sandboxTopLevel(path, r.repo, r.real); ok {
		return true, nil
	}
	if r.below(path) {
		return false, sandboxUnavailable(fmt.Sprintf("the git pointer %s reaches %s, which is inside the reviewed "+
			"root %s under another spelling (letter case or a firmlink), so no rule or bind in that spelling would "+
			"protect it — point it at the path as the root is spelled, or verify a fresh clone", pointer, path, r.repo))
	}
	return false, nil
}

func (r sandboxGitRoot) below(path string) bool {
	return sandboxAncestorIs(filepath.Dir(path), r.id)
}

func (r sandboxGitRoot) heldRefusal(final string) *core.RefusalError {
	if target, err := os.Stat(final); err == nil && sandboxAncestorIs(r.real, target) {
		return sandboxUnavailable(fmt.Sprintf("the git location %s is the reviewed root or holds it, so the "+
			"writable root would make the git directory writable — verify from a checkout outside its git "+
			"directory", final))
	}
	return nil
}

func sandboxAncestorIs(path string, want os.FileInfo) bool {
	for dir := path; ; dir = filepath.Dir(dir) {
		if sandboxSameFile(dir, want) {
			return true
		}
		if filepath.Dir(dir) == dir {
			return false
		}
	}
}

func sandboxSameFile(path string, want os.FileInfo) bool {
	info, err := os.Stat(path)
	return err == nil && os.SameFile(info, want)
}

func sandboxTopLevel(path, repo, realRepo string) (string, bool) {
	for _, base := range []string{repo, realRepo} {
		if rel, ok := sandboxRelInside(base, path); ok {
			first, _, _ := strings.Cut(rel, string(filepath.Separator))
			return filepath.Join(repo, first), true
		}
	}
	return "", false
}

func sandboxGitChainStrict(dotgit, base string, root sandboxGitRoot) ([]string, string, *core.RefusalError) {
	info, err := os.Lstat(dotgit)
	if err != nil {
		return nil, "", sandboxGitInspectRefusal(dotgit, err)
	}
	paths := []string{dotgit}
	gitdir := dotgit
	switch {
	case info.Mode().IsRegular():
		walked, final, ref := sandboxGitFollowStrict(dotgit, sandboxGitdirPrefix, base, root)
		if ref != nil {
			return nil, "", ref
		}
		paths = append(paths, walked...)
		gitdir = final
	case !info.IsDir():
		return nil, "", sandboxUnavailable(dotgit + " is neither a directory nor a `gitdir:` file")
	}
	walked, common, ref := sandboxGitCommondirStrict(gitdir, root)
	if ref != nil {
		return nil, "", ref
	}
	if ref := sandboxGitLocationsRefusal(root, dotgit, gitdir, common); ref != nil {
		return nil, "", ref
	}
	return append(paths, walked...), gitdir, nil
}

func sandboxGitCommondirStrict(gitdir string, root sandboxGitRoot) ([]string, string, *core.RefusalError) {
	commondir := filepath.Join(gitdir, "commondir")
	if _, err := os.Lstat(commondir); err != nil {
		if os.IsNotExist(err) {
			return nil, "", nil
		}
		return nil, "", sandboxGitInspectRefusal(commondir, err)
	}
	return sandboxGitFollowStrict(commondir, "", gitdir, root)
}

func sandboxGitFollowStrict(pointer, prefix, base string, root sandboxGitRoot) ([]string, string, *core.RefusalError) {
	raw, _, ref := sandboxGitPointerRaw(pointer, prefix)
	if ref != nil {
		return nil, "", ref
	}
	steps, final := sandboxGitWalk(base, raw)
	if ref := sandboxGitTargetRefusal(pointer, final, root); ref != nil {
		return nil, "", ref
	}
	walked := make([]string, 0, len(steps)+1)
	for _, step := range steps {
		inside, ref := sandboxGitStrictStep(pointer, step, root)
		if ref != nil {
			return nil, "", ref
		}
		if inside {
			walked = append(walked, step.path)
		}
	}
	return append(walked, final), final, nil
}

func sandboxGitStrictStep(pointer string, step sandboxGitStep, root sandboxGitRoot) (bool, *core.RefusalError) {
	inside, ref := root.inside(pointer, step.path)
	if ref != nil || !inside {
		return false, ref
	}
	return true, sandboxGitStepRefusal(pointer, step)
}

func sandboxGitTargetRefusal(pointer, final string, root sandboxGitRoot) *core.RefusalError {
	if info, err := os.Stat(final); err != nil || !info.IsDir() {
		return sandboxUnavailable(fmt.Sprintf("%s names the git directory %s, which does not exist as a "+
			"directory, so the command could create it and git would run its hooks later — fix or remove the "+
			"pointer, or verify a fresh clone", pointer, final))
	}
	return root.heldRefusal(final)
}

func sandboxGitStepRefusal(pointer string, step sandboxGitStep) *core.RefusalError {
	switch {
	case step.symlink:
		return sandboxUnavailable(fmt.Sprintf("the git pointer %s passes through the symlink %s inside the reviewed "+
			"root, and the link could be replaced — point the pointer at the directory itself", pointer, step.path))
	case step.missing:
		return sandboxUnavailable(fmt.Sprintf("the git pointer %s walks through %s, which does not exist inside the "+
			"reviewed root, so the command could create it as a link that git follows — point the pointer at the "+
			"directory itself", pointer, step.path))
	}
	return nil
}

type sandboxGitStep struct {
	path    string
	missing bool
	symlink bool
}

func sandboxGitWalk(base, raw string) ([]sandboxGitStep, string) {
	var w sandboxGitWalker
	final := w.walk(base, raw)
	return w.steps, final
}

const sandboxGitMaxHops = 40

type sandboxGitWalker struct {
	steps []sandboxGitStep
	hops  int
}

func (w *sandboxGitWalker) walk(base, raw string) string {
	current, rest := base, raw
	if filepath.IsAbs(raw) {
		volume := filepath.VolumeName(raw)
		current, rest = volume+string(filepath.Separator), raw[len(volume):]
	}
	for _, part := range strings.FieldsFunc(rest, sandboxIsSeparator) {
		switch part {
		case ".":
		case "..":
			current = filepath.Dir(current)
		default:
			current = w.visit(filepath.Join(current, part))
		}
	}
	return current
}

func (w *sandboxGitWalker) visit(path string) string {
	info, err := os.Lstat(path)
	if err != nil {
		w.steps = append(w.steps, sandboxGitStep{path: path, missing: true})
		return path
	}
	if info.Mode()&os.ModeSymlink == 0 {
		w.steps = append(w.steps, sandboxGitStep{path: path})
		return path
	}
	target, err := os.Readlink(path)
	if err != nil || target == "" || w.hops >= sandboxGitMaxHops {
		w.steps = append(w.steps, sandboxGitStep{path: path, symlink: true, missing: true})
		return path
	}
	w.hops++
	w.steps = append(w.steps, sandboxGitStep{path: path, symlink: true})
	return w.walk(filepath.Dir(path), target)
}

func sandboxIsSeparator(r rune) bool {
	return r == '/' || r == filepath.Separator
}

func sandboxGitInspectRefusal(path string, err error) *core.RefusalError {
	return sandboxUnavailable(fmt.Sprintf("could not inspect %s (%v), so it cannot be protected", path, err))
}

func sandboxGitRootRefusal(repo string) *core.RefusalError {
	dotgit := filepath.Join(repo, sandboxGitName)
	info, err := os.Lstat(dotgit)
	switch {
	case err != nil && !os.IsNotExist(err):
		return sandboxGitInspectRefusal(dotgit, err)
	case err != nil:
		return sandboxUnavailable(fmt.Sprintf("the reviewed root %s has no %s, and bwrap can make only an "+
			"existing path read-only, so the command could create git hooks or config there that run later "+
			"outside the sandbox — verify from the top of a git checkout, or run the whole review in a "+
			"throwaway VM or container", repo, sandboxGitName))
	case info.Mode()&os.ModeSymlink != 0:
		return sandboxGitSymlinkedDotRefusal(dotgit)
	}
	return nil
}

func sandboxGitSymlinkedDotRefusal(dotgit string) *core.RefusalError {
	return sandboxUnavailable(fmt.Sprintf("the reviewed root's %s is a symlink, and only its target can be "+
		"protected, so the link or the pointer it reaches could send git to a git directory that runs later — "+
		"replace the link with the directory or a `gitdir:` file, or verify a fresh clone", dotgit))
}

func sandboxRelInside(base, path string) (string, bool) {
	rel, err := filepath.Rel(base, path)
	if err != nil || rel == "." || rel == ".." || filepath.IsAbs(rel) ||
		strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return rel, true
}

func sandboxGitOutsideDirs(repo string) []string {
	root, ref := newSandboxGitRoot(repo)
	if ref != nil {
		return nil
	}
	dotgit := filepath.Join(repo, sandboxGitName)
	var outside []string
	for _, dir := range sandboxPointedGitDirs(dotgit, repo) {
		if inside, ref := root.inside(dotgit, dir); ref == nil && !inside {
			outside = append(outside, filepath.Clean(dir))
		}
	}
	slices.Sort(outside)
	return slices.Compact(outside)
}

func sandboxPointedGitDirs(dotgit, base string) []string {
	if info, err := os.Lstat(dotgit); err != nil || !info.Mode().IsRegular() {
		return nil
	}
	raw, _, ref := sandboxGitPointerRaw(dotgit, sandboxGitdirPrefix)
	if ref != nil {
		return nil
	}
	_, gitdir := sandboxGitWalk(base, raw)
	raw, present, ref := sandboxGitPointerRaw(filepath.Join(gitdir, "commondir"), "")
	if ref != nil || !present {
		return []string{gitdir}
	}
	_, common := sandboxGitWalk(gitdir, raw)
	return []string{gitdir, common}
}

func sandboxGitDirs(repo string) ([]string, *core.RefusalError) {
	root, ref := newSandboxGitRoot(repo)
	if ref != nil {
		return nil, ref
	}
	dirs, ref := sandboxRootGitDirs(root)
	if ref != nil {
		return nil, ref
	}
	nested, ref := sandboxFindNested(root, "", sandboxNestedMaxDirs)
	if ref != nil {
		return nil, ref
	}
	for _, path := range nested.dotgits {
		more, ref := sandboxNestedGitDirs(path, root)
		if ref != nil {
			return nil, ref
		}
		dirs = append(dirs, more...)
	}
	if len(dirs) == 0 {
		return nil, nil
	}
	return hostsandbox.CleanUnique(dirs), nil
}

func sandboxRootGitDirs(root sandboxGitRoot) ([]string, *core.RefusalError) {
	dotgit := filepath.Join(root.repo, sandboxGitName)
	info, err := os.Lstat(dotgit)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil
	case err != nil:
		return nil, sandboxGitInspectRefusal(dotgit, err)
	case info.Mode()&os.ModeSymlink != 0:
		return nil, sandboxGitSymlinkedDotRefusal(dotgit)
	}
	return sandboxGitDirsAt(dotgit, root.repo, info, root)
}

func sandboxNestedGitDirs(dotgit string, root sandboxGitRoot) ([]string, *core.RefusalError) {
	info, err := os.Lstat(dotgit)
	if err != nil {
		return nil, sandboxGitInspectRefusal(dotgit, err)
	}
	return sandboxGitDirsAt(dotgit, filepath.Dir(dotgit), info, root)
}

func sandboxGitDirsAt(dotgit, base string, info os.FileInfo, root sandboxGitRoot) ([]string, *core.RefusalError) {
	dirs, gitdir := []string{dotgit}, dotgit
	if info.Mode().IsRegular() {
		walked, final, ref := sandboxGitdirDirs(dotgit, base, root)
		if ref != nil {
			return nil, ref
		}
		dirs, gitdir = append(dirs, walked...), final
	}
	common, commonDir, ref := sandboxGitCommondirDirs(gitdir, root)
	if ref == nil {
		ref = sandboxGitLocationsRefusal(root, dotgit, gitdir, commonDir)
	}
	return append(dirs, common...), ref
}

func sandboxGitdirDirs(dotgit, base string, root sandboxGitRoot) ([]string, string, *core.RefusalError) {
	raw, _, ref := sandboxGitPointerRaw(dotgit, sandboxGitdirPrefix)
	if ref != nil {
		return nil, "", ref
	}
	steps, gitdir := sandboxGitWalk(base, raw)
	if ref := root.heldRefusal(gitdir); ref != nil {
		return nil, "", ref
	}
	walked, ref := sandboxGitInRoot(dotgit, steps, gitdir, root)
	return walked, gitdir, ref
}

func sandboxGitCommondirDirs(gitdir string, root sandboxGitRoot) ([]string, string, *core.RefusalError) {
	pointer := filepath.Join(gitdir, "commondir")
	raw, present, ref := sandboxGitPointerRaw(pointer, "")
	if ref != nil || !present {
		return nil, "", ref
	}
	steps, common := sandboxGitWalk(gitdir, raw)
	if ref := root.heldRefusal(common); ref != nil {
		return nil, "", ref
	}
	walked, ref := sandboxGitInRoot(pointer, steps, common, root)
	return walked, common, ref
}

func sandboxGitInRoot(pointer string, steps []sandboxGitStep, final string, root sandboxGitRoot) ([]string, *core.RefusalError) {
	var paths []string
	for _, path := range append(sandboxGitStepPaths(steps), final) {
		inside, ref := root.inside(pointer, path)
		if ref != nil {
			return nil, ref
		}
		if inside {
			paths = append(paths, path)
		}
	}
	return paths, nil
}

func sandboxGitLocationsRefusal(root sandboxGitRoot, locations ...string) *core.RefusalError {
	locations = hostsandbox.CleanUnique(locations)
	protected, release := sandboxHoldProtected(locations)
	defer release()
	for _, location := range locations {
		if ref := newSandboxGitScanner(root, location, protected).run(); ref != nil {
			return ref
		}
	}
	return nil
}

func sandboxHoldProtected(locations []string) (protected []os.FileInfo, release func()) {
	var all []*hostsandbox.Held
	for _, location := range locations {
		if held, err := hostsandbox.Hold(location); err == nil {
			all, protected = append(all, held), append(protected, held.Info)
		}
	}
	return protected, func() {
		for _, held := range all {
			held.Close()
		}
	}
}

type sandboxGitScanner struct {
	info      func(fs.DirEntry) (fs.FileInfo, error)
	root      sandboxGitRoot
	location  string
	protected []os.FileInfo
	gitdirs   []string
	checks    int
	pushes    int
	depth     int
}

func newSandboxGitScanner(root sandboxGitRoot, location string, protected []os.FileInfo) *sandboxGitScanner {
	return &sandboxGitScanner{
		root: root, location: location, protected: protected, info: fs.DirEntry.Info, gitdirs: []string{location},
	}
}

func (s *sandboxGitScanner) run() *core.RefusalError {
	err := filepath.WalkDir(s.location, func(path string, d fs.DirEntry, err error) error {
		if ref := s.visit(path, d, err); ref != nil {
			return ref
		}
		return nil
	})
	var ref *core.RefusalError
	if err != nil && !errors.As(err, &ref) {
		ref = sandboxGitInspectRefusal(s.location, err)
	}
	return ref
}

func (s *sandboxGitScanner) visit(path string, d fs.DirEntry, err error) *core.RefusalError {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return sandboxGitInspectRefusal(path, err)
	case d.Type()&fs.ModeSymlink != 0:
		return s.symlinkRefusal(path)
	case d.IsDir():
		s.noteSubmoduleGitdir(path)
		return nil
	case !d.Type().IsRegular() || s.objectPayload(path):
		return nil
	}
	return s.hardlinkRefusal(path, d)
}

func (s *sandboxGitScanner) noteSubmoduleGitdir(path string) {
	first, rest, _ := strings.Cut(s.relToGitdir(path), string(filepath.Separator))
	if first != sandboxGitModulesDir || rest == "" {
		return
	}
	if _, err := os.Lstat(filepath.Join(path, "HEAD")); err == nil {
		s.gitdirs = append(s.gitdirs, path)
		s.pushes++
		s.depth = max(s.depth, len(s.gitdirs))
	}
}

func (s *sandboxGitScanner) relToGitdir(path string) string {
	for len(s.gitdirs) > 1 {
		s.checks++
		if strings.HasPrefix(path, s.gitdirs[len(s.gitdirs)-1]+string(filepath.Separator)) {
			break
		}
		s.gitdirs = s.gitdirs[:len(s.gitdirs)-1]
	}
	rel, err := filepath.Rel(s.gitdirs[len(s.gitdirs)-1], path)
	if err != nil {
		return ""
	}
	return rel
}

func (s *sandboxGitScanner) objectPayload(path string) bool {
	parts := strings.Split(s.relToGitdir(path), string(filepath.Separator))
	if len(parts) < sandboxGitPayloadDepth || parts[0] != sandboxGitObjectsDir {
		return false
	}
	switch {
	case parts[1] == "pack" || sandboxIsHexByte(parts[1]):
		return true
	case parts[1] == "info":
		return parts[2] == "commit-graph" || parts[2] == "commit-graphs" || parts[2] == "packs"
	}
	return false
}

func sandboxIsHexByte(name string) bool {
	return len(name) == 2 && strings.Trim(name, "0123456789abcdef") == ""
}

func (s *sandboxGitScanner) hardlinkRefusal(path string, d fs.DirEntry) *core.RefusalError {
	info, err := s.info(d)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return sandboxGitInspectRefusal(path, err)
	case sandboxHasLinks(path, info):
		return sandboxUnavailable(fmt.Sprintf("the git control file %s has another hard link, so a name for it "+
			"in the writable root would write it past every path rule — remove the extra name, or verify a "+
			"clone made with --no-hardlinks", path))
	}
	return nil
}

func (s *sandboxGitScanner) symlinkRefusal(path string) *core.RefusalError {
	if first, _, _ := strings.Cut(s.relToGitdir(path), string(filepath.Separator)); first == sandboxGitHooksDir {
		return nil
	}
	target, err := os.Readlink(path)
	if err != nil {
		return sandboxGitInspectRefusal(path, err)
	}
	steps, final := sandboxGitWalk(filepath.Dir(path), target)
	if !sandboxSameFile(final, s.root.id) && !slices.ContainsFunc(append(sandboxGitStepPaths(steps), final), s.writable) {
		return nil
	}
	return sandboxUnavailable(fmt.Sprintf("the git control file %s is a symlink to %s, which the command could "+
		"rewrite inside the reviewed root — replace the link with the file itself (only hooks may link into the "+
		"tree), or verify a fresh clone", path, target))
}

func (s *sandboxGitScanner) writable(path string) bool {
	if _, inside := sandboxTopLevel(path, s.root.repo, s.root.real); !inside && !s.root.below(path) {
		return false
	}
	for _, location := range s.protected {
		if sandboxAncestorIsNode(path, location) {
			return false
		}
	}
	return true
}

func sandboxAncestorIsNode(path string, want os.FileInfo) bool {
	for dir := path; ; dir = filepath.Dir(dir) {
		if info, err := os.Lstat(dir); err == nil && os.SameFile(info, want) {
			return true
		}
		if filepath.Dir(dir) == dir {
			return false
		}
	}
}

func sandboxGitStepPaths(steps []sandboxGitStep) []string {
	paths := make([]string, 0, len(steps))
	for _, step := range steps {
		paths = append(paths, step.path)
	}
	return paths
}

func sandboxGitPointerRaw(path, prefix string) (target string, present bool, ref *core.RefusalError) {
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return "", true, sandboxUnavailable(fmt.Sprintf("the git pointer %s is a symlink, and the file it names "+
			"could be rewritten inside the reviewed root to send git elsewhere — replace the link with the file "+
			"itself, or verify a fresh clone", path))
	}
	raw, err := readcommon.ReadRegularCapped(path, sandboxGitPointerCap)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", false, nil
		}
		return "", true, sandboxUnavailable(fmt.Sprintf("could not read the git pointer %s (%v), so the git "+
			"directory it names cannot be protected", path, err))
	}
	content := strings.TrimRight(string(raw), "\r\n")
	target, ok := strings.CutPrefix(content, prefix)
	if !ok || target == "" {
		return "", true, sandboxUnavailable(fmt.Sprintf("%s has no readable git pointer line, so the git "+
			"directory it should name cannot be protected", path))
	}
	return target, true, nil
}

func sandboxVarRunMount(stat func(string) (os.FileMode, bool)) []string {
	if mode, ok := stat(sandboxVarRunDir); ok && mode.IsDir() {
		return []string{sandboxTmpfs, sandboxVarRunDir}
	}
	return nil
}

func lstatMode(path string) (os.FileMode, bool) {
	info, err := os.Lstat(path)
	if err != nil {
		return 0, false
	}
	return info.Mode(), true
}

func sandboxFilesystemRootRefusal(repo, verb string) *core.RefusalError {
	path, ok := hostsandbox.FilesystemRoot(repo)
	if !ok {
		return nil
	}
	return sandboxUnavailable(fmt.Sprintf(
		"the reviewed root %s is the filesystem root %s; refusing to %s the whole host writable", repo, path, verb))
}

func sandboxExecMechanism(root string, in sandboxInputs, tmpBase string) (*sandbox, *core.RefusalError) {
	if _, ref := in.homes(); ref != nil {
		return nil, ref
	}
	repo, err := filepath.Abs(root)
	if err != nil {
		return nil, sandboxUnavailable(fmt.Sprintf("could not resolve the reviewed root %s: %v", root, err))
	}
	if ref := sandboxFilesystemRootRefusal(repo, "allow"); ref != nil {
		return nil, ref
	}
	private, profile, ref := sandboxExecPrivate(in, repo, tmpBase)
	if ref != nil {
		return nil, ref
	}
	return &sandbox{
		tool:      sandboxExecTool,
		mechanism: sandboxMechanismSandboxExec,
		prefix:    []string{sandboxExecPath, "-p", profile},
		env:       hostsandbox.PrivateEnv(private),
		cleanup:   func() error { return hostsandbox.RemovePrivateDir(private) },
	}, nil
}

func sandboxExecPrivate(in sandboxInputs, repo, tmpBase string) (private, profile string, ref *core.RefusalError) {
	private, err := storepath.MkdirTemp(tmpBase, hostsandbox.PrivateDirPrefix)
	if err != nil {
		return "", "", sandboxUnavailable(fmt.Sprintf("could not create the private temporary directory: %v", err))
	}
	defer func(acquired string) {
		if ref == nil {
			return
		}
		if err := hostsandbox.RemovePrivateDir(acquired); err != nil {
			ref.Message += core.Msgf(" (the private directory %s could not be removed: %v)", acquired, err)
		}
	}(private)
	profile, ref = sandboxExecPrivateProfile(in, repo, private, tmpBase)
	if ref != nil {
		return "", "", ref
	}
	return private, profile, nil
}

func sandboxExecPrivateProfile(in sandboxInputs, repo, private, tmpBase string) (string, *core.RefusalError) {
	if err := storepath.Mkdir(filepath.Join(private, hostsandbox.CacheDir), hostsandbox.PrivateDirMode); err != nil {
		return "", sandboxUnavailable(fmt.Sprintf("could not create the private cache directory: %v", err))
	}
	locations, ref := in.credentialLocations(repo, true)
	if ref != nil {
		return "", ref
	}
	gitDirs, ref := sandboxGitDirs(repo)
	if ref != nil {
		return "", ref
	}
	return sandboxExecProfile(&sandboxProfileInputs{
		credentials: locations, gitDirs: gitDirs, gitReads: sandboxGitOutsideDirs(repo),
		shared: sharedReals(in.sharedDirs()), root: repo, private: private, tmpBase: tmpBase,
		secrets: in.secrets(), readable: in.readable(repo),
	})
}

func sandboxExecProfile(in *sandboxProfileInputs) (string, *core.RefusalError) {
	hostTemp := in.tmpBase
	if hostTemp == "" {
		hostTemp = os.TempDir()
	}
	denyTemp := hostsandbox.ExpandRealpaths(append(slices.Clone(sandboxHostTempDirs), hostTemp))
	roots := hostsandbox.ExpandRealpaths([]string{in.root})
	allow := hostsandbox.ExpandRealpaths([]string{in.private, in.root})
	var b strings.Builder
	b.WriteString(hostsandbox.SeatbeltOfflineHeader)
	if ref := unavailable(hostsandbox.WriteRules(&b, "deny", denyTemp)); ref != nil {
		return "", ref
	}
	if ref := unavailable(hostsandbox.WriteRules(&b, "allow", allow)); ref != nil {
		return "", ref
	}
	reads := hostsandbox.ExpandRealpaths(append(slices.Clone(in.gitReads), in.shared...))
	if ref := unavailable(hostsandbox.ReadRules(&b, reads)); ref != nil {
		return "", ref
	}
	if ref := unavailable(hostsandbox.AncestorMetadata(&b, append(allow, reads...))); ref != nil {
		return "", ref
	}
	b.WriteString(hostsandbox.SeatbeltDeviceWrites)
	if ref := sandboxProfileDenials(&b, roots, in); ref != nil {
		return "", ref
	}
	return b.String(), nil
}

func sandboxProfileDenials(b *strings.Builder, roots []string, in *sandboxProfileInputs) *core.RefusalError {
	if ref := sandboxGitWriteDenials(b, roots, sandboxNodePaths(in.gitDirs)); ref != nil {
		return ref
	}
	if ref := unavailable(hostsandbox.WriteDenials(b, hostsandbox.ExpandRealpaths(in.shared))); ref != nil {
		return ref
	}
	if ref := unavailable(hostsandbox.PrefixDenials(b, in.credentials)); ref != nil {
		return ref
	}
	return unavailable(in.secrets.seatbelt(b, in.readable))
}

type sandboxProfileInputs struct {
	secrets     *checkoutSecrets
	readable    []string
	root        string
	private     string
	tmpBase     string
	credentials []string
	gitDirs     []string
	gitReads    []string
	shared      []string
}

func sandboxGitWriteDenials(b *strings.Builder, roots, gitDirs []string) *core.RefusalError {
	for _, root := range roots {
		literal, ref := seatbeltLiteral("^" + hostsandbox.SeatbeltRegexQuote(root) + seatbeltGitComponent)
		if ref != nil {
			return ref
		}
		fmt.Fprintf(b, "(deny file-write* (regex %s))", literal)
	}
	for _, dir := range gitDirs {
		literal, ref := seatbeltLiteral(dir)
		if ref != nil {
			return ref
		}
		fmt.Fprintf(b, "(deny file-write* (subpath %s))", literal)
	}
	return nil
}

func sandboxNodePaths(paths []string) []string {
	nodes := make([]string, 0, 2*len(paths))
	for _, path := range paths {
		if path == "" {
			continue
		}
		nodes = append(nodes, path)
		if parent, ok := hostsandbox.Realpath(filepath.Dir(path)); ok {
			nodes = append(nodes, filepath.Join(parent, filepath.Base(path)))
		}
	}
	return hostsandbox.CleanUnique(nodes)
}

func (sb *sandbox) probe(ctx context.Context, commander core.Commander, workDir string, env []string) *core.RefusalError {
	argv := sb.probeArgv()
	limit := hostsandbox.ProbeTimeOf(argv)
	pctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	res, ref, err := sb.spawn(pctx, commander, &core.Command{
		Argv: argv, Env: sb.childEnv(env), Dir: workDir, ExtraFiles: sb.files, OutputCap: sandboxProbeCap,
	})
	if ctx.Err() != nil {
		return canceledRefusal()
	}
	if ref != nil {
		return ref
	}
	if err != nil {
		return sandboxUnavailable(fmt.Sprintf("%s could not start (%v) — %s", sb.tool, err, sb.startRemedy()))
	}
	if res.TimedOut {
		return sandboxUnavailable(fmt.Sprintf("%s did not finish its sandbox probe within %s", sb.tool, limit))
	}
	if res.ExitCode != 0 {
		return sandboxUnavailable(fmt.Sprintf(
			"%s could not create the sandbox (exit %d: %s)%s",
			sb.tool, res.ExitCode, sandboxDetail(res), sb.probeRemedy(sandboxDetail(res))))
	}
	return nil
}

func (sb *sandbox) startRemedy() string {
	switch sb.tool {
	case bwrapTool:
		return "--sandbox on Linux needs bubblewrap (bwrap) on PATH; install it, " +
			"or pass --sandbox-network-only to accept network isolation alone"
	case unshareTool:
		return "--sandbox-network-only needs util-linux unshare on PATH; install it, " +
			"or use --sandbox with bubblewrap for the full shape"
	case sandboxExecTool:
		return "--sandbox on macOS needs the built-in " + sandboxExecPath +
			"; restore it, or run the bwrap recipe in a Linux VM or container"
	}
	return "install the sandbox runner, or use the manual recipe on another OS"
}

func (sb *sandbox) probeRemedy(detail string) string {
	switch sb.tool {
	case bwrapTool:
		if strings.Contains(detail, "SECCOMP") {
			return " — the kernel cannot load the sandbox's system call filter, and nothing runs without it; " +
				"run a kernel with seccomp filtering"
		}
		return " — unprivileged user namespaces may be restricted"
	case unshareTool:
		return " — unprivileged user namespaces may be restricted; use --sandbox with bubblewrap for mount isolation"
	}
	return ""
}

func sandboxDetail(res core.Result) string {
	detail := firstLine(strings.TrimSpace(res.Stdout + res.Stderr))
	if detail == "" {
		return "no diagnostic output"
	}
	return detail
}

func canceledRefusal() *core.RefusalError {
	return &core.RefusalError{Code: codeCanceled, Message: msgCanceled}
}

func sandboxUnavailable(message string) *core.RefusalError {
	return &core.RefusalError{Code: codeSandboxUnavailable, Message: core.Msgf("sandbox unavailable: %s", message)}
}

func firstLine(s string) string {
	for i := range len(s) {
		if s[i] == '\n' || s[i] == '\r' {
			return s[:i]
		}
	}
	return s
}
