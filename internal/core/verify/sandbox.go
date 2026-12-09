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
	"time"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/hostsandbox"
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
	sandboxProbeTimeout    = 15 * time.Second
	sandboxProbeCap        = 4 << 10
	sandboxShellArgs       = 3
	goosLinux              = "linux"

	// sandboxMechanismBwrap, sandboxMechanismUnshareNet, and
	// sandboxMechanismSandboxExec are the stable names the records carry, so a
	// reader can tell the full mount shape from the network-only opt-in.
	sandboxMechanismBwrap       = "bwrap"
	sandboxMechanismUnshareNet  = "unshare-net"
	sandboxMechanismSandboxExec = "sandbox-exec"

	// sandboxHostTmpDir is the shared host temp root the bwrap shape replaces
	// and the macOS profile denies.
	sandboxHostTmpDir = "/tmp"

	// sandboxProbeScript is the macOS probe body: it proves Seatbelt permits
	// bash, mktemp, a write and read inside the private TMPDIR, and a read of
	// the working directory (the reviewed root in group mode, the repo cwd in
	// patch mode) before the real command runs.
	sandboxProbeScript = `p=$(mktemp "$TMPDIR/verdict-probe.XXXXXX") && printf ok > "$p" && test -s "$p" && rm -f "$p" && test -r .`

	// msgSandboxNetworkOnly is the warning every network-only run carries: the
	// opt-in exists because bwrap may be absent, and it must never read as the
	// full sandbox.
	msgSandboxNetworkOnly = "sandbox network-only: unshare --net isolates the network alone — " +
		"no mount, filesystem, or PID isolation; the host filesystem (credential paths, /tmp), " +
		"the host /proc (other processes' environments), and filesystem unix sockets " +
		"(docker.sock, the ssh-agent socket) stay reachable, and a unix socket bypasses the " +
		"network namespace. Use --sandbox with bubblewrap for the full shape."

	// msgSandboxUnixSockets is the warning every run under the allowance
	// carries: it is easy to set once and forget.
	msgSandboxUnixSockets = "sandbox.verify_unix_sockets is set: the command can connect to any unix socket in " +
		"its view, a container daemon's or a key agent's among them; remove the setting to close them"

	// sandboxGitName is the one path component git refuses to check out, so
	// it is the only thing under the reviewed root the PR itself cannot plant.
	sandboxGitName = ".git"

	// sandboxGitObjectsDir is a git directory's object store; its payload
	// (loose objects, packs, the commit-graph and pack-list caches) is what
	// `git clone --local` hardlinks, and the hardlink check skips only that.
	sandboxGitObjectsDir = "objects"

	// sandboxGitPayloadDepth is the fewest components a payload file has
	// below its git directory: `objects/<fan-out|pack|info>/<file>`.
	sandboxGitPayloadDepth = 3

	// sandboxGitHooksDir is a git location's hook directory; links in it may
	// point into the tree (the operator's choice, like core.hooksPath).
	sandboxGitHooksDir = "hooks"

	// sandboxGitModulesDir holds a git directory's submodule git
	// directories, each scanned with the same rules.
	sandboxGitModulesDir = "modules"

	// sandboxGitdirPrefix is the exact prefix git requires on a `.git` file.
	sandboxGitdirPrefix = "gitdir: "

	// sandboxGitPointerCap bounds a `.git` file or a commondir file read.
	sandboxGitPointerCap = 4 << 10

	// seatbeltGitComponent matches a `.git` path component in any letter
	// case (APFS is case-insensitive by default, and git finds `.GIT` there),
	// followed by a slash or the end of the path, so `.gitignore`, `.github`,
	// and `.git-blame-ignore-revs` stay writable.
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

// sandboxVarRunDir is /var/run, a symlink to /run on most distros.
const sandboxVarRunDir = "/var/run"

// sandboxInputs is what a mechanism resolves the credential table against:
// the environment the child runs with, the verdict process environment the
// request snapshotted, and the account home from the passwd database. A
// child HOME that differs from the account home still leaves the account's
// real credential stores on disk, so both are hidden. shared points at the
// verify.share directories the mechanism exposes read-only (nil for none),
// a pointer so the inputs stay small enough to pass by value.
type sandboxInputs struct {
	shared      *[]sharedDir
	accountHome string
	childEnv    []string
	hostEnv     []string
}

// sharedDirs lists the directories the mechanism exposes read-only.
func (in sandboxInputs) sharedDirs() []sharedDir {
	if in.shared == nil {
		return nil
	}
	return *in.shared
}

// host is the shared resolver's view of the inputs.
func (in sandboxInputs) host() hostsandbox.Inputs {
	return hostsandbox.Inputs{AccountHome: in.accountHome, ChildEnv: in.childEnv, HostEnv: in.hostEnv}
}

// homes lists every home the credential table resolves under, the child's
// first. An unset child HOME is the one refusal: its paths cannot be named.
func (in sandboxInputs) homes() ([]string, *core.RefusalError) {
	homes, err := in.host().Homes()
	return homes, unavailable(err)
}

// credentialLocations resolves the shared credential table under every home
// and relocation variable ([hostsandbox.Inputs.CredentialLocations]).
func (in sandboxInputs) credentialLocations(root string, expandHomes bool) ([]string, *core.RefusalError) {
	locations, err := in.host().CredentialLocations(root, expandHomes)
	return locations, unavailable(err)
}

// unavailable maps a shared builder's failure onto this verb's refusal, nil
// for nil.
func unavailable(err error) *core.RefusalError {
	if err == nil {
		return nil
	}
	return sandboxUnavailable(err.Error())
}

// seatbeltLiteral quotes one path for the profile
// ([hostsandbox.SeatbeltLiteral]).
func seatbeltLiteral(path string) (string, *core.RefusalError) {
	literal, err := hostsandbox.SeatbeltLiteral(path)
	return literal, unavailable(err)
}

// sandbox is one prepared mechanism: the argv prefix that wraps the command,
// the child-environment overrides the mechanism needs, the stable mechanism
// name the records carry, and the cleanup its private state requires.
type sandbox struct {
	cleanup func() error
	// unmoved asks, before a held launch starts, whether the credential paths
	// still lead where the wrapper hides them.
	unmoved func() error
	// hidden is what no mount of a held launch may show.
	hidden *hostsandbox.Hidden
	// files are the descriptors the wrapper inherits: the held verify.share
	// directories bwrap binds by descriptor.
	files       []*os.File
	tool        string
	mechanism   string
	prefix      []string
	env         []string
	networkOnly bool
	// rules are what a held launch's system call filter allows.
	rules hostsandbox.Rules
}

// argv wraps the verified command: the runner's own exit status is the
// command's, so the watchdog records the same proof an unwrapped run would.
func (sb *sandbox) argv(vcmd string) []string {
	argv := make([]string, 0, len(sb.prefix)+sandboxShellArgs)
	argv = append(argv, sb.prefix...)
	return append(argv, "bash", "-c", vcmd)
}

// probeArgv is the no-op the mechanism proves itself with. Linux runs `true`;
// macOS runs the smoke script, because a Seatbelt profile that compiles can
// still deny bash its own working directory or private TMPDIR.
func (sb *sandbox) probeArgv() []string {
	if sb.tool == sandboxExecTool {
		return append(slices.Clone(sb.prefix), "bash", "-c", sandboxProbeScript)
	}
	return append(slices.Clone(sb.prefix), "true")
}

// spawn runs cmd in the mechanism, unsandboxed on nil. A bwrap launch is held
// until its mounts are checked ([hostsandbox.Gate]) and made again while
// bubblewrap ends before the command could start; the refusal is of one that
// ran nothing: it failed the check, or was too long to start.
func (sb *sandbox) spawn(ctx context.Context, commander core.Commander, cmd *core.Command,
) (core.Result, *core.RefusalError, error) {
	if sb == nil || sb.tool != bwrapTool {
		res, err := commander.Run(ctx, cmd)
		return res, nil, err //nolint:wrapcheck // the caller words the failure
	}
	launch := &hostsandbox.Launch{
		Argv: cmd.Argv, Extra: cmd.ExtraFiles, Hidden: sb.hidden, Unmoved: sb.unmoved, Rules: sb.rules,
		Remedy: "shrink the environment or verify.share, or move files out of the directories the sandbox rebuilds",
	}
	res, refused, err := hostsandbox.Run(ctx, launch, func(argv []string, files []*os.File) (core.Result, error) {
		held := *cmd
		held.Argv, held.ExtraFiles = argv, files
		return commander.Run(ctx, &held)
	}, vanishedMount)
	if refused != nil {
		return res, unavailable(refused), nil
	}
	return res, nil, err //nolint:wrapcheck // as above
}

// vanishedMount reports a launch bubblewrap failed on a path that was gone when
// it came to mount it.
func vanishedMount(res core.Result) bool {
	return hostsandbox.VanishedMount(res.Stdout + res.Stderr)
}

// childEnv applies the mechanism's environment overrides, replacing the base
// snapshot's value for the same name and keeping every other entry.
func (sb *sandbox) childEnv(base []string) []string {
	if sb == nil || len(sb.env) == 0 {
		return base
	}
	return hostsandbox.OverrideEnv(base, sb.env)
}

// close removes the mechanism's private state and reports what survived. It
// is safe on nil and runs at most once.
func (sb *sandbox) close() error {
	if sb == nil || sb.cleanup == nil {
		return nil
	}
	cleanup := sb.cleanup
	sb.cleanup = nil
	return cleanup()
}

// name is the stable mechanism name the records carry, empty when unsandboxed.
func (sb *sandbox) name() string {
	if sb == nil {
		return ""
	}
	return sb.mechanism
}

// unixSockets reports whether the wrapper let the command make unix sockets
// under the operator's allowance.
func (sb *sandbox) unixSockets() bool {
	return sb != nil && sb.rules.UnixSockets
}

// full reports whether the run had the full sandbox shape — bwrap or
// sandbox-exec — which is what a recorded `sandboxed: true` means. The
// network-only opt-in names its mechanism but is never `sandboxed`.
func (sb *sandbox) full() bool {
	return sb != nil && !sb.networkOnly
}

// prepareSandbox builds the wrapper and probes it with a no-op command using
// the same flags before anything executes. A nil sandbox with a nil refusal
// means the run is unsandboxed; every enforcement failure is
// sandbox-unavailable. A failed probe returns the prepared sandbox beside the
// refusal so the caller releases its private state and reports the cleanup.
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

// sandboxMechanism picks the enforced shape for the host. networkOnly is the
// explicit Linux unshare opt-in for hosts without bubblewrap; it never turns
// --sandbox into a weaker mechanism, because the two flags are exclusive and
// the full flag still requires bwrap.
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

// linuxSandboxMechanism keeps the full bwrap shape on --sandbox and the
// unshare opt-in on --sandbox-network-only; neither falls back to the other.
func linuxSandboxMechanism(root string, in sandboxInputs, networkOnly bool) (*sandbox, *core.RefusalError) {
	if networkOnly {
		return unshareNetMechanism(), nil
	}
	// Resolved and read before the wrapper is planned, so a link or a file
	// moved during the plan is seen too.
	written, unresolved := in.credentialLocations(root, true)
	hidden, err := hostsandbox.NewHidden(written, nil)
	// Where each name leads now. The check compares against these alone, so a
	// link replaced by a file, which still resolves to a written name, refuses.
	resolved, moved := hostsandbox.ResolvePaths(written, false)
	prefix, ref := bwrapArgv(root, in)
	rules, settings := filterRules(in)
	if ref = cmp.Or(ref, unresolved, unavailable(err), unavailable(moved), settings); ref != nil {
		return nil, ref
	}
	return &sandbox{
		tool: bwrapTool, mechanism: sandboxMechanismBwrap, prefix: prefix, files: shareFiles(in.sharedDirs()),
		hidden: hidden, rules: rules, unmoved: func() error { return hostsandbox.Unmoved(written, resolved) },
	}, nil
}

// filterRules reads the unix socket allowance from the settings file of the
// operator running verdict, never from the checkout. A file that cannot be
// parsed refuses the run, as it refuses a review.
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

// unsupportedMechanism names the right missing mechanism for the requested
// boundary instead of reporting one generic refusal.
func unsupportedMechanism(goos string, networkOnly bool) (*sandbox, *core.RefusalError) {
	if networkOnly {
		return nil, networkOnlyRefusal(goos)
	}
	return nil, sandboxUnavailable(goos +
		" has no enforced sandbox — --sandbox needs Linux with bubblewrap, or macOS with sandbox-exec")
}

// networkOnlyRefusal keeps the Linux-only opt-in typed and explicit on every
// other host instead of silently accepting a mechanism it cannot build.
func networkOnlyRefusal(goos string) *core.RefusalError {
	linuxOnly := " — --sandbox-network-only is a Linux unshare --net opt-in"
	if goos == "darwin" {
		return sandboxUnavailable(goos + " has no unshare network-only sandbox" + linuxOnly +
			"; use --sandbox here for sandbox-exec (no network, no Mach services, writes only to the reviewed root " +
			"and a private TMPDIR, credential paths and host /tmp denied)")
	}
	return sandboxUnavailable(goos + " has no unshare network-only sandbox" + linuxOnly)
}

// unshareNetMechanism is the network-only Linux fallback: a user namespace
// with the caller mapped to root inside it, then a network namespace. No
// mount, filesystem, or PID namespace is created.
func unshareNetMechanism() *sandbox {
	return &sandbox{
		tool:        unshareTool,
		mechanism:   sandboxMechanismUnshareNet,
		prefix:      []string{unshareTool, "--user", "--map-root-user", "--net", "--"},
		networkOnly: true,
	}
}

// bwrapArgv is the enforced shape of the manual recipe: a read-only host, a
// writable reviewed root, a private /tmp, an empty /run, a fresh /dev and
// /proc under a private PID namespace, empty credential paths, and no
// network. The directories a credential could appear in are rebuilt first
// ([hostsandbox.View]). The repo bind follows the tmpfs mounts so a checkout
// under /tmp or /run survives the one that replaces its parent.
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
	view, mounts, ref := bwrapView(in, repo, locations, varRun)
	if ref != nil {
		return nil, ref
	}
	argv := slices.Concat([]string{bwrapTool, bwrapROBind, "/", "/"}, mounts, []string{
		"--dev", "/dev",
		"--proc", "/proc",
		"--unshare-pid",
		// A verdict run as root would hand on what it takes to undo these mounts.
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
	argv = slices.Concat(argv, covers, view.Remounts([]string{repo}), sealed)
	return append(argv, "--unshare-net", "--new-session", "--die-with-parent", "--"), nil
}

// bwrapCredentialMounts covers each credential location, and gives the
// remounts that turn the covered directories read-only. Those go after every
// mount, which a read-only parent would take no mount point for: a writable
// directory is memory the command fills with nothing counting it.
func bwrapCredentialMounts(locations []string) (covers, sealed []string) {
	for _, mount := range hostsandbox.CredentialMounts(locations) {
		covers = append(covers, mount.Argv()...)
		if mount.Dir {
			sealed = append(sealed, "--remount-ro", mount.Dest)
		}
	}
	return covers, sealed
}

// replacedRoots are the roots the wrapper mounts over itself.
func replacedRoots(varRun []string) []string {
	replaced := []string{sandboxHostTmpDir, sandboxRuntimeDir, "/dev", "/proc"}
	if len(varRun) > 0 {
		replaced = append(replaced, varRun[len(varRun)-1])
	}
	return replaced
}

// bwrapView plans and mounts the rebuilt directories that keep a credential
// created during the command out of it, refusing a root or a share the view
// cannot cover; varRun is the /var/run mount, if any.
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

// bwrapExposure refuses a reviewed root or a shared directory whose bind would
// show a credential. The root is writable and a share appears under another
// name, so neither can be rebuilt around one.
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

// bwrapShareExposure refuses a share that is, holds, or sits in a credential
// location.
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

// bwrapGitReads shows the git directories outside the reviewed root read-only.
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

// sandboxGitBindTargets validates the reviewed root's git control locations
// for bwrap and returns what to bind read-only over the writable root: the
// top-level entry of the root that holds each in-root path git would walk.
// Binding only a git directory deep in the tree would leave its in-root
// ancestors renamable — the command could move `meta` aside and put a link
// of its own at `meta` — while a top-level bind is a mount point (rename
// fails EBUSY) and pins its whole subtree. bwrap can protect only paths that
// exist, so every in-root component on the walk must exist and be a real
// directory; a missing one or a symlink refuses. A location outside the root
// is already read-only under `--ro-bind / /` (or private under the /tmp and
// /run tmpfs mounts).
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

// bwrapBind and bwrapROBind are bwrap's read-write and read-only bind
// options; each binds a host path onto the same path in the sandbox.
const (
	bwrapBind   = "--bind"
	bwrapROBind = "--ro-bind"
)

// argv renders the plan in mount order: pins, then anchors, then the held
// paths, so each read-only hold lands on an anchored, unrenamable parent.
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

// sandboxGitBinds is the bwrap mount plan for the git control paths: the
// top-level entries holding the root's own git walks, bound read-only;
// then the directories above each nested git path, self-bound read-write
// so none can be renamed; then those nested paths, bound read-only.
type sandboxGitBinds struct {
	pins    []string
	anchors []string
	held    []string
}

// sandboxGitBindPlan pins every walked in-root path at its top-level entry
// and holds each nested path exactly ([sandboxNestedPins]).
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

// sandboxGitRoot is the reviewed root the git walks classify paths against:
// its literal and resolved spellings, and its file identity. Spelling alone
// cannot decide whether a path is inside the root: on a case-insensitive
// volume `../proberoot` names `ProbeRoot`, and on macOS the firmlink
// spelling `/System/Volumes/Data/private/var/…` names `/private/var/…`.
// Identity ([os.SameFile]) decides, and a path inside the root by identity
// but under neither spelling refuses: skipping it as outside would leave it
// writable, and a rule in the alias spelling would not hold (Seatbelt
// matches the firmlink-resolved path).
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

// inside reports whether path sits strictly below the root under one of its
// spellings, and refuses a path that sits below it by identity alone.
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

// below reports whether one of path's proper ancestors is the root, by
// identity. The walks hand it physical paths (every link already followed),
// so its ancestors are the directories the kernel would traverse.
func (r sandboxGitRoot) below(path string) bool {
	return sandboxAncestorIs(filepath.Dir(path), r.id)
}

// heldRefusal refuses, on both platforms, a git directory that is the
// reviewed root or one of its ancestors, by identity: the root is writable,
// so its hooks, config, or refs would be too, and no rule below the root can
// take that back. A target that does not exist is left to the caller.
func (r sandboxGitRoot) heldRefusal(final string) *core.RefusalError {
	if target, err := os.Stat(final); err == nil && sandboxAncestorIs(r.real, target) {
		return sandboxUnavailable(fmt.Sprintf("the git location %s is the reviewed root or holds it, so the "+
			"writable root would make the git directory writable — verify from a checkout outside its git "+
			"directory", final))
	}
	return nil
}

// sandboxAncestorIs reports whether path, or one of its ancestors, is the
// file want. Where a match allows something (a share inside the checkout), the
// caller holds want; the reviewed root's own identity and a target just
// looked up are not held, and a match with them only refuses.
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

// sandboxSameFile reports whether path exists and is the file want, which is
// held or only refuses on a match, as for [sandboxAncestorIs].
func sandboxSameFile(path string, want os.FileInfo) bool {
	info, err := os.Stat(path)
	return err == nil && os.SameFile(info, want)
}

// sandboxTopLevel returns the root's top-level entry that holds path, spelled
// under the literal root, when path sits strictly below the root in either
// of its spellings.
func sandboxTopLevel(path, repo, realRepo string) (string, bool) {
	for _, base := range []string{repo, realRepo} {
		if rel, ok := sandboxRelInside(base, path); ok {
			first, _, _ := strings.Cut(rel, string(filepath.Separator))
			return filepath.Join(repo, first), true
		}
	}
	return "", false
}

// sandboxGitChainStrict follows one `.git` (the root's, or a nested one,
// whose relative `gitdir:` resolves from base) and, when present, the
// commondir its git directory names. It returns the `.git` itself first,
// then every in-root path the walks visit, and the git directory. Each
// pointer must parse and name an existing directory, and no control file in
// the git locations may have a second name.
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

// sandboxGitCommondirStrict follows the commondir a git directory names, if
// it has one, and returns the walk and the common directory ("" for none).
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

// sandboxGitFollowStrict walks one pointer's raw target and refuses every
// shape bwrap cannot pin: a target that is not an existing directory, one
// that is the root itself, and any in-root component on the walk that is a
// symlink (it could be replaced) or does not exist yet (it could be created
// as a symlink, which is how `a/../g` escapes once `a` appears). It returns
// the in-root paths visited, the target included, and the target.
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

// sandboxGitStrictStep classifies one walked component and, when it sits
// inside the root, refuses the shapes bwrap cannot pin.
func sandboxGitStrictStep(pointer string, step sandboxGitStep, root sandboxGitRoot) (bool, *core.RefusalError) {
	inside, ref := root.inside(pointer, step.path)
	if ref != nil || !inside {
		return false, ref
	}
	return true, sandboxGitStepRefusal(pointer, step)
}

// sandboxGitTargetRefusal refuses a walk's target that is not an existing
// directory, or that is or holds the root. A target inside the root under
// another spelling needs no check here: it is a walked component, or an
// ancestor of one, and that component refuses first.
func sandboxGitTargetRefusal(pointer, final string, root sandboxGitRoot) *core.RefusalError {
	if info, err := os.Stat(final); err != nil || !info.IsDir() {
		return sandboxUnavailable(fmt.Sprintf("%s names the git directory %s, which does not exist as a "+
			"directory, so the command could create it and git would run its hooks later — fix or remove the "+
			"pointer, or verify a fresh clone", pointer, final))
	}
	return root.heldRefusal(final)
}

// sandboxGitStepRefusal refuses one in-root component of a pointer walk that
// the command could turn into a link git would follow.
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

// sandboxGitStep is one path a git pointer walk visits, before any symlink
// at it is followed.
type sandboxGitStep struct {
	path    string
	missing bool
	symlink bool
}

// sandboxGitWalk resolves a pointer's raw target the way the kernel and git
// do: `.` stays, `..` pops the directory reached so far (after every symlink
// before it was followed), and every other component is Lstat'ed and, when it
// is a symlink, followed. It returns each component path it visits and the
// final path. Cleaning the target first would be wrong: `a/../g` cleans to
// `g` and never looks at `a`, while git resolves `a` and goes wherever it
// points.
func sandboxGitWalk(base, raw string) ([]sandboxGitStep, string) {
	var w sandboxGitWalker
	final := w.walk(base, raw)
	return w.steps, final
}

// sandboxGitMaxHops bounds the links one pointer walk follows, as the
// kernel's own limit does; past it the walk stops at the link and the target
// fails to resolve.
const sandboxGitMaxHops = 40

// sandboxGitWalker records every component one pointer walk visits,
// including each one inside a symlink's target: links are resolved one hop
// at a time, never with EvalSymlinks, so a link reached only through another
// link (an in-root link behind an outside-root one) is still a recorded step
// the caller refuses or write-denies.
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

// visit inspects one component and returns where the walk stands after it:
// the component itself, or, for a symlink, wherever walking its target from
// the link's directory leads.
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

// sandboxIsSeparator splits a pointer on `/` (git writes it) and on the
// host separator.
func sandboxIsSeparator(r rune) bool {
	return r == '/' || r == filepath.Separator
}

// sandboxGitInspectRefusal names the real I/O error when a git location
// cannot be inspected.
func sandboxGitInspectRefusal(path string, err error) *core.RefusalError {
	return sandboxUnavailable(fmt.Sprintf("could not inspect %s (%v), so it cannot be protected", path, err))
}

// sandboxGitRootRefusal refuses a reviewed root whose `.git` bwrap cannot
// make read-only. bwrap protects a path only by mounting over it, and it
// creates a missing mount point inside the new root — under the writable
// root bind that is a write to the host tree — so a root with no `.git` has
// no clean read-only shape: the command could create <root>/.git/hooks or
// config that git runs later outside any sandbox. A symlinked `.git` is the
// same gap, because only the link's target can be bound read-only and the
// link itself stays replaceable. An error other than "does not exist" is
// named as itself. macOS needs no `.git` to exist — its profile denies writes
// to every `.git` path below the root, existing or not — but refuses a
// symlinked one the same way ([sandboxGitDirs]).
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

// sandboxGitSymlinkedDotRefusal refuses a symlinked `.git` on both
// platforms. bwrap can protect only the link's target, so the link itself
// stays replaceable; Seatbelt denies the link and its target by path, but
// when the target is a `gitdir:` file git reads it through the link, and the
// walk, which reads only a regular `.git`, would leave the git directory it
// names unprotected.
func sandboxGitSymlinkedDotRefusal(dotgit string) *core.RefusalError {
	return sandboxUnavailable(fmt.Sprintf("the reviewed root's %s is a symlink, and only its target can be "+
		"protected, so the link or the pointer it reaches could send git to a git directory that runs later — "+
		"replace the link with the directory or a `gitdir:` file, or verify a fresh clone", dotgit))
}

// sandboxRelInside returns path relative to base when path is strictly below
// base.
func sandboxRelInside(base, path string) (string, bool) {
	rel, err := filepath.Rel(base, path)
	if err != nil || rel == "." || rel == ".." || filepath.IsAbs(rel) ||
		strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return rel, true
}

// sandboxGitOutsideDirs lists the root's git directory and common directory
// when they sit outside the root, as a linked worktree's do — the snapshot
// verify runs the command in keeps its git directory in the checkout it was
// made from. Git inside the root needs to read them, and both mechanisms
// hide the host temp roots a checkout may live under, so each is
// re-exposed read-only; every write there stays denied. The strict walks
// refuse a malformed pointer first, so a pointer that does not resolve here
// adds nothing.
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
	// A parent sorts before its children, so a bwrap bind of the common
	// directory never lands over the admin directory bound inside it.
	slices.Sort(outside)
	return slices.Compact(outside)
}

// sandboxPointedGitDirs is the git directory a `.git` file names and the
// common directory that one names, if any; nothing for a `.git` directory.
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

// sandboxGitDirs lists, for the macOS profile, every in-root path a git
// pointer walk visits — `<root>/.git`, each component of the `gitdir:` and
// commondir walks (missing ones and symlinks included, links behind other
// links too), and the git directories they reach — so each is write-denied
// by path. It refuses first what Linux refuses on the same grounds: a
// symlinked `.git` or pointer file, a git directory that is or holds the
// root, a walk that reaches inside the root under another spelling, and a
// git control file with a second hard link. A component that
// does not exist yet is denied too, so it cannot be created as a link; one
// that is a symlink keeps its own spelling denied, so it cannot be replaced.
// Paths outside the root are left out: every write there is denied already,
// and a subpath rule on an ancestor of the root would deny the root itself.
func sandboxGitDirs(repo string) ([]string, *core.RefusalError) {
	root, ref := newSandboxGitRoot(repo)
	if ref != nil {
		return nil, ref
	}
	dirs, ref := sandboxRootGitDirs(root)
	if ref != nil {
		return nil, ref
	}
	// The nested scan runs whether or not the root has a `.git`: a nested
	// `gitdir:` file can name an ordinary in-root directory either way. No
	// index is read — the `.git` component rule already denies creating a
	// `.git` at any submodule path, so its refusals would protect nothing.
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

// sandboxRootGitDirs lists the in-root paths the root's own `.git` walks
// visit, or none when the root has no `.git`.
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

// sandboxNestedGitDirs runs one nested `.git` through the same walks and
// scans as the root's. Its writes are already denied by the `.git`
// component rule; what this adds is the git directory a nested `gitdir:`
// file names under an ordinary in-root name, and the refusals.
func sandboxNestedGitDirs(dotgit string, root sandboxGitRoot) ([]string, *core.RefusalError) {
	info, err := os.Lstat(dotgit)
	if err != nil {
		return nil, sandboxGitInspectRefusal(dotgit, err)
	}
	return sandboxGitDirsAt(dotgit, filepath.Dir(dotgit), info, root)
}

// sandboxGitDirsAt lists the in-root paths one `.git` (resolving a relative
// `gitdir:` from base) and its commondir walk visit, after the location
// scans.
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

// sandboxGitdirDirs lists the in-root paths of the `gitdir:` walk a `.git`
// file names, and the git directory it reaches.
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

// sandboxGitCommondirDirs lists the in-root paths of the commondir walk, if
// the git directory names one, and the common directory ("" for none).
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

// sandboxGitInRoot keeps the walk's paths, and its target, that sit strictly
// below the root, refusing one that does under another spelling.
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

// sandboxGitLocationsRefusal scans every git location — the `.git` entry,
// the git directory, and the common directory, inside the root or not — for
// a control file the path rules cannot hold. Seatbelt denies writes by path
// and bwrap by mount, so two shapes would reach a protected file from the
// writable root:
//
//   - a second hard link: `cfg` linked to `.git/config` would let the
//     command append `core.fsmonitor` through `cfg`, and a link to the
//     `.git` pointer would let it repoint git. A link made at run time is
//     not the gap (Seatbelt denies it; link(2) across the bwrap mounts fails
//     EXDEV), so the check runs once, at setup. Only object payload is
//     exempt, in each git directory the scan finds (the location itself and
//     every submodule git directory under `modules/`): loose objects, packs,
//     and the commit-graph and pack-list caches, which `git clone --local`
//     hardlinks by design. Everything else, `objects/info/alternates`
//     included (it redirects object lookup), is a control file.
//   - a symlink whose target the command could rewrite: `config -> ../cfg`
//     makes git read config from the tree. A target outside the root, or
//     inside one of the protected git locations — reached through real
//     directories, never an in-root link the command could swap — is
//     allowed. So is any link under a git directory's `hooks/`: hook code
//     in the tree is the operator's choice, the same concession as
//     `core.hooksPath` pointing at `.husky/`.
//
// A location that does not exist, or an entry that vanishes mid-walk, has
// nothing left to alias; every other walk error refuses.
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

// sandboxHoldProtected is what each of locations names, a missing one left
// out, held until release: the scan allows a link into one of these, so a file
// made since must not pass for it.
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

// sandboxGitScanner walks one git location. info reads an entry's
// metadata; it is a field so a test can make an entry vanish mid-walk.
// gitdirs is the stack of git directories enclosing the current entry: the
// location at the bottom, then each submodule git directory below a
// `modules/`. WalkDir visits in depth-first pre-order, so a git directory
// is pushed before its contents and popped once the walk leaves it; each
// entry costs amortized constant work however many submodules there are.
// checks, pushes, and depth (the deepest the stack got) are for the
// scaling test.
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

// run walks the location; the first refusal stops the walk and is
// returned.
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

// visit checks one walked entry.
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

// noteSubmoduleGitdir records a directory below a git directory's
// `modules/` that is itself a git directory (it holds a `HEAD`). A
// submodule's name may contain slashes, so any depth below `modules/`
// qualifies, and its own `modules/` nests further.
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

// relToGitdir is path relative to the innermost git directory that holds
// it, popping the git directories the walk has left.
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

// objectPayload reports whether path is object payload of its git
// directory: `objects/<2 hex>/…`, `objects/pack/…`, or the commit-graph and
// pack-list caches under `objects/info/`.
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

// sandboxIsHexByte reports whether name is a loose-object fan-out
// directory: two lowercase hex digits.
func sandboxIsHexByte(name string) bool {
	return len(name) == 2 && strings.Trim(name, "0123456789abcdef") == ""
}

// hardlinkRefusal refuses a regular file with more than one name.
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

// symlinkRefusal refuses a link, outside `hooks/`, whose target — or any
// component on the way to it — sits inside the root outside the protected
// git locations, where the command could rewrite or swap it. The target is
// walked hop by hop like a pointer, from the link's directory.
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

// writable reports whether path sits strictly inside the root, by spelling
// or by identity, and outside every protected git location. Protection is
// decided without following links: an in-root link (`configs -> .git`)
// resolves into a git location, but the link itself is the command's to
// swap, so a walked step that is such a link counts as writable.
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

// sandboxAncestorIsNode reports whether path, or one of its ancestors, is
// the file want, comparing each node itself (Lstat): a symlink is its own
// file, never its target. A match allows the path, so the caller holds want
// ([sandboxHoldProtected]).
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

// sandboxGitPointerRaw reads one git pointer file the way git does — the
// whole file, with only trailing CR and LF stripped (spaces are part of the
// path) and, for `.git`, the exact `gitdir: ` prefix — so the target is the
// one git will use. The open never blocks (a FIFO is refused, not waited
// on), and a non-regular file, a read error, or a file past the cap refuses
// instead of yielding a prefix. A pointer that is a symlink refuses before
// it is read, on every platform: only the link would be protected, and the
// file it names could sit in the writable root, where the command could
// rewrite it and send git to a git directory nobody protected. present is
// false only when the file does not exist.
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

// sandboxVarRunMount hides /var/run only when it is a real directory: a
// symlink to /run is already covered by the runtime mount, and bwrap refuses
// to mount over a symlink.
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

// sandboxFilesystemRootRefusal refuses a reviewed root that is, or resolves
// to, the filesystem root: a root that is a symlink to `/` would otherwise
// make the whole host writable once the mechanism resolves it.
func sandboxFilesystemRootRefusal(repo, verb string) *core.RefusalError {
	path, ok := hostsandbox.FilesystemRoot(repo)
	if !ok {
		return nil
	}
	return sandboxUnavailable(fmt.Sprintf(
		"the reviewed root %s is the filesystem root %s; refusing to %s the whole host writable", repo, path, verb))
}

// sandboxExecMechanism is the macOS shape: a generated Seatbelt profile that
// denies the network, every Mach service but one lookup-only allow, and every
// write outside the reviewed root and one per-run private directory, and
// denies reads of the credential table and the shared host temp roots.
// Seatbelt has no mount namespace, so this hides paths by policy rather than
// replacing them. The child's TMPDIR/TMP/TEMP, GOTMPDIR, GOCACHE, and
// XDG_CACHE_HOME point into the private directory so common toolchains keep
// a writable scratch and cache.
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

// sandboxExecPrivate creates the per-run private directory and the profile
// around it. The directory is removed on every setup failure, through one
// guarded deferred cleanup at its acquisition (GO-DEFER-01); the caller's
// sandbox owns it on success.
func sandboxExecPrivate(in sandboxInputs, repo, tmpBase string) (private, profile string, ref *core.RefusalError) {
	private, err := storepath.MkdirTemp(tmpBase, hostsandbox.PrivateDirPrefix)
	if err != nil {
		return "", "", sandboxUnavailable(fmt.Sprintf("could not create the private temporary directory: %v", err))
	}
	// The acquired path is bound now: the failure returns below clear the
	// named result before this runs.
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

// sandboxExecPrivateProfile creates the private cache directory, then builds
// the profile around the private tree.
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
	})
}

// sandboxExecProfile builds the profile in precedence order — Seatbelt
// applies the last matching rule — so each later rule overrides the earlier
// ones it overlaps:
//
//  1. the header: network, every Mach service but the allowlist, and every
//     write denied;
//  2. reads and writes denied under the shared host temp roots;
//  3. reads and writes re-allowed for the private tree and the reviewed root
//     (each as written and as its realpath), reads alone for the root's git
//     directories outside it and the verify.share directories, plus metadata
//     reads of their ancestor directories alone, so realpath and git's
//     repository discovery work for a root under a denied temp root while
//     listing it stays denied;
//  4. the device writes a shell needs re-allowed;
//  5. writes denied to every `.git` path component under the reviewed root
//     (the root's own git directory, a nested repository, a `.git` file, in
//     any letter case, existing or not) and to the git directories a `.git`
//     file or a commondir points at — the only paths under the root the PR
//     cannot already control, and the ones git executes from later;
//  6. writes denied to the verify.share directories, which the snapshot
//     reaches through a link into the checkout;
//  7. the credential locations denied last, so a reviewed root under HOME
//     cannot re-expose one.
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

// sandboxProfileDenials renders the profile's last rules, each overriding the
// allows before it: the git control denials, the write denials on the shared
// directories, and the credential locations last of all.
func sandboxProfileDenials(b *strings.Builder, roots []string, in *sandboxProfileInputs) *core.RefusalError {
	if ref := sandboxGitWriteDenials(b, roots, sandboxNodePaths(in.gitDirs)); ref != nil {
		return ref
	}
	if ref := unavailable(hostsandbox.WriteDenials(b, hostsandbox.ExpandRealpaths(in.shared))); ref != nil {
		return ref
	}
	return unavailable(hostsandbox.PrefixDenials(b, in.credentials))
}

// sandboxProfileInputs is what one Seatbelt profile is built from.
type sandboxProfileInputs struct {
	root        string
	private     string
	tmpBase     string
	credentials []string
	gitDirs     []string
	// gitReads are the root's git directories outside it, re-allowed for
	// reads only ([sandboxGitOutsideDirs]).
	gitReads []string
	// shared are the checkout directories verify.share exposes: re-allowed
	// for reads, and denied for writes after every write allow.
	shared []string
}

// sandboxGitWriteDenials renders the git control denials: one regex per root
// spelling for any `.git` component below it, then one subpath per resolved
// git directory (which may sit under the root without a `.git` name).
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

// sandboxNodePaths cleans every path and adds the spelling of its own node —
// its resolved parent plus its name — without ever following the path
// itself. The git denials use it instead of [hostsandbox.ExpandRealpaths]:
// every git path is strictly below the root, and a walked in-root link must be
// denied as the link (so it cannot be replaced), never as its target — a
// link to `..` would otherwise deny the root's parent and with it every
// write to the root. A link's in-root target is a walked path of its own.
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
	pctx, cancel := context.WithTimeout(ctx, sandboxProbeTimeout)
	defer cancel()
	res, ref, err := sb.spawn(pctx, commander, &core.Command{
		Argv: sb.probeArgv(), Env: sb.childEnv(env), Dir: workDir, ExtraFiles: sb.files, OutputCap: sandboxProbeCap,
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
		return sandboxUnavailable(fmt.Sprintf("%s did not finish its sandbox probe within %s", sb.tool, sandboxProbeTimeout))
	}
	if res.ExitCode != 0 {
		return sandboxUnavailable(fmt.Sprintf(
			"%s could not create the sandbox (exit %d: %s)%s",
			sb.tool, res.ExitCode, sandboxDetail(res), sb.probeRemedy(sandboxDetail(res))))
	}
	return nil
}

// startRemedy names the tool the requested boundary needs when its runner
// could not even spawn, per mechanism, instead of one generic sentence.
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

// probeRemedy is the cause a failed probe names, per mechanism: only the
// namespace builders depend on unprivileged user namespaces, and only the
// network-only opt-in points back at the full shape. detail is the runner's own
// diagnostic, where bubblewrap names the call that refused its filter.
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

// sandboxDetail trims the mechanism's diagnostic to its first line for the
// refusal.
func sandboxDetail(res core.Result) string {
	detail := firstLine(strings.TrimSpace(res.Stdout + res.Stderr))
	if detail == "" {
		return "no diagnostic output"
	}
	return detail
}

// canceledRefusal keeps a canceled wait on the service's existing contract
// instead of reporting the sandbox as unavailable.
func canceledRefusal() *core.RefusalError {
	return &core.RefusalError{Code: codeCanceled, Message: msgCanceled}
}

func sandboxUnavailable(message string) *core.RefusalError {
	return &core.RefusalError{Code: codeSandboxUnavailable, Message: core.Msgf("sandbox unavailable: %s", message)}
}

// firstLine trims s to its first line.
func firstLine(s string) string {
	for i := range len(s) {
		if s[i] == '\n' || s[i] == '\r' {
			return s[:i]
		}
	}
	return s
}
