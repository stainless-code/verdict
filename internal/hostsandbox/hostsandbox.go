// Package hostsandbox holds the OS-sandbox building blocks verify's command
// sandbox and run's review sandbox share: the credential table and the homes
// it resolves under, the Linux mounts that hide it, the Seatbelt rule
// renderers and path spellings macOS matches, and the private scratch tree a
// sandboxed child writes in. Each verb composes its own policy from them, so
// the table and the quoting rules exist once.
package hostsandbox

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/storepath"
)

// The sandbox runners and the bwrap mount options both policies use.
const (
	BwrapTool       = "bwrap"
	SandboxExecTool = "sandbox-exec"
	SandboxExecPath = "/usr/bin/sandbox-exec"
	Tmpfs           = "--tmpfs"
	Bind            = "--bind"
	ROBind          = "--ro-bind"
)

const (
	// PrivateDirPrefix names the per-run temporary directory a sandboxed
	// child gets as TMPDIR/TMP/TEMP; the policy allows it and denies the
	// shared host temp roots around it.
	PrivateDirPrefix = "verdict-sandbox-"

	// PrivateDirMode restores owner access to every directory under the
	// private tree before removal, so a child that dropped its own
	// permissions cannot strand the tree on the host.
	PrivateDirMode = 0o700

	// GoCacheDir is the Go build cache the child is pointed at inside its
	// private directory: the policy denies writes everywhere else, so the
	// default caches under HOME fail.
	GoCacheDir = "go-build"
	// CacheDir is the XDG cache the child is pointed at, for the same reason.
	CacheDir = "cache"
)

const (
	// SeatbeltServiceDenials closes the operations `(allow default)` grants
	// that reach outside the run without a file write: LaunchServices
	// (lsopen, which alone stops `open` and `osascript ... launch`),
	// AppleEvents (appleevent-send), launchd job submission (job-creation),
	// distributed notifications, and signals to any process the command did
	// not start. The signal rule is the only guard against the command
	// killing the operator's own processes, since Seatbelt has no PID
	// namespace.
	SeatbeltServiceDenials = `(deny lsopen)(deny appleevent-send)(deny job-creation)` +
		`(deny distributed-notification-post)(deny signal)(allow signal (target same-sandbox))`

	// SeatbeltDeviceWrites re-allows the device writes a shell needs after a
	// blanket write denial: the bit bucket, the controlling terminal, and the
	// descriptor aliases (/dev/stdout and /dev/stderr resolve under /dev/fd).
	SeatbeltDeviceWrites = `(allow file-write* (literal "/dev/null") (literal "/dev/tty") (regex #"^/dev/fd/"))`

	// SeatbeltTTYDenial closes every terminal, after the shared device writes
	// re-open /dev/tty: with a terminal fd a process can push input into the
	// operator's shell (TIOCSTI), read-only or not.
	SeatbeltTTYDenial = `(deny file-read* file-write* file-ioctl (literal "/dev/tty") (regex #"^/dev/ttys[0-9]+$"))`

	// SeatbeltOfflineHeader keeps the network denial, denies every Mach
	// service lookup but the allowlist after it, and denies every write
	// outside the paths allowed later. A path policy alone leaves
	// service-mediated channels open: cfprefsd writes ~/Library/Preferences
	// for `defaults write`, the pasteboard server reads and writes the
	// operator's clipboard, the keychain broker hands out stored tokens,
	// LaunchServices and AppleEvents start other apps outside the sandbox.
	// Every one of them is reached by a bootstrap lookup of a global name, so
	// default-deny closes the whole class, including services nobody has
	// listed yet. Seatbelt applies the last matching rule, so the allows that
	// follow re-open only what they name.
	SeatbeltOfflineHeader = `(version 1)(allow default)(deny network*)` +
		`(deny mach-lookup)` + seatbeltOfflineMachAllow + SeatbeltServiceDenials +
		`(deny file-write* (subpath "/"))`

	// seatbeltOfflineMachAllow is the whole Mach allowlist, found by running
	// git, go build/test, node/npm, python3, make, cc, perl, ruby, and a
	// shell under a blanket deny: they all work with no service at all except
	// the passwd and group lookups (getpwuid, getgrgid), which libinfo
	// answers through opendirectoryd. Without it `whoami` prints the uid and
	// Go's [os/user.Current] fails, which test suites call. The endpoint is
	// lookup-only: record writes go through opendirectoryd's separate API
	// service, which stays denied.
	seatbeltOfflineMachAllow = `(allow mach-lookup (global-name "com.apple.system.opendirectoryd.libinfo"))`
)

const (
	// seatbeltFirstPrintable and seatbeltDelete bound the characters a
	// Seatbelt string literal can represent; anything below or DEL refuses.
	seatbeltFirstPrintable = ' '
	seatbeltDelete         = 0x7f

	// envSeparator splits one environment entry into its name and value.
	envSeparator = "="

	msgHomeUnset = "HOME is unset in the child environment, so the credential paths under it cannot be hidden"
)

// CredentialPaths starts the credential table both platforms hide
// (credentialTable adds every catalog row's logins), relative to every home
// the account answers to: directories behind an empty tmpfs,
// files behind a read-only /dev/null bind on Linux, and denied reads and
// writes under Seatbelt on macOS. Only entries that exist are mounted on
// Linux, where the [View] keeps one created later out; macOS denies the whole
// table. New entries go at the end so the mount order of the existing ones
// never moves.
var CredentialPaths = []string{
	".aws",
	".ssh",
	filepath.Join(".config", "gh"),
	".docker",
	".kube",
	filepath.Join(".config", "gcloud"),
	".azure",
	".gnupg",
	".netrc",
	".git-credentials",
	".npmrc",
	".pypirc",
	".terraform.d",
	filepath.Join(".cargo", "credentials.toml"),
	filepath.Join(".cargo", "credentials"),
	".vault-token",
	filepath.Join("Library", "Keychains"),
	filepath.Join(".config", "glab-cli"),
	filepath.Join(".codex", "auth.json"),
	filepath.Join(".local", "share", "opencode", "auth.json"),
	filepath.Join(".pi", "agent", "auth.json"),
	filepath.Join(".claude", ".credentials.json"),
	filepath.Join(".config", "github-copilot"),
	filepath.Join(".gemini", "oauth_creds.json"),
	filepath.FromSlash(".config/git/credentials"),
	filepath.Join(".local", "share", "opencode", "mcp-auth.json"),
	// The X11 cookie: without it the display's socket, which a shared
	// network namespace leaves reachable on Linux, refuses the connection.
	".Xauthority",
	// Password-manager and hardware-key ssh agents keep their sockets under
	// HOME, outside every hidden temp root.
	".1password",
	".bitwarden-ssh-agent.sock",
	filepath.Join("Library", "Group Containers", "2BUA8C4S2C.com.1password"),
	filepath.Join("Library", "Containers", "com.maxgoedjen.Secretive.SecretAgent"),
	// opencode's whole data directory: its database keeps the logins in a
	// credential table, the same tokens auth.json held, and SQLite makes and
	// removes the database's journal and write-ahead log as connections come
	// and go — a file that does not exist when bwrap starts gets no mount of
	// its own — under a name a release channel may change.
	filepath.Join(".local", "share", "opencode"),
}

// credentialVar is one environment variable that relocates a credential
// store away from its home-relative default: the path it names (joined with
// suffix), or every entry of a path list.
type credentialVar struct {
	name   string
	suffix string
	list   bool
	// database hides the directory of the database file the value names.
	database bool
}

// xdgConfigHome relocates the XDG config directory several stores live in.
const xdgConfigHome = "XDG_CONFIG_HOME"

// xdgDataHome relocates the XDG data directory opencode keeps its logins
// in, and envOpenCodeDB opencode's database alone.
const (
	xdgDataHome   = "XDG_DATA_HOME"
	envOpenCodeDB = "OPENCODE_DB"
)

// credentialEnv is the relocation half of the table, read from both the
// child environment and the verdict process environment, so a store moved by
// the operator's shell is hidden even when the child never sees the
// variable. Relative values are skipped: they resolve against the reviewed
// root the command may already read.
var credentialEnv = []credentialVar{
	{name: xdgConfigHome, suffix: "gh"},
	{name: "GH_CONFIG_DIR"},
	{name: "AWS_SHARED_CREDENTIALS_FILE"},
	{name: "AWS_CONFIG_FILE"},
	{name: "DOCKER_CONFIG"},
	{name: "KUBECONFIG", list: true},
	{name: "CLOUDSDK_CONFIG"},
	{name: xdgConfigHome, suffix: "glab-cli"},
	{name: "GLAB_CONFIG_DIR"},
	{name: "CODEX_HOME", suffix: "auth.json"},
	{name: xdgDataHome, suffix: filepath.Join("opencode", "auth.json")},
	{name: "PI_CODING_AGENT_DIR", suffix: "auth.json"},
	{name: "CLAUDE_CONFIG_DIR", suffix: ".credentials.json"},
	{name: xdgConfigHome, suffix: "github-copilot"},
	{name: xdgConfigHome, suffix: filepath.FromSlash("git/credentials")},
	{name: xdgDataHome, suffix: filepath.Join("opencode", "mcp-auth.json")},
	{name: "XAUTHORITY"},
	{name: xdgDataHome, suffix: "opencode"},
}

// Inputs is what a policy resolves the credential table against: the
// environment the child runs with, the verdict process environment, and the
// account home from the passwd database. A child HOME that differs from the
// account home still leaves the account's real credential stores on disk, so
// both are hidden.
type Inputs struct {
	AccountHome string
	ChildEnv    []string
	HostEnv     []string
}

// Homes lists every home the credential table resolves under, the child's
// first. An unset child HOME is the one refusal: its paths cannot be named.
func (in Inputs) Homes() ([]string, error) {
	home, ok := Home(in.ChildEnv)
	if !ok {
		return nil, jq.NewErr(msgHomeUnset)
	}
	if !filepath.IsAbs(home) {
		return nil, jq.NewErrf(
			"HOME %q in the child environment is not an absolute path, so the credential paths under it cannot be hidden", home)
	}
	homes := []string{home}
	if host := EnvLookup(in.HostEnv, "HOME"); filepath.IsAbs(host) {
		homes = append(homes, host)
	}
	if filepath.IsAbs(in.AccountHome) {
		homes = append(homes, in.AccountHome)
	}
	return uniquePaths(homes), nil
}

// CredentialLocations resolves the shared table: every home-relative entry
// under every home, then every relocation variable from the child and host
// environments, then the copies beside each ([Inputs.NamedLocations]).
// spellings retains as-written paths for Seatbelt; Linux mounts use only
// resolved destinations.
func (in Inputs) CredentialLocations(root string, spellings bool) ([]string, error) {
	return in.ReviewLocations("", root, spellings)
}

// ReviewLocations is [Inputs.CredentialLocations] for the review launch of the
// catalog row reviewer, whose own login files stay readable.
func (in Inputs) ReviewLocations(reviewer, root string, spellings bool) ([]string, error) {
	written, resolved, err := in.NamedLocations(reviewer, root)
	if err != nil {
		return nil, err
	}
	if spellings {
		return uniquePaths(append(written, resolved...)), nil
	}
	return resolved, nil
}

// NamedLocations is what every sandbox hides for the catalog row reviewer, ""
// for none: the table and the copies a token refresh or a backup left beside
// its entries, links included. written are the paths as they are named, which a
// policy is planned from and checked against again, and resolved where each
// leads now, which is what gets mounted over or denied. A root inside one of
// them refuses, since hiding it would hide the code under review and allowing
// the root would expose the credential.
func (in Inputs) NamedLocations(reviewer, root string) (written, resolved []string, err error) {
	homes, err := in.Homes()
	if err != nil {
		return nil, nil, err
	}
	table, targets, err := in.tableLocations(reviewer, homes)
	if err != nil {
		return nil, nil, err
	}
	all := uniquePaths(append(slices.Clone(table), targets...))
	if location, ok := Enclosing(all, root); ok {
		return nil, nil, jq.NewErrf(
			"the reviewed root %s is inside the credential path %s; refusing to expose or hide it", root, location)
	}
	copies, led, err := copiesBeside(all)
	if err != nil {
		return nil, nil, err
	}
	if location, ok := Enclosing(slices.Concat(copies, led), root); ok {
		return nil, nil, jq.NewErrf("the reviewed root %s is inside %s, which is named after a credential path and "+
			"hidden as a copy of it; move the checkout, or rename that directory", root, location)
	}
	written = uniquePaths(slices.Concat(table, copies))
	resolved = uniquePaths(slices.Concat(targets, led))
	// A link beside a credential could name a whole home.
	return written, resolved, coversAHome(resolved, homes)
}

// tableLocations is the table's entries as written and where each leads.
func (in Inputs) tableLocations(reviewer string, homes []string) (written, resolved []string, err error) {
	// Every home is checked before the filesystem is touched for it, so an
	// unrepresentable one refuses typed, on every OS, before any Lstat.
	if err := allRepresentable(homes); err != nil {
		return nil, nil, err
	}
	paths, vars := credentialTable(reviewer)
	written = homeCredentials(homes, paths)
	for _, env := range [][]string{in.ChildEnv, in.HostEnv} {
		moved, err := envLocations(env, homes, vars)
		if err != nil {
			return nil, nil, err
		}
		written = append(written, moved...)
	}
	resolved, err = ResolvePaths(written, false)
	return uniquePaths(written), resolved, err
}

// copiesBeside is the copies beside paths and where each leads. A link to a
// device holds no copy, and denying /dev/null would break every command.
func copiesBeside(paths []string) (written, resolved []string, err error) {
	copies, err := PrefixSiblings(paths)
	if err != nil {
		return nil, nil, err
	}
	for _, path := range copies {
		target, err := ResolvePath(path)
		if err != nil {
			return nil, nil, err
		}
		if info, err := os.Stat(target); err == nil && info.Mode()&fs.ModeDevice != 0 {
			continue
		}
		written, resolved = append(written, path), append(resolved, target)
	}
	return written, uniquePaths(resolved), nil
}

// envLocations is the credential stores one environment's relocation
// variables move, opencode's database directories among them.
func envLocations(env, homes []string, vars []credentialVar) ([]string, error) {
	var locations []string
	for _, v := range vars {
		moved, err := v.locations(env)
		if err != nil {
			return nil, err
		}
		locations = append(locations, moved...)
	}
	data, err := ResolvedOpenCodeDataDirs(env, homes)
	if err != nil {
		return nil, err
	}
	dirs, err := OpenCodeDBDirs(env, homes)
	return slices.Concat(locations, data, dirs), err
}

// locations is what the variable moves, as written and as resolved: the paths
// it names, or the directories holding the database it names.
func (v credentialVar) locations(env []string) ([]string, error) {
	if v.database {
		return dbDirs(v.name, v.paths(env))
	}
	var locations []string
	for _, raw := range v.paths(env) {
		resolved, err := ResolvePath(raw)
		if err != nil {
			return nil, jq.NewErrf("%s cannot be resolved: %v", v.name, err)
		}
		locations = append(locations, raw, resolved)
	}
	return locations, nil
}

// ResolvedOpenCodeDataDirs is every opencode data directory as written and
// where the kernel lands for it (ResolvePath): a data directory that is a
// link — dangling included, which no mount or realpath spelling would follow
// — is hidden at its target.
func ResolvedOpenCodeDataDirs(env, homes []string) ([]string, error) {
	raw := OpenCodeDataDirs(env, homes)
	out := slices.Clone(raw)
	for _, dir := range raw {
		resolved, err := ResolvePath(dir)
		if err != nil {
			return nil, jq.NewErrf("XDG_DATA_HOME or home data location cannot be resolved: %v", err)
		}
		out = append(out, resolved)
	}
	return out, nil
}

// OpenCodeDBDirs is the directory OPENCODE_DB puts opencode's database in,
// with its journal and log beside it: an absolute value's own directory, a
// relative one resolved against every opencode data directory, as opencode
// resolves it, and for a value that is a link the target's directory too;
// ":memory:" names no file.
func OpenCodeDBDirs(env, homes []string) ([]string, error) {
	value := EnvLookup(env, envOpenCodeDB)
	switch {
	case value == memoryDB:
		return nil, nil
	case filepath.IsAbs(value):
		return dbDirs(envOpenCodeDB, []string{value})
	case value == "":
		value = defaultOpenCodeDB
	}
	dirs := OpenCodeDataDirs(env, homes)
	paths := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		paths = append(paths, rawAppend(dir, value))
	}
	return dbDirs(envOpenCodeDB, paths)
}

// defaultOpenCodeDB is the database opencode opens with OPENCODE_DB unset
// (a release-channel build names its own beside it).
const defaultOpenCodeDB = "opencode.db"

// OpenCodeDataDirs is opencode's data directory under every data root the
// environment and homes name: $XDG_DATA_HOME/opencode when absolute, and
// <home>/.local/share/opencode.
func OpenCodeDataDirs(env, homes []string) []string {
	var dirs []string
	if data := EnvLookup(env, xdgDataHome); filepath.IsAbs(data) {
		dirs = append(dirs, rawAppend(data, openCodeDir))
	}
	for _, home := range homes {
		dirs = append(dirs, rawAppend(home, filepath.FromSlash(".local/share/opencode")))
	}
	return dirs
}

// openCodeDir is opencode's directory under a data root.
const openCodeDir = "opencode"

// dbDirs is the directory of each database path as written and the one
// the database's file actually lives in (ResolveDBDir): SQLite resolves a
// link to the database and keeps its journal and log beside the target,
// in a directory the path's own does not cover.
func dbDirs(name string, paths []string) ([]string, error) {
	var dirs []string
	for _, path := range paths {
		resolved, err := ResolveDBDir(path)
		if err != nil {
			return nil, jq.NewErrf("%s cannot be resolved: %v", name, err)
		}
		dirs = append(dirs, rawDir(path), resolved)
	}
	return dirs, nil
}

// maxLinkHops bounds the links a database path is followed through, as the
// kernel bounds a path walk (ELOOP).
const maxLinkHops = 40

// ResolveDBDir is the directory a database path's file lives in, or will be
// created in (ResolvePath's directory).
func ResolveDBDir(path string) (string, error) {
	resolved, err := ResolvePath(path)
	return filepath.Dir(resolved), err
}

// ResolvePath is where the kernel lands for an absolute path, existing or
// not — the one resolver every caller of the credential layout uses. It is a
// realpath walk over a queue of components, keeping a prefix that is always
// a real, existing, link-free directory: "." is skipped, ".." moves to the
// prefix's parent (sound, the prefix being real), a link counts a hop
// (refusing past maxLinkHops) and puts its target's components at the front
// of the queue (an absolute target restarting from its root), a directory
// becomes the prefix, and a file ends the walk only as the last component —
// one mid-path refuses. A missing component ends it too: no link can exist
// below a missing entry, so any ".." in the remaining tail refuses.
// Its eventual target cannot be known before the missing directories exist.
// The result is the real prefix plus that tail, the path
// a file or directory created there will have.
func ResolvePath(path string) (string, error) {
	resolved, _, err := walk(path)
	return resolved, err
}

// walk is ResolvePath, also returning the walk, which records the directories
// whose entries decided where the path leads.
func walk(path string) (string, *realWalk, error) {
	if err := Representable(path); err != nil {
		return "", nil, err
	}
	if !filepath.IsAbs(path) {
		return "", nil, jq.NewErrf("the path %s is not absolute, so the review sandbox cannot resolve it", path)
	}
	w := &realWalk{path: path, prefix: pathRoot(path), queue: components(path)}
	for len(w.queue) > 0 {
		done, err := w.step()
		if err != nil || done {
			return w.result, w, err
		}
	}
	return w.prefix, w, nil
}

// realWalk is one ResolvePath walk: the real prefix, the components left,
// and the links followed.
type realWalk struct {
	path, prefix, result string
	queue                []string
	// looked is every directory a name was looked up in; holding the ones
	// where the path's own last name, or its first missing one, was.
	looked, holding []string
	hops            int
}

// step takes the queue's first component; true once the walk ends early
// (a missing tail, or a file as the last component) with w.result set.
func (w *realWalk) step() (bool, error) {
	comp := w.queue[0]
	w.queue = w.queue[1:]
	switch comp {
	case "", ".":
		return false, nil
	case "..":
		w.prefix = filepath.Dir(w.prefix)
		return false, nil
	}
	next := filepath.Join(w.prefix, comp)
	info, err := os.Lstat(next)
	w.looked = append(w.looked, w.prefix)
	if errors.Is(err, fs.ErrNotExist) || !slices.ContainsFunc(w.queue, isName) {
		w.holding = append(w.holding, w.prefix)
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		w.result, err = missingTail(w.path, w.prefix, append([]string{comp}, w.queue...))
		return true, err
	case err != nil:
		return true, jq.NewErrf("the path %s cannot be inspected at %s (%v); fix it or the directories above it",
			w.path, next, err)
	case info.Mode()&fs.ModeSymlink != 0:
		return false, w.follow(next)
	case info.IsDir():
		w.prefix = next
		return false, nil
	case len(w.queue) == 0:
		w.result = next
		return true, nil
	}
	return true, jq.NewErrf("the path %s runs through the file %s, which is not a directory; fix the path",
		w.path, next)
}

// isName reports a path component that names an entry.
func isName(comp string) bool { return comp != "" && comp != "." }

// follow puts a link's target at the front of the queue.
func (w *realWalk) follow(link string) error {
	if w.hops++; w.hops > maxLinkHops {
		return jq.NewErrf("the path %s runs through more than %d links, so the review sandbox cannot pin down "+
			"where it leads; point it at the real path directly", w.path, maxLinkHops)
	}
	target, err := os.Readlink(link)
	if err != nil {
		return jq.NewErrf("the link %s cannot be read (%v); remove it or point it at a real path", link, err)
	}
	if target == "" {
		return jq.NewErrf("the link %s has an empty target; point it at a real path", link)
	}
	if err := Representable(target); err != nil {
		return err
	}
	if filepath.IsAbs(target) {
		w.prefix = pathRoot(target)
	}
	w.queue = append(components(target), w.queue...)
	return nil
}

// A future directory could be replaced by a link before a later component
// appears, so reducing any ".." in a missing tail would guess its target.
func missingTail(path, prefix string, tail []string) (string, error) {
	if slices.Contains(tail, "..") {
		return "", jq.NewErrf("the path %s steps out of a directory that does not exist yet, "+
			"so the sandbox cannot know where it will land; fix the path", path)
	}
	return filepath.Join(append([]string{prefix}, tail...)...), nil
}

// pathRoot is an absolute path's root: its volume and separator.
func pathRoot(path string) string {
	return filepath.VolumeName(path) + string(filepath.Separator)
}

// components splits a path below its root, unreduced: ".." must be applied
// to the real prefix, never cleaned away lexically.
func components(path string) []string {
	return strings.Split(filepath.ToSlash(path[len(filepath.VolumeName(path)):]), "/")
}

// memoryDB is the OPENCODE_DB value that keeps the database in memory.
const memoryDB = ":memory:"

// ResolvePaths preserves optional spellings because Seatbelt must deny both
// the link's name and its target, even before the target exists.
func ResolvePaths(paths []string, spellings bool) ([]string, error) {
	var out []string
	if spellings {
		out = slices.Clone(paths)
	}
	for _, path := range paths {
		resolved, err := ResolvePath(path)
		if err != nil {
			return nil, err
		}
		out = append(out, resolved)
	}
	return uniquePaths(out), nil
}

// coversAHome refuses a credential location that is the filesystem root, a
// home, or an ancestor of one, under every spelling either resolves to:
// hiding it would hide every home below it (an OPENCODE_DB directly in HOME,
// an opencode data directory linked to HOME).
func coversAHome(locations, homes []string) error {
	resolvedHomes, err := ResolvePaths(homes, true)
	if err != nil {
		return err
	}
	for _, location := range locations {
		covers, err := coversOne(location, resolvedHomes)
		if err != nil {
			return err
		}
		if covers {
			return jq.NewErrf("the credential path %s is the filesystem root, a home, or above one; move what "+
				"it holds into a directory of its own (OPENCODE_DB=<dir>/opencode.db)", location)
		}
	}
	return nil
}

// coversOne reports whether one location, as written or resolved, is the
// filesystem root or at or above one of homes.
func coversOne(location string, homes []string) (bool, error) {
	if _, root := FilesystemRoot(location); root {
		return true, nil
	}
	spellings, err := ResolvePaths([]string{location}, true)
	return slices.ContainsFunc(spellings, func(spelled string) bool {
		return slices.ContainsFunc(homes, func(home string) bool { return Within(home, spelled) })
	}), err
}

// homeCredentials joins the home-relative table under every home.
func homeCredentials(homes, paths []string) []string {
	locations := make([]string, 0, len(homes)*len(paths))
	for _, home := range homes {
		for _, rel := range paths {
			locations = append(locations, rawAppend(home, rel))
		}
	}
	return locations
}

// Enclosing returns the first location that is path or one of its
// ancestors.
func Enclosing(locations []string, path string) (string, bool) {
	resolved, err := ResolvePath(path)
	if err != nil {
		resolved = path
	}
	for _, location := range locations {
		if Within(path, location) || (resolved != "" && Within(resolved, location)) {
			return location, true
		}
	}
	return "", false
}

// Within reports whether path is dir or below it, both cleaned.
func Within(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, strings.TrimSuffix(dir, string(filepath.Separator))+string(filepath.Separator))
}

// paths returns the absolute credential paths one environment's value of the
// variable names; an unset, empty, or relative value names nothing.
func (v credentialVar) paths(env []string) []string {
	value := EnvLookup(env, v.name)
	values := []string{value}
	if v.list {
		values = filepath.SplitList(value)
	}
	var paths []string
	for _, path := range values {
		if filepath.IsAbs(path) {
			paths = append(paths, rawAppend(path, v.suffix))
		}
	}
	return paths
}

// EnvLookup reads one name from an environment snapshot; the last entry
// wins, as it does for a spawned child.
func EnvLookup(env []string, name string) string {
	value := ""
	for _, kv := range env {
		if key, v, ok := strings.Cut(kv, envSeparator); ok && key == name {
			value = v
		}
	}
	return value
}

// Lexical cleaning would apply ".." before the kernel follows preceding links.
func rawAppend(base, tail string) string {
	if tail == "" {
		return base
	}
	return base + string(filepath.Separator) + tail
}

func rawDir(path string) string {
	cut := strings.LastIndexByte(filepath.ToSlash(path), '/')
	if cut <= len(filepath.VolumeName(path)) {
		return pathRoot(path)
	}
	return path[:cut]
}

func uniquePaths(paths []string) []string {
	seen := make(map[string]bool, len(paths))
	var out []string
	for _, path := range paths {
		if path != "" && !seen[path] {
			seen[path] = true
			out = append(out, path)
		}
	}
	return out
}

// CleanUnique cleans every path and drops empties and duplicates while
// keeping first-seen order.
func CleanUnique(paths []string) []string {
	seen := make(map[string]bool, len(paths))
	out := make([]string, 0, len(paths))
	for _, path := range paths {
		if path == "" {
			continue
		}
		path = filepath.Clean(path)
		if seen[path] {
			continue
		}
		seen[path] = true
		out = append(out, path)
	}
	return out
}

// AccountHome is the passwd-database home of the current uid, or empty when
// the lookup fails; HOME alone can point anywhere.
func AccountHome() string {
	u, err := user.Current()
	if err != nil {
		return ""
	}
	return u.HomeDir
}

// Home reads the home the child will see: the environment snapshot when it
// carries one, else the process home an inherited child environment
// resolves to. An explicit snapshot without HOME cannot be hidden.
func Home(env []string) (string, bool) {
	// os/exec keeps the last of duplicate entries, so the child's HOME is the
	// last one; hiding credentials under an earlier one would miss them.
	home, found := "", false
	for _, kv := range env {
		if name, value, ok := strings.Cut(kv, envSeparator); ok && name == "HOME" {
			home, found = value, true
		}
	}
	if found {
		return home, home != ""
	}
	if len(env) == 0 {
		home, err := os.UserHomeDir()
		return home, err == nil && home != ""
	}
	return "", false
}

// Mount is one path a bwrap wrapper replaces; Dir mounts an empty tmpfs, a
// file binds /dev/null read-only over it.
type Mount struct {
	Dest string
	Dir  bool
}

// Argv is the mount's bwrap arguments.
func (m Mount) Argv() []string {
	if m.Dir {
		return []string{Tmpfs, m.Dest}
	}
	return []string{ROBind, "/dev/null", m.Dest}
}

// CredentialMounts resolves the locations against the host, so a missing
// entry adds no mount, a file never gets a directory's tmpfs, and a link is
// mounted at the path it resolves to. Nothing inside a covered directory is
// mounted: that cover hides it, and a cover made first and then hidden is no
// longer there to turn read-only, which fails the launch.
func CredentialMounts(locations []string) []Mount {
	mounts := make([]Mount, 0, len(locations))
	seen := map[string]bool{}
	for _, location := range locations {
		mount, ok := credentialMount(location)
		if ok && !seen[mount.Dest] {
			seen[mount.Dest] = true
			mounts = append(mounts, mount)
		}
	}
	return outermost(mounts)
}

// outermost leaves out each mount inside a directory another one covers.
func outermost(mounts []Mount) []Mount {
	var covered []string
	for _, mount := range mounts {
		if mount.Dir {
			covered = append(covered, mount.Dest)
		}
	}
	return slices.DeleteFunc(mounts, func(m Mount) bool {
		return slices.ContainsFunc(covered, func(dir string) bool { return dir != m.Dest && Within(m.Dest, dir) })
	})
}

// CredentialLocations has already resolved every destination. A missing target
// gets no mount: the [View] it can appear in never holds it.
func credentialMount(dest string) (Mount, bool) {
	dest, err := ResolvePath(dest)
	if err != nil {
		return Mount{}, false
	}
	info, err := os.Stat(dest)
	if err != nil {
		return Mount{}, false
	}
	return Mount{Dest: dest, Dir: info.IsDir()}, true
}

// FilesystemRoot reports the spelling under which path is, or resolves to,
// the filesystem root: a root that is a symlink to `/` would otherwise make
// the whole host writable once the mechanism resolves it.
func FilesystemRoot(path string) (string, bool) {
	spellings := []string{path}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		spellings = append(spellings, resolved)
	}
	for _, p := range spellings {
		if filepath.Dir(p) == p {
			return p, true
		}
	}
	return "", false
}

// ExpandRealpaths cleans every path, adds its resolved realpath, and
// removes duplicates while keeping first-seen order. Seatbelt matches the
// resolved vnode path, so the /var -> /private/var spelling of a temp root
// needs both forms. A path that does not exist yet (a git directory a `.git`
// file names, a credential file not created) resolves through its deepest
// existing ancestor, so a rule still matches the spelling the kernel will
// see when the command tries to create it. A path that is itself a symlink
// also gets its own node's spelling (its resolved parent plus its name), not
// only its target's: Seatbelt checks an unlink or rename against the link's
// canonical path, so without it the link could be replaced.
func ExpandRealpaths(paths []string) []string {
	expanded := make([]string, 0, len(paths))
	for _, path := range paths {
		if path == "" {
			continue
		}
		expanded = append(expanded, path)
		if resolved, ok := Realpath(path); ok {
			expanded = append(expanded, resolved)
		}
		if parent, ok := Realpath(filepath.Dir(path)); ok {
			expanded = append(expanded, filepath.Join(parent, filepath.Base(path)))
		}
	}
	return CleanUnique(expanded)
}

// Realpath resolves path, or the deepest existing ancestor of it with the
// missing tail appended.
func Realpath(path string) (string, bool) {
	tail := ""
	for current := filepath.Clean(path); ; current = filepath.Dir(current) {
		if resolved, err := filepath.EvalSymlinks(current); err == nil {
			return filepath.Join(resolved, tail), true
		}
		if filepath.Dir(current) == current {
			return "", false
		}
		tail = filepath.Join(filepath.Base(current), tail)
	}
}

// SeatbeltLiteral quotes one path for a Seatbelt profile. Backslashes and
// quotes are escaped; a control character (including a newline) or invalid
// UTF-8 refuses, because the profile must never be built from a path it
// cannot represent.
func SeatbeltLiteral(path string) (string, error) {
	if err := Representable(path); err != nil {
		return "", err
	}
	quoted := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(path)
	return `"` + quoted + `"`, nil
}

// allRepresentable is Representable over every path.
func allRepresentable(paths []string) error {
	for _, path := range paths {
		if err := Representable(path); err != nil {
			return err
		}
	}
	return nil
}

// Representable refuses a path no sandbox policy can name: invalid UTF-8,
// or a control character (a newline included), which a Seatbelt profile
// cannot spell and which no review needs. Every path is checked before the
// filesystem is touched for it, so this refusal, not an operating system's
// error at the path, is what the operator reads.
func Representable(path string) error {
	if !utf8.ValidString(path) {
		return jq.NewErrf("the sandbox path %q is not valid UTF-8, which the Seatbelt profile cannot represent", path)
	}
	if strings.ContainsFunc(path, func(r rune) bool {
		return r < seatbeltFirstPrintable || r == seatbeltDelete
	}) {
		return jq.NewErrf("the sandbox path %q contains a control character the Seatbelt profile cannot represent",
			path)
	}
	return nil
}

// SeatbeltRegexQuote escapes every regex metacharacter in a path so a
// Seatbelt regex matches only that path.
func SeatbeltRegexQuote(path string) string {
	var b strings.Builder
	for _, r := range path {
		if strings.ContainsRune(`\.^$|()[]{}*+?`, r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// SeatbeltRegex renders one rule on the regex `^<quoted path><tail>`.
func SeatbeltRegex(b *strings.Builder, rule, path, tail string) error {
	literal, err := SeatbeltLiteral("^" + SeatbeltRegexQuote(path) + tail)
	if err != nil {
		return err
	}
	fmt.Fprintf(b, "(%s (regex %s))", rule, literal)
	return nil
}

// PrefixDenials denies each path and every name that starts with it, whether
// or not it exists yet: a token refresh writes the new login beside the old.
// Each is spelled as Seatbelt matches it too ([ExpandRealpaths]).
func PrefixDenials(b *strings.Builder, paths []string) error {
	for _, path := range ExpandRealpaths(paths) {
		if err := SeatbeltRegex(b, "deny file-read* file-write*", path, "[^/]*(/|$)"); err != nil {
			return err
		}
	}
	return nil
}

// PrefixSiblings is every file, directory and link beside one of paths whose
// name starts with its name, the mounts' form of [PrefixDenials] for what
// exists now. A directory that cannot be listed is an error unless it is not
// there: what is in it cannot be hidden.
func PrefixSiblings(paths []string) ([]string, error) {
	var out []string
	listed := map[string][]os.DirEntry{}
	for _, path := range paths {
		dir, name := filepath.Split(path)
		entries, seen := listed[dir]
		if !seen {
			var err error
			entries, err = os.ReadDir(dir)
			if err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
				return nil, jq.NewErrf("%s cannot be listed (%v), so copies of %s beside it cannot be hidden", dir, err, name)
			}
			listed[dir] = entries
		}
		out = appendNamedAfter(out, dir, name, entries)
	}
	return uniquePaths(out), nil
}

// appendNamedAfter adds the files, directories and links of dir whose name
// starts with name and is longer. dir ends in a separator and is not cleaned:
// a ".." in it applies after the links before it.
func appendNamedAfter(out []string, dir, name string, entries []os.DirEntry) []string {
	for _, e := range entries {
		shows := e.Type().IsRegular() || e.IsDir() || e.Type()&fs.ModeSymlink != 0
		if e.Name() != name && strings.HasPrefix(e.Name(), name) && shows {
			out = append(out, dir+e.Name())
		}
	}
	return out
}

// ReadRules renders one read-only allow per path; a blanket write denial
// before it still covers the path.
func ReadRules(b *strings.Builder, paths []string) error {
	return subpathRules(b, "(allow file-read* (subpath %s))", paths)
}

// ReadDenials renders one read denial per path, leaving writes to the rules
// before it.
func ReadDenials(b *strings.Builder, paths []string) error {
	return subpathRules(b, "(deny file-read* (subpath %s))", paths)
}

// WriteDenials renders one write denial per path, leaving reads to the rules
// before it.
func WriteDenials(b *strings.Builder, paths []string) error {
	return subpathRules(b, "(deny file-write* (subpath %s))", paths)
}

// WriteRules renders one read-and-write subpath rule per path with the given
// action, allow or deny.
func WriteRules(b *strings.Builder, action string, paths []string) error {
	return subpathRules(b, "("+action+" file-read* file-write* (subpath %s))", paths)
}

// subpathRules renders format once per path, refusing a path whose control
// characters have no safe Seatbelt literal.
func subpathRules(b *strings.Builder, format string, paths []string) error {
	for _, path := range paths {
		literal, err := SeatbeltLiteral(path)
		if err != nil {
			return err
		}
		fmt.Fprintf(b, format, literal)
	}
	return nil
}

// AncestorMetadata renders one rule allowing metadata reads (stat, never a
// listing or a file's contents) of every proper ancestor of the allowed
// paths, matched literally.
func AncestorMetadata(b *strings.Builder, paths []string) error {
	ancestors := Ancestors(paths)
	if len(ancestors) == 0 {
		return nil
	}
	b.WriteString("(allow file-read-metadata")
	for _, dir := range ancestors {
		literal, err := SeatbeltLiteral(dir)
		if err != nil {
			return err
		}
		b.WriteString(" (literal " + literal + ")")
	}
	b.WriteString(")")
	return nil
}

// Ancestors lists every proper ancestor of the paths, nearest first, without
// duplicates.
func Ancestors(paths []string) []string {
	var ancestors []string
	for _, path := range paths {
		for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
			ancestors = append(ancestors, dir)
			if filepath.Dir(dir) == dir {
				break
			}
		}
	}
	return CleanUnique(ancestors)
}

// PrivateEnv is the child-environment override that keeps scratch and
// caches inside the one writable private tree.
func PrivateEnv(private string) []string {
	return []string{
		"TMPDIR=" + private, "TMP=" + private, "TEMP=" + private, "GOTMPDIR=" + private,
		"GOCACHE=" + filepath.Join(private, GoCacheDir),
		"XDG_CACHE_HOME=" + filepath.Join(private, CacheDir),
	}
}

// OverrideEnv applies env overrides to a base snapshot, replacing the base
// value for each overridden name and keeping every other entry.
func OverrideEnv(base, overrides []string) []string {
	if len(overrides) == 0 {
		return base
	}
	overridden := make(map[string]bool, len(overrides))
	for _, kv := range overrides {
		name, _, _ := strings.Cut(kv, envSeparator)
		overridden[name] = true
	}
	env := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		if name, _, ok := strings.Cut(kv, envSeparator); ok && overridden[name] {
			continue
		}
		env = append(env, kv)
	}
	return append(env, overrides...)
}

// MakePrivateDir creates a private scratch tree under base (the system temp
// directory when empty) with its cache directory inside.
func MakePrivateDir(base string) (string, error) {
	private, err := storepath.MkdirTemp(base, PrivateDirPrefix)
	if err != nil {
		return "", jq.Sealed("create the private temporary directory", err)
	}
	if err := storepath.Mkdir(filepath.Join(private, CacheDir), PrivateDirMode); err != nil {
		return "", jq.Sealed("create the private cache directory", errors.Join(err, RemovePrivateDir(private)))
	}
	return private, nil
}

// RemovePrivateDir restores owner access to every directory in the private
// tree, then removes it, so a child that ran `chmod 0` on its own scratch
// cannot strand the tree. Symlinks are never followed: the walk reports them
// as non-directories, and only directories are re-permissioned.
func RemovePrivateDir(private string) error {
	var restoreErrs []error
	walkErr := filepath.WalkDir(private, func(path string, d fs.DirEntry, err error) error {
		restoreErrs = append(restoreErrs, restoreOwnerDir(path, d, err))
		return nil
	})
	if err := storepath.RemoveAll(private); err != nil {
		return jq.Sealed("remove "+private, errors.Join(append([]error{err, walkErr}, restoreErrs...)...))
	}
	return nil
}

// restoreOwnerDir gives one walked directory back its owner access; a walk
// error or a non-directory (a symlink included) is left as found.
func restoreOwnerDir(path string, d fs.DirEntry, walkErr error) error {
	if walkErr != nil {
		return walkErr
	}
	if !d.IsDir() {
		return nil
	}
	return os.Chmod(path, PrivateDirMode) //nolint:wrapcheck // joined and sealed by RemovePrivateDir
}
