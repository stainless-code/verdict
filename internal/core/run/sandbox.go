package run

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/contenttree"
	"github.com/stainless-code/verdict/internal/core"
	verifycore "github.com/stainless-code/verdict/internal/core/verify"
	"github.com/stainless-code/verdict/internal/egress"
	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/hostsandbox/sandboxmsg"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/secretfiles"
	"github.com/stainless-code/verdict/internal/storepath"
)

const codeReviewSandboxUnavailable = "review-sandbox-unavailable"

const flagAllowUnsandboxed = "--allow-unsandboxed-review"

const (
	postureSandboxed     = "sandboxed"
	postureSelfSandboxed = "self-sandboxed"
	postureUnsandboxed   = "unsandboxed"
	postureUnavailable   = "unavailable"
)

const mechanismNone = "none"

const (
	placeholderSnapshot = "{snapshot}"
	placeholderAnswer   = "{answer}"
)

const reviewProbeCap = 4 << 10

// A profile that compiles can still deny bash its private TMPDIR.
const reviewProbeScript = `p=$(mktemp "$TMPDIR/verdict-probe.XXXXXX") && printf ok > "$p" && test -s "$p" && rm -f "$p"`

const seatbeltReviewHeader = `(version 1)(allow default)` + hostsandbox.SeatbeltServiceDenials +
	`(deny file-write* (subpath "/"))` +
	`(deny user-preference-write)` +
	`(deny mach-lookup)` + seatbeltMachAllow +
	`(deny network-outbound (remote unix-socket))` +
	`(allow network-outbound (remote unix-socket (path-literal "/private/var/run/mDNSResponder")))` +
	`(allow network-outbound (remote unix-socket (path-literal "/private/var/run/syslog")))`

//   - opendirectoryd.libinfo answers user and group lookups (verify's
//     allowlist; lookup-only, record writes use another service);
//   - trustd.agent evaluates certificate trust for Security.framework TLS
//     clients (Go's, among them): without it every handshake fails;
//   - SystemConfiguration's configd and DNSConfiguration hand out the system
//     proxy and resolver settings HTTP clients and libresolv read, so a
//     proxied network still reaches the model API.
const seatbeltMachAllow = `(allow mach-lookup` +
	` (global-name "com.apple.system.opendirectoryd.libinfo")` +
	` (global-name "com.apple.trustd.agent")` +
	` (global-name "com.apple.SystemConfiguration.configd")` +
	` (global-name "com.apple.SystemConfiguration.DNSConfiguration"))`

const seatbeltKeychainAllow = `(allow mach-lookup (global-name "com.apple.SecurityServer")` +
	` (global-name "com.apple.securityd.xpc"))`

// Seatbelt's `remote ip` accepts only `*` or `localhost` as a host, and
// `localhost` names the loopback addresses a name resolves to (`127.0.0.1`
// and `::1`), not all of 127.0.0.0/8: a service on a loopback alias
// (`127.0.0.2`) stays reachable.
const seatbeltLoopbackDenial = `(deny network-outbound (remote ip "localhost:*"))`

func seatbeltLoopbackRules(box *reviewBox) string {
	allows := make([]string, 0, len(box.loopbackPorts)+1)
	for _, port := range box.loopbackPorts {
		allows = append(allows, `(allow network-outbound (remote ip "localhost:`+strconv.Itoa(port)+`"))`)
	}
	return seatbeltLoopbackDenial + strings.Join(allows, "") + serverRules(box.serverPort)
}

// A TLS client that loads its roots from the keychain (codex's) fails
// without the keychain brokers.
const systemCABundle = "/etc/ssl/cert.pem"

var seatbeltTempRoots = []string{"/tmp", "/private/tmp", "/var/tmp", "/private/var/tmp"}

var bwrapHiddenRoots = []string{"/tmp", "/var/tmp", "/run", "/var/run"}

var bwrapOwnSpaces = []string{"/dev", "/proc"}

const placeholderView = "{host-view}"

var bwrapReviewTail = []string{"--new-session", "--die-with-parent", "--"}

var socketEnv = []string{
	"SSH_AUTH_SOCK", "DBUS_SESSION_BUS_ADDRESS", "GPG_AGENT_INFO", "TMUX", "NVIM", "XDG_RUNTIME_DIR",
	"DISPLAY", "WAYLAND_DISPLAY", "XAUTHORITY",
}

var keychainState = filepath.Join("Library", "Keychains")

type reviewBox struct {
	projects *statePath
	project  *agentcatalog.ProjectState
	table    func() ([]string, error)
	secrets  *checkoutSecrets
	// notes are what one launch's policy could not hide.
	notes           []string
	mechanism       string
	runner          string
	posture         string
	home            string
	credentials     []string
	state           []statePath
	readOnly        []statePath
	dirs            []statePath
	loopbackPorts   []int
	egressHosts     []string
	egressEnv       []string
	upstreamEnv     []string
	relayBinary     string
	control         *os.File
	tries           *hostsandbox.Tries
	shellFileLogins []statePath
	written         []string
	homes           []string
	// answers are the only directories of its snapshot a launch may write.
	// Empty leaves it the whole snapshot.
	answers       []string
	abridged      bool
	operator      bool
	shellKeychain bool
	// treeOpen is a launch that has its own tools back (--allow-shell), and
	// writes the snapshot as its commands need.
	treeOpen   bool
	rules      hostsandbox.Rules
	serverPort int
}

type statePath struct {
	path      string
	base      string
	prefix    bool
	relocated bool
}

func (b *reviewBox) sandboxed() bool {
	return b != nil && b.posture == postureSandboxed
}

func (b *reviewBox) keychain() bool {
	return !b.operator && b.home != "" && slices.ContainsFunc(b.state, func(s statePath) bool {
		return !s.prefix && s.path == filepath.Join(b.home, keychainState)
	})
}

func (b *reviewBox) data(render bool) *core.RunSandbox {
	if b == nil {
		return nil
	}
	out := &core.RunSandbox{Mechanism: mechanismNone, Posture: b.posture}
	if b.mechanism == "" {
		return out
	}
	out.Mechanism = b.mechanism
	if render {
		shown := *b
		shown.abridged = true
		if !shown.treeOpen {
			shown.answers = []string{
				filepath.Join(placeholderSnapshot, placeholderAnswer), filepath.Join(placeholderSnapshot, privateTmp),
			}
		}
		if wrapper, err := shown.prefix([]string{placeholderSnapshot}, "", false); err == nil {
			out.Wrapper = wrapper
		}
	}
	return out
}

func (b *reviewBox) annotate(resp *core.RunResponse, render bool) {
	if resp != nil && resp.Data != nil {
		resp.Data.Sandbox = b.data(render)
	}
}

func (st *state) settleBox(ctx context.Context, def *agentcatalog.Launch) *core.RefusalError {
	if !core.StartsHostProcesses(st.commander()) {
		return nil
	}
	owned := decidesPermissions(def, st.req.PassThrough, def.ReviewOwnedFlags...)
	if st.bareBox(def, owned) {
		return nil
	}
	if mechanism, _, _ := st.reviewMechanism(); mechanism == hostsandbox.BwrapTool && len(def.EgressHosts) == 0 {
		return st.noEgress(def)
	}
	box, why, err := st.buildBox(ctx, def)
	switch {
	case ctx.Err() != nil:
		return st.refuse(codeCanceled, msgCanceled)
	case err != nil:
		return st.policyRefused(err)
	case why != "":
		return st.noBox(def, owned, why, box == nil)
	}
	st.box = box
	st.warnUnixSockets(def)
	st.warnStateless(def)
	st.warnSandboxLogin(def)
	st.warnNested(def)
	st.warnProcessEnvironments(def)
	return nil
}

// policyRefused is about a sandbox that this machine has. What stops it can
// come from the change under review, so nothing here offers to go without.
func (st *state) policyRefused(err error) *core.RefusalError {
	text := err.Error()
	if !strings.Contains(text, nothingRan) {
		text += " — " + nothingRan
	}
	ref := st.refuse(codeReviewSandboxUnavailable, "review sandbox policy refused: "+text)
	_, ref.SecretsUnhidden = errors.AsType[*secretfiles.UnhiddenError](err)
	if churned, ok := errors.AsType[*hostsandbox.ChurnError](err); ok && churned.Unhidden() {
		ref.SecretsUnhidden = true
	}
	return ref
}

const nothingRan = "nothing ran"

func (st *state) noEgress(def *agentcatalog.Launch) *core.RefusalError {
	if st.req.Print {
		st.box = &reviewBox{posture: postureUnavailable}
		return nil
	}
	remedy := "review with " + egressVerified()
	if def.Source == agentSourcePrefs {
		remedy = "once its client honors HTTPS_PROXY, name its provider hosts under agents." + def.Name +
			".egress_hosts in your prefs"
	}
	ref := st.refuse(codeReviewSandboxUnavailable, fmt.Sprintf("review sandbox unavailable: on Linux a review runs "+
		"in its own network, and %s is not verified to reach its model through verdict's proxy there; %s%s",
		def.Name, remedy, st.optOutRemedy()))
	ref.SandboxMissing = true
	return ref
}

func egressVerified() string {
	return agentsWith(func(def *agentcatalog.Launch) bool { return len(def.EgressHosts) > 0 })
}

func agentsWith(what func(*agentcatalog.Launch) bool) string {
	var names []string
	for _, agent := range agentcatalog.All() {
		if agent.Launch != nil && what(agent.Launch) {
			names = append(names, agent.Name)
		}
	}
	return strings.Join(names, ", ")
}

func (st *state) warnSandboxLogin(def *agentcatalog.Launch) {
	if def.KeyEnv != "" && hostsandbox.EnvLookup(st.childEnv(), def.KeyEnv) == "" &&
		slices.ContainsFunc(st.box.shellFileLogins, func(s statePath) bool {
			info, err := os.Lstat(s.path)
			return err == nil && info.Mode().IsRegular()
		}) {
		st.boxWarn(core.Msgf("the review sandbox hides the saved file login under %s. "+
			"%s can't sign in for this review unless %s is set%s", flagAllowShell, def.Name, def.KeyEnv, st.optOutRemedy()))
		return
	}
	st.warnKeychainLogin(def)
}

// Seatbelt cannot stop one process reading another's environment.
func (st *state) warnProcessEnvironments(def *agentcatalog.Launch) {
	if st.box.mechanism != hostsandbox.SandboxExecTool {
		return
	}
	names := verifycore.ExposedSecretNames(st.req.Environ, def.KeyEnv, def.KeychainLoginEnv)
	if names == "" {
		return
	}
	st.boxWarn(core.Msgf("sandbox-exec cannot hide other processes' environments from %s (macOS kern.procargs2), "+
		"and verdict's own environment carries %s — a prompt-injected diff that gets it to run code could send "+
		"out what any of your processes holds: unset them before reviewing a hostile PR, or review in a Linux VM "+
		"(%s)", def.Name, names, core.ProcessEnvironmentsURL))
}

func (st *state) warnUnixSockets(def *agentcatalog.Launch) {
	if st.box.rules.UnixSockets {
		st.boxWarn(core.Msgf("sandbox.review_unix_sockets is set: %s can connect to any unix socket in its view, "+
			"a container daemon's or a key agent's among them; remove the setting to close them", def.Name))
	}
}

func (st *state) warnKeychainLogin(def *agentcatalog.Launch) {
	env := def.KeychainLoginEnv
	if env == "" || st.box.mechanism != hostsandbox.SandboxExecTool || st.box.keychain() ||
		env == def.KeyEnv && hostsandbox.EnvLookup(st.childEnv(), env) != "" {
		return
	}
	shell := def.Name + " keeps a shell in every review"
	if st.box.shellKeychain {
		shell = flagAllowShell + " gives " + def.Name + " a shell"
	}
	fix := "set " + env + " for its review launches"
	if env != def.KeyEnv {
		fix = "set " + env + " and configure " + def.Name + " to sign in with it rather than your saved account"
	}
	st.boxWarn(core.Msgf("%s's saved macOS sign-in is in your login keychain, which verdict's review sandbox keeps "+
		"closed to it: %s, and with the keychain open a prompt-injected diff could read every token stored "+
		"there (gh's among them) into review text; %s%s",
		def.Name, shell, core.Trusted(fix), st.optOutRemedy()))
}

const flagAllowShell = "--allow-shell"

func (b *reviewBox) dropKeychain() {
	if !b.keychain() {
		return
	}
	keychain := filepath.Join(b.home, keychainState)
	b.state = slices.DeleteFunc(b.state, func(s statePath) bool { return !s.prefix && s.path == keychain })
	b.shellKeychain = true
}

func (b *reviewBox) dropFileLogins() {
	if b.operator {
		return
	}
	b.state = slices.DeleteFunc(b.state, func(s statePath) bool {
		if !slices.Contains(b.credentials, s.path) {
			return false
		}
		b.shellFileLogins = append(b.shellFileLogins, s)
		return true
	})
}

const valueFullAccess = "danger-full-access"

// A row's own OS sandbox fails nested inside verdict's, and its commands
// with it.
func (st *state) warnNested(def *agentcatalog.Launch) {
	if slices.ContainsFunc(st.req.PassThrough, func(a string) bool { return strings.Contains(a, valueFullAccess) }) {
		return
	}
	switch {
	case def.Confinement == agentcatalog.OwnSandbox && st.box.mechanism == hostsandbox.SandboxExecTool:
		st.boxWarn(core.Msgf("%s runs inside verdict's review sandbox because your `--` arguments decide its "+
			"permissions, and its own macOS sandbox fails nested in it: pass `--sandbox %s` after `--` so verdict's "+
			"sandbox alone confines it", def.Name, valueFullAccess))
	case len(def.BoxedArgs) > 0 && st.box.mechanism == hostsandbox.BwrapTool &&
		decidesPermissions(def, st.req.PassThrough, def.ReviewOwnedFlags...):
		st.boxWarn(core.Msgf("%s runs inside verdict's review sandbox, and its own fails nested in it: if your `--` "+
			"arguments turn it back on, its commands fail — drop them, or pass `--sandbox %s` after `--`",
			def.Name, valueFullAccess))
	}
}

func (st *state) optOutRemedy() string {
	if !st.req.UnsandboxedOptOut {
		return ""
	}
	return "; pass " + flagAllowUnsandboxed + " to review without the sandbox"
}

func (st *state) bareBox(def *agentcatalog.Launch, owned bool) bool {
	switch {
	case def.Confinement == agentcatalog.OwnSandbox && len(def.SnapshotWriteArgs) > 0 && !owned:
		st.box = &reviewBox{posture: postureSelfSandboxed}
		st.warnOwnSandbox(def)
		return true
	case st.req.AllowUnsandboxedReview:
		st.box = &reviewBox{posture: postureUnsandboxed}
		st.boxWarn(core.Msgf("%s: %s reviews without verdict's OS sandbox — a prompt-injected diff can make it "+
			"write anywhere you can, so also run commands, and read your credentials (~/.ssh, ~/.aws, gh tokens) "+
			"into review text verdict may post", flagAllowUnsandboxed, def.Name))
		return true
	}
	return false
}

func (st *state) warnOwnSandbox(def *agentcatalog.Launch) {
	args := strings.Join(def.SnapshotWriteArgs, " ")
	if runtime.GOOS == goosLinux {
		st.boxWarn(core.Msgf("%s: %s runs in its own sandbox (%s), not verdict's review sandbox: it confines its "+
			"own writes to the review snapshot, but its commands can read your credential files (~/.ssh, ~/.aws, "+
			"gh tokens) and your kernel keyrings into review text verdict may post",
			flagAllowUnsandboxed, def.Name, args))
		return
	}
	st.boxWarn(core.Msgf("%s runs in its own sandbox (%s), not verdict's review sandbox (a nested macOS sandbox "+
		"fails): it confines its own writes to the review snapshot, but nothing hides your credential files "+
		"(~/.ssh, ~/.aws, gh tokens) from its reads", def.Name, args))
}

func (st *state) noBox(def *agentcatalog.Launch, owned bool, why string, missing bool) *core.RefusalError {
	if st.req.Print {
		st.box = &reviewBox{posture: postureUnavailable}
		return nil
	}
	reason := ""
	if owned {
		reason = ": your `--` arguments decide its permissions"
	}
	remedy := sandboxRemedy(runtime.GOOS)
	if missing && st.req.UnsandboxedOptOut {
		remedy += ", or pass " + flagAllowUnsandboxed + " " + optOutEffect(def, owned)
	}
	ref := st.refuse(codeReviewSandboxUnavailable, fmt.Sprintf("review sandbox unavailable: %s — %s does not "+
		"review unsandboxed%s; %s", why, def.Name, reason, remedy))
	ref.SandboxMissing = missing
	return ref
}

func sandboxRemedy(goos string) string {
	switch goos {
	case goosLinux:
		return "install bubblewrap and let it create user and network namespaces (verdict doctor names the command)"
	case "darwin":
		return "fix the Seatbelt failure above: check that " + hostsandbox.SandboxExecPath +
			" exists and runs, and that verdict is not already inside another sandbox"
	}
	return "no review sandbox exists on " + goos + "; review on macOS or Linux"
}

func optOutEffect(def *agentcatalog.Launch, owned bool) string {
	if len(def.BoxedArgs) > 0 && !owned && runtime.GOOS == goosLinux {
		return "to review in its own sandbox instead (its commands can then read your credentials)"
	}
	return "to review without the sandbox (a prompt-injected diff could then write anywhere you can, so also run " +
		"commands, and read your credentials)"
}

func (st *state) boxWarn(msg string) {
	if !st.req.Print {
		st.warn(msg)
	}
}

func (st *state) warnStateless(def *agentcatalog.Launch) {
	if len(def.StateWritable) > 0 || len(def.StateReadOnly) > 0 || len(def.StateEphemeral) > 0 ||
		def.ProjectState != nil {
		return
	}
	remedy := "it cannot run sandboxed"
	switch {
	case def.Source == agentSourcePrefs:
		remedy = "declare them as agents." + def.Name + ".state_locations in your prefs"
	case st.req.UnsandboxedOptOut:
		remedy = "pass " + flagAllowUnsandboxed + " to review without the sandbox"
	}
	st.boxWarn(core.Msgf("%s declares no state paths: in the review sandbox it can write only its answer "+
		"and a private TMPDIR, so it cannot save its own login or sessions; if it fails for that, %s",
		def.Name, remedy))
}

func (st *state) buildBox(ctx context.Context, def *agentcatalog.Launch) (*reviewBox, string, error) {
	mechanism, runner, why := st.reviewMechanism()
	if why != "" {
		return nil, why, nil
	}
	env, err := absConfigHomes(st.childEnv())
	if err != nil {
		return nil, "", err
	}
	in := hostsandbox.Inputs{AccountHome: hostsandbox.AccountHome(), ChildEnv: env, HostEnv: st.req.Environ}
	credentials, err := in.ReviewLocations(ownLogins(def), st.workDir(), true)
	if err != nil {
		return nil, "", err //nolint:wrapcheck // the shared resolver's message is the refusal's reason
	}
	box, err := st.decidedBox(def, env, credentials, in, mechanism, runner)
	if err != nil {
		return nil, "", err
	}
	box.treeOpen = st.req.AllowShell
	root, reviewer := st.workDir(), ownLogins(def)
	box.table = func() ([]string, error) { return in.ReviewLocations(reviewer, root, true) }
	if _, err := box.prefix([]string{filepath.Join(os.TempDir(), contenttree.SnapshotPrefix+"plan")}, "", false); err != nil {
		return nil, "", err
	}
	if box.secrets, err = st.checkoutSecrets(ctx, env); err != nil {
		return nil, "", err
	}
	if st.req.Print {
		return box, "", nil
	}
	why, perr := relaunched(ctx, box, func(planned *reviewBox) (string, error) { return st.probeBox(ctx, planned) })
	return box, why, unproven(box.mechanism, why, perr)
}

func ownLogins(def *agentcatalog.Launch) string {
	if def.Source == agentSourcePrefs {
		return ""
	}
	return def.Name
}

func unproven(mechanism, why string, err error) error {
	if err != nil || why == "" || mechanism != hostsandbox.BwrapTool {
		return err
	}
	return &policyError{err: jq.NewErrf("%s; fix what it names, or let bubblewrap create user and network namespaces", why)}
}

func (st *state) decidedBox(def *agentcatalog.Launch, env, credentials []string, in hostsandbox.Inputs,
	mechanism, runner string,
) (*reviewBox, error) {
	box, err := st.policyBox(def, env, credentials, in, mechanism)
	if err != nil {
		return nil, err
	}
	box.mechanism, box.runner, box.posture = mechanism, runner, postureSandboxed
	allowance, err := sandboxAllowance(st.req.Environ)
	if err != nil {
		return nil, err
	}
	box.loopbackPorts = allowance.LoopbackPorts
	if mechanism != hostsandbox.BwrapTool {
		return box, nil
	}
	box.rules.UnixSockets = allowance.ReviewUnixSockets
	return box, box.ownNetwork(def, allowance.EgressHosts, env, st.req.Environ)
}

func sandboxAllowance(env []string) (config.PersonalSandbox, error) {
	home, ok := hostsandbox.Home(env)
	if !ok || !filepath.IsAbs(home) {
		return config.PersonalSandbox{}, nil
	}
	settings, ref := config.LoadPersonal(config.SettingsPath(home, hostsandbox.EnvLookup(env, "XDG_CONFIG_HOME")))
	if ref != nil {
		return config.PersonalSandbox{}, &policyError{err: errors.New(ref.Message)}
	}
	return settings.Sandbox, nil
}

func (st *state) policyBox(def *agentcatalog.Launch, env, credentials []string, in hostsandbox.Inputs,
	mechanism string,
) (*reviewBox, error) {
	var box *reviewBox
	var err error
	if mechanism == hostsandbox.BwrapTool {
		box, err = bwrapPolicyBox(def, env, credentials, in)
	} else {
		box, err = newReviewBox(def, env, credentials)
	}
	if err != nil {
		return nil, err
	}
	if st.req.AllowShell {
		box.dropKeychain()
		box.dropFileLogins()
	}
	return box, nil
}

func bwrapPolicyBox(def *agentcatalog.Launch, env, written []string, in hostsandbox.Inputs,
) (*reviewBox, error) {
	credentials, err := hostsandbox.ResolvePaths(written, false)
	if err != nil {
		return nil, err //nolint:wrapcheck // the shared resolver names the offending location
	}
	if def.Source != agentSourcePrefs {
		linux := *def
		linux.StateWritable = slices.DeleteFunc(slices.Clone(def.StateWritable), func(rel string) bool {
			return strings.HasPrefix(rel, "Library/")
		})
		def = &linux
	}
	box, err := newReviewBox(def, env, credentials)
	if err != nil {
		return nil, err
	}
	box.written = written
	if box.homes, err = in.Homes(); err != nil {
		return nil, err //nolint:wrapcheck // the shared resolver's message is the refusal's reason
	}
	return box, nil
}

func (st *state) reviewMechanism() (mechanism, runner, why string) {
	look := st.req.LookPath
	if look == nil {
		look = exec.LookPath
	}
	switch runtime.GOOS {
	case "darwin":
		if _, err := look(hostsandbox.SandboxExecPath); err != nil {
			return "", "", "the built-in " + hostsandbox.SandboxExecPath + " is missing"
		}
		return hostsandbox.SandboxExecTool, hostsandbox.SandboxExecPath, ""
	case goosLinux:
		return bwrapMechanism(look)
	}
	return "", "", runtime.GOOS + " has no OS sandbox verdict can apply"
}

func bwrapMechanism(look func(string) (string, error)) (mechanism, runner, why string) {
	path, err := look(hostsandbox.BwrapTool)
	if err != nil {
		return "", "", sandboxmsg.BwrapMissing
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	return hostsandbox.BwrapTool, path, ""
}

func probeArgv(argv []string, mechanism string) []string {
	if mechanism == hostsandbox.SandboxExecTool {
		return append(argv, "bash", "-c", reviewProbeScript)
	}
	return append(argv, "true")
}

func (st *state) probeBox(ctx context.Context, box *reviewBox) (string, error) {
	private, err := hostsandbox.MakePrivateDir("")
	if err != nil {
		return err.Error(), nil
	}
	defer st.removePrivate(private)
	hidden, err := box.hiddenFiles()
	if err != nil {
		return "", err
	}
	box, env, closeNetwork, err := st.network(ctx, box, hostsandbox.OverrideEnv(st.childEnv(), tmpEnv(private)))
	if err != nil {
		return "", &policyError{err: err}
	}
	defer closeNetwork("")
	argv, err := box.prefix([]string{private}, "", true)
	if err != nil {
		return "", &policyError{err: err}
	}
	argv = probeArgv(argv, box.mechanism)
	pctx, cancel := context.WithTimeout(ctx, hostsandbox.ProbeTimeOf(argv))
	defer cancel()
	var res core.Result
	if gerr := box.gated(hidden, argv, func(held []string, files []*os.File) (string, error) {
		res, err = st.commander().Run(pctx, &core.Command{
			Argv: held, Env: env, Dir: private, ExtraFiles: files,
			OutputCap: reviewProbeCap,
		})
		return res.OwnOutput(), err // worded by probeAnswer, classified by gated
	}); gerr != nil {
		return "", gerr
	}
	return st.probeAnswer(ctx, box, &core.Command{Argv: argv, Env: env, Dir: private}, &res, err, pctx.Err())
}

func (st *state) probeAnswer(ctx context.Context, box *reviewBox, probe *core.Command, res *core.Result,
	ran, late error,
) (string, error) {
	switch {
	case ctx.Err() != nil:
		return ctx.Err().Error(), nil //nolint:nilerr // the reason is the answer
	case ran != nil:
		return fmt.Sprintf("%s could not start (%v)", box.mechanism, ran), nil
	case res.TimedOut || box.mechanism == hostsandbox.BwrapTool && late != nil:
		limit := hostsandbox.ProbeTimeOf(probe.Argv)
		return fmt.Sprintf("%s did not finish its probe within %s", box.mechanism, limit), nil //nolint:nilerr // likewise
	case res.ExitCode != 0:
		return st.probeExit(ctx, box, probe, res)
	}
	return "", nil
}

func (b *reviewBox) hiddenFiles() (*hostsandbox.Hidden, error) {
	if b.mechanism != hostsandbox.BwrapTool {
		return new(hostsandbox.Hidden), nil
	}
	hidden, err := hostsandbox.NewHidden(
		slices.Concat(b.credentials, existingState(b.shellFileLogins)), b.ownLogin())
	if err != nil {
		return nil, &policyError{err: err}
	}
	return hidden, nil
}

func (b *reviewBox) gated(hidden *hostsandbox.Hidden, argv []string,
	spawn func(held []string, files []*os.File) (output string, err error),
) error {
	var gate *hostsandbox.Gate
	var files []*os.File
	if b.mechanism == hostsandbox.BwrapTool {
		tries := cmp.Or(b.tries, new(hostsandbox.Tries))
		hidden, unmoved := tries.Judge(hidden, func() error { return hostsandbox.Unmoved(b.written, b.credentials) })
		held, err := hostsandbox.NewGate(argv, b.inherited(), hidden, unmoved, b.rules)
		if err != nil {
			return &policyError{err: err}
		}
		gate, argv, files = held, held.Argv, held.Files
	}
	output, ran := spawn(argv, files)
	if gate == nil {
		return nil
	}
	if err := gate.Refused(output, ran,
		"shrink the environment, or move files out of the directories the sandbox rebuilds"); err != nil {
		return &policyError{err: err}
	}
	return nil
}

func (b *reviewBox) inherited() []*os.File {
	if b.control == nil {
		return nil
	}
	return []*os.File{b.control} // [egress.ControlFD]
}

func (st *state) probeExit(ctx context.Context, box *reviewBox, probe *core.Command, res *core.Result,
) (string, error) {
	detail, _, _ := strings.Cut(strings.TrimSpace(res.Stdout+res.Stderr), "\n")
	if box.mechanism == hostsandbox.BwrapTool {
		if cannot, remedy := st.missingPart(ctx, box, probe.Dir, probe.Env); cannot != "" {
			return "", &policyError{err: jq.NewErrf("%s cannot %s (exit %d: %s); %s", box.mechanism, cannot,
				res.ExitCode, detail, remedy)}
		}
	}
	return fmt.Sprintf("%s could not create the sandbox (exit %d: %s)", box.mechanism, res.ExitCode, detail), nil
}

func (st *state) missingPart(ctx context.Context, box *reviewBox, dir string, env []string) (cannot, remedy string) {
	view, err := box.hostView(hiddenRoots(lstatMode))
	if err != nil {
		return "", ""
	}
	mounts, err := view.Mounts()
	if err != nil {
		return "", ""
	}
	argv := slices.Concat([]string{box.runner}, hostsandbox.ReviewHead(), mounts, hostsandbox.ReviewSpaces(), []string{"true"})
	ctx, cancel := context.WithTimeout(ctx, hostsandbox.ProbeTimeOf(argv))
	defer cancel()
	runs := func(argv []string, files []*os.File) bool {
		res, err := st.commander().Run(ctx, &core.Command{
			Argv: argv, Env: env, Dir: dir, ExtraFiles: files, OutputCap: reviewProbeCap,
		})
		return err == nil && !res.TimedOut && res.ExitCode == 0
	}
	if !runs(argv, nil) {
		return "", ""
	}
	filtered := false
	plain := *box
	plain.control, plain.tries = nil, nil
	err = plain.gated(new(hostsandbox.Hidden), argv, func(held []string, files []*os.File) (string, error) {
		filtered = runs(held, files)
		return "", nil
	})
	if err != nil || !filtered {
		return "load the review sandbox's system call filter", "run a kernel with seccomp filtering"
	}
	return "give the review a network of its own", "let it create network namespaces"
}

type policyError struct{ err error }

func (e *policyError) Error() string { return e.err.Error() }
func (e *policyError) Unwrap() error { return e.err }

func (st *state) removePrivate(private string) {
	if err := hostsandbox.RemovePrivateDir(private); err != nil {
		st.warn(fmt.Sprintf("review sandbox cleanup: %s was not fully removed (%v); remove it by hand", private, err))
	}
}

func (b *reviewBox) trustEnv(env []string) []string {
	if b.mechanism != hostsandbox.SandboxExecTool || b.keychain() || hostsandbox.EnvLookup(env, sslCertFile) != "" {
		return nil
	}
	if _, err := os.Stat(systemCABundle); err != nil {
		return nil
	}
	return []string{sslCertFile + inlineValue + systemCABundle}
}

const sslCertFile = "SSL_CERT_FILE"

func tmpEnv(private string) []string {
	return []string{"TMPDIR=" + private, "TMP=" + private, "TEMP=" + private}
}

func tempEnv(def *agentcatalog.Launch, tmp string) []string {
	out := make([]string, 0, len(def.TempEnv))
	for _, name := range def.TempEnv {
		out = append(out, name+inlineValue+tmp)
	}
	return out
}

func stripSocketEnv(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		name, _, _ := strings.Cut(kv, inlineValue)
		return slices.ContainsFunc(socketEnv, func(s string) bool { return strings.EqualFold(s, name) })
	})
}

func absConfigHomes(env []string) ([]string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, jq.NewErrf("configuration homes cannot be anchored to the working directory: %v", err)
	}
	out := slices.Clone(env)
	for i, kv := range out {
		name, value, _ := strings.Cut(kv, inlineValue)
		if value == "" || filepath.IsAbs(value) ||
			!slices.ContainsFunc(configHomes, func(h string) bool { return strings.EqualFold(h, name) }) {
			continue
		}
		resolved, err := hostsandbox.ResolvePath(cwd + string(filepath.Separator) + value)
		if err != nil {
			return nil, jq.NewErrf("%s cannot be resolved: %v", name, err)
		}
		out[i] = name + inlineValue + resolved
	}
	return out, nil
}

type launchBox struct {
	box      *reviewBox
	projects string
	made     string
}

func (b *reviewBox) launch(cwd string) (*launchBox, error) {
	fresh := *b
	fresh.notes = nil
	out := &launchBox{box: &fresh}
	if err := fresh.relist(); err != nil {
		return out, err
	}
	return out, fresh.launchProject(out, cwd)
}

func (b *reviewBox) relist() error {
	if b.table == nil {
		return nil
	}
	written, err := b.table()
	if err != nil {
		return err
	}
	resolved, err := hostsandbox.ResolvePaths(written, false)
	if err != nil {
		return err //nolint:wrapcheck // the shared resolver names the offending location
	}
	if b.mechanism == hostsandbox.BwrapTool {
		b.written = hostsandbox.CleanUnique(slices.Concat(b.written, written))
		written = nil
	}
	b.credentials = hostsandbox.CleanUnique(slices.Concat(b.credentials, written, resolved))
	return nil
}

func (b *reviewBox) launchProject(out *launchBox, cwd string) error {
	if b.projects == nil {
		return nil
	}
	slug, ok := projectSlug(cwd, b.project.MaxSlug)
	if !ok {
		return nil
	}
	if err := makeOwnDir(b.projects.path); err != nil {
		return err
	}
	dir := filepath.Join(b.projects.path, slug)
	if made, err := makeProjectDir(dir); !made {
		return err
	}
	out.projects, out.made = b.projects.path, slug
	box := *b
	box.state = append(slices.Clone(b.state), statePath{path: dir, base: b.projects.base, relocated: b.projects.relocated})
	box.readOnly = slices.Clone(b.readOnly)
	for _, rel := range b.project.ReadOnly {
		sub := filepath.Join(dir, filepath.FromSlash(rel))
		if err := makeOwnDir(sub); err != nil {
			return err
		}
		box.readOnly = append(box.readOnly, statePath{path: sub, base: b.projects.base})
	}
	out.box = &box
	return nil
}

func makeProjectDir(dir string) (bool, error) {
	err := storepath.Mkdir(dir, viewDirMode)
	switch {
	case errors.Is(err, fs.ErrExist):
		return false, nil
	case err != nil:
		return false, jq.Sealed("make the launch's project directory", err)
	}
	return true, nil
}

func projectSlug(cwd string, limit int) (string, bool) {
	resolved, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return "", false
	}
	slug := strings.Map(func(r rune) rune {
		if r < utf8.RuneSelf && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			return r
		}
		return '-'
	}, resolved)
	return slug, len(slug) <= limit
}

func (st *state) dropLaunch(l *launchBox) {
	if l == nil || l.made == "" {
		return
	}
	root, err := os.OpenRoot(l.projects)
	if err == nil {
		err = root.RemoveAll(l.made)
		_ = root.Close()
	}
	if err != nil {
		st.warn(fmt.Sprintf("review sandbox cleanup: %s was not removed (%v); remove it by hand",
			filepath.Join(l.projects, l.made), err))
	}
}

func (b *reviewBox) wrap(wrapper, bin string, argv []string) ([]string, error) {
	if err := b.checkState(); err != nil {
		return nil, err
	}
	prefix, err := b.prefix([]string{wrapper}, bin, true)
	if _, refused := errors.AsType[*policyError](err); refused {
		return nil, err
	}
	if err != nil {
		return nil, jq.Sealed("build the review sandbox", err)
	}
	return slices.Concat(prefix, argv), nil
}

func (b *reviewBox) prefix(writable []string, bin string, resolve bool) ([]string, error) {
	if resolve {
		if err := b.makeStateDirs(); err != nil {
			return nil, err
		}
	}
	if b.mechanism == hostsandbox.BwrapTool {
		return b.bwrapPrefix(writable, bin)
	}
	if resolve {
		writable = hostsandbox.ExpandRealpaths(writable)
	}
	profile, err := seatbeltReviewProfile(writable, bin, b)
	if err != nil {
		return nil, err
	}
	return []string{hostsandbox.SandboxExecPath, "-p", profile}, nil
}

func (b *reviewBox) bwrapPrefix(writable []string, bin string) ([]string, error) {
	argv, err := bwrapReviewArgv(writable, bin, b)
	if err != nil {
		return nil, &policyError{err: err}
	}
	return slices.Concat([]string{b.runner}, argv), nil
}

// Seatbelt applies the last matching rule, so the profile is built in
// precedence order.
func seatbeltReviewProfile(writable []string, bin string, box *reviewBox) (string, error) {
	var b strings.Builder
	b.WriteString(seatbeltReviewHeader)
	if box.keychain() {
		b.WriteString(seatbeltKeychainAllow)
	}
	b.WriteString(seatbeltLoopbackRules(box))
	steps := []func() error{
		func() error { return seatbeltReadDenials(&b, writable) },
		func() error { return seatbeltSnapshotRules(&b, writable, box.answers) },
		func() error { return seatbeltBinaryRead(&b, bin, writable) },
		func() error { return seatbeltAncestors(&b, writable, bin) },
		func() error {
			b.WriteString(hostsandbox.SeatbeltDeviceWrites + hostsandbox.SeatbeltTTYDenial)
			return nil
		},
		func() error { return box.secrets.seatbelt(&b, box, bin) },
		func() error { return hostsandbox.PrefixDenials(&b, box.credentials) },
		func() error { return seatbeltStateRules(&b, box.state, true) },
		func() error { return seatbeltStateRules(&b, box.readOnly, false) },
		func() error { return seatbeltLoginDenials(&b, box.shellFileLogins) },
	}
	for _, step := range steps {
		if err := step(); err != nil {
			return "", err
		}
	}
	return b.String(), nil
}

func seatbeltSnapshotRules(b *strings.Builder, snapshot, answers []string) error {
	if len(answers) == 0 {
		return hostsandbox.WriteRules(b, "allow", snapshot) //nolint:wrapcheck // the shared builder's message is the refusal's reason
	}
	if err := hostsandbox.ReadRules(b, snapshot); err != nil {
		return err //nolint:wrapcheck // as above
	}
	open := make([]statePath, 0, len(answers))
	for _, dir := range answers {
		open = append(open, statePath{path: dir})
	}
	return seatbeltStateRules(b, open, true)
}

func seatbeltReadDenials(b *strings.Builder, writable []string) error {
	if err := hostsandbox.ReadDenials(b, seatbeltTempRoots); err != nil {
		return err //nolint:wrapcheck // the shared builder's message is the refusal's reason
	}
	for _, dir := range hostsandbox.ExpandRealpaths(snapshotBases(writable)) {
		if err := hostsandbox.SeatbeltRegex(b, "deny file-read*", filepath.Join(dir, contenttree.SnapshotPrefix), ""); err != nil {
			return err //nolint:wrapcheck // the shared builder's message is the refusal's reason
		}
	}
	return nil
}

func seatbeltBinaryRead(b *strings.Builder, bin string, writable []string) error {
	dirs, files := binaryReach(bin, slices.Concat(seatbeltTempRoots, snapshotBases(writable)))
	if err := hostsandbox.ReadRules(b, hostsandbox.ExpandRealpaths(dirs)); err != nil {
		return err //nolint:wrapcheck // as above
	}
	for _, path := range hostsandbox.ExpandRealpaths(files) {
		literal, err := hostsandbox.SeatbeltLiteral(path)
		if err != nil {
			return err //nolint:wrapcheck // as above
		}
		fmt.Fprintf(b, "(allow file-read* (literal %s))", literal)
	}
	return nil
}

func binaryReach(bin string, roots []string) (dirs, files []string) {
	if bin == "" {
		return nil, nil
	}
	paths := []string{bin}
	if target, err := filepath.EvalSymlinks(bin); err == nil && target != bin {
		paths = append(paths, target)
	}
	for _, path := range paths {
		if bareParent(filepath.Dir(path), roots) {
			files = append(files, path)
		} else if !slices.Contains(dirs, filepath.Dir(path)) {
			dirs = append(dirs, filepath.Dir(path))
		}
	}
	return dirs, files
}

// A path resolver walks every ancestor one by one (Node's realpath does),
// and a denied temp root would fail it.
func seatbeltAncestors(b *strings.Builder, writable []string, bin string) error {
	paths := slices.Clone(writable)
	if bin != "" {
		paths = append(paths, binarySpellings(bin)...)
	}
	return hostsandbox.AncestorMetadata(b, paths) //nolint:wrapcheck // the shared builder's message is the refusal's reason
}

func bareParent(dir string, roots []string) bool {
	spelled := hostsandbox.ExpandRealpaths(roots)
	return slices.ContainsFunc(hostsandbox.ExpandRealpaths([]string{dir}), func(d string) bool {
		return slices.Contains(spelled, filepath.Clean(d))
	})
}

func binarySpellings(bin string) []string {
	paths := []string{bin}
	if target, err := filepath.EvalSymlinks(bin); err == nil {
		paths = append(paths, target)
	}
	return hostsandbox.ExpandRealpaths(paths)
}

func snapshotBases(writable []string) []string {
	var bases []string
	for _, w := range writable {
		if strings.HasPrefix(filepath.Base(w), contenttree.SnapshotPrefix) {
			bases = append(bases, filepath.Dir(w))
		}
	}
	return bases
}

func seatbeltStateRules(b *strings.Builder, state []statePath, writable bool) error {
	for _, s := range state {
		if err := seatbeltStateRule(b, s, writable); err != nil {
			return err
		}
	}
	if !writable {
		return nil
	}
	return seatbeltPins(b, state)
}

// Seatbelt applies the last matching rule, so a prefix allow beside a
// directory (`.tmp*` beside `.tmp`) would match the directory itself unless
// its pin comes after.
func seatbeltPins(b *strings.Builder, state []statePath) error {
	var dirs []string
	for _, s := range state {
		if !s.prefix {
			dirs = append(dirs, s.path)
		}
	}
	for _, path := range hostsandbox.ExpandRealpaths(dirs) {
		literal, err := hostsandbox.SeatbeltLiteral(path)
		if err != nil {
			return err //nolint:wrapcheck // as above
		}
		fmt.Fprintf(b, "(deny file-write* (literal %s))", literal)
	}
	return nil
}

func seatbeltStateRule(b *strings.Builder, s statePath, writable bool) error {
	switch {
	case s.prefix && writable:
		return seatbeltPrefix(b, "allow file-read* file-write*", s, "[^/]*$")
	case s.prefix:
		return seatbeltPrefix(b, "deny file-write*", s, "[^/]*(/|$)")
	case !writable:
		return hostsandbox.WriteDenials(b, hostsandbox.ExpandRealpaths([]string{s.path})) //nolint:wrapcheck // as above
	}
	return hostsandbox.WriteRules(b, "allow", hostsandbox.ExpandRealpaths([]string{s.path})) //nolint:wrapcheck // as above
}

func seatbeltLoginDenials(b *strings.Builder, logins []statePath) error {
	for _, s := range logins {
		if s.prefix {
			if err := seatbeltPrefix(b, "deny file-read* file-write*", s, "[^/]*(/|$)"); err != nil {
				return err
			}
		}
	}
	return nil
}

func seatbeltPrefix(b *strings.Builder, rule string, s statePath, tail string) error {
	for _, dir := range hostsandbox.ExpandRealpaths([]string{filepath.Dir(s.path)}) {
		if err := hostsandbox.SeatbeltRegex(b, rule, filepath.Join(dir, filepath.Base(s.path)), tail); err != nil {
			return err //nolint:wrapcheck // the shared builder's message is the refusal's reason
		}
	}
	return nil
}

// bwrap can bind only what exists.
func bwrapReviewArgv(writable []string, bin string, box *reviewBox) ([]string, error) {
	hidden := hiddenRoots(lstatMode)
	view, mounts, rebuilt, err := box.hostMounts(bin, hidden)
	if err != nil {
		return nil, err
	}
	argv := slices.Concat(hostsandbox.ReviewHead(), mounts, hostsandbox.ReviewSpaces(), []string{hostsandbox.ReviewNetwork},
		pairs(hostsandbox.Tmpfs, hidden))
	if resolver, ok := hiddenResolver(hidden); ok {
		argv = append(argv, hostsandbox.ROBind, resolver, resolver)
	}
	argv = append(argv, box.snapshotBinds(writable)...)
	binary, err := box.readOnlyBinds(view, hiddenBinary(bin, hidden, writable))
	if err != nil {
		return nil, err
	}
	state := existingState(box.state)
	if err := writableExposure(view, slices.Concat(writable, state)); err != nil {
		return nil, err
	}
	argv = append(append(argv, binary...), binds(hostsandbox.Bind, state)...)
	settings, err := box.settingsBinds(view, hidden, slices.Concat(writable, state))
	if err != nil {
		return nil, err
	}
	argv = append(append(argv, settings...), box.credentialMounts()...)
	var relay []string
	if box.relayBinary != "" {
		// Before its hidden root turns read-only, which bwrap needs to make
		// the mount point.
		argv = append(argv, hostsandbox.ROBind, box.relayBinary, egress.RelayBinary)
		relay = egress.RelayArgv(box.loopbackPorts)
	}
	if !box.abridged {
		argv = append(argv, view.Remounts(slices.Concat(writable, state))...)
	}
	argv = append(argv, pairs("--remount-ro", slices.Concat(rebuilt, hidden))...)
	return slices.Concat(argv, bwrapReviewTail, relay), nil
}

func (b *reviewBox) settingsBinds(view *hostsandbox.View, hidden, writable []string) ([]string, error) {
	kept, err := unlinkedState(existingState(b.readOnly), hidden, writable)
	if err != nil {
		return nil, err
	}
	return b.readOnlyBinds(view, kept)
}

// unlinkedState drops the read-only paths that are links: bwrap mounts over no
// link, and needs to over none of these. The view shows a link and where it
// leads read-only already, or not at all when that is hidden. A link that could
// be led elsewhere, or whose target could change, is refused. In a hidden root
// nothing shows the link itself, so its content is still bound there under its
// name.
func unlinkedState(paths, hidden, writable []string) ([]string, error) {
	writable = hostsandbox.ExpandRealpaths(writable)
	var kept []string
	for _, path := range paths {
		if mode, ok := lstatMode(path); !ok || mode&fs.ModeSymlink == 0 || inside(path, hidden) {
			kept = append(kept, path)
			continue
		}
		if err := linkOutOfReach(path, writable); err != nil {
			return nil, err
		}
	}
	return kept, nil
}

// linkOutOfReach refuses a link that is, passes, leads into, or leads to a
// directory around a path the review may write.
func linkOutOfReach(link string, writable []string) error {
	passed, end, err := hostsandbox.Traversed(link)
	if err != nil {
		return err //nolint:wrapcheck // the walk names the link and what to do
	}
	for _, path := range writable {
		if hostsandbox.Within(path, end) ||
			slices.ContainsFunc(passed, func(at string) bool { return hostsandbox.Within(at, path) }) {
			return jq.NewErrf("%s is a link by way of %s, which the review may write, so a review could change what "+
				"your later sessions load; point the link elsewhere, or replace it with a copy", link, path)
		}
	}
	return nil
}

func (b *reviewBox) snapshotBinds(snapshot []string) []string {
	if len(b.answers) == 0 {
		return binds(hostsandbox.Bind, snapshot)
	}
	return append(binds(hostsandbox.ROBind, snapshot), binds(hostsandbox.Bind, b.answers)...)
}

func writableExposure(view *hostsandbox.View, writable []string) error {
	for _, path := range hostsandbox.ExpandRealpaths(writable) {
		if location, ok := view.Holds(path); ok {
			return jq.NewErrf("the writable path %s holds the credential path %s, which would show there, even "+
				"one created during the review; move the credential store out of it", path, location)
		}
	}
	return nil
}

// hostMounts are the mounts over the host's root: the view of the credential
// stores, and then what hides the checkout's secrets, with the folders to turn
// read-only at the end.
func (b *reviewBox) hostMounts(bin string, hidden []string) (*hostsandbox.View, []string, []string, error) {
	view, mounts, err := b.viewMounts(hidden)
	if err != nil {
		return nil, nil, nil, err
	}
	secrets, err := b.withholdSecrets(view, bin, hidden)
	if err != nil {
		return nil, nil, nil, err
	}
	return view, slices.Concat(mounts, secrets.Argv), secrets.Rebuilt, nil
}

func (b *reviewBox) viewMounts(hidden []string) (*hostsandbox.View, []string, error) {
	view, err := b.hostView(hidden)
	if err != nil {
		return nil, nil, err
	}
	mounts, err := view.Mounts()
	if b.abridged && len(mounts) > 0 {
		mounts = []string{placeholderView}
	}
	return view, mounts, err //nolint:wrapcheck // the view's message is the refusal's reason
}

func (b *reviewBox) readOnlyBinds(view *hostsandbox.View, paths []string) ([]string, error) {
	if b.abridged {
		return binds(hostsandbox.ROBind, paths), nil
	}
	var argv []string
	for _, path := range paths {
		args, err := view.ReadOnly(path)
		if err != nil {
			return nil, err //nolint:wrapcheck // as in viewMounts
		}
		argv = append(argv, args...)
	}
	return argv, nil
}

func (b *reviewBox) hostView(hidden []string) (*hostsandbox.View, error) {
	return hostsandbox.NewView(slices.Concat(b.written, b.credentials), b.homes, //nolint:wrapcheck // the refusal's reason
		slices.Concat(hidden, bwrapOwnSpaces), b.ownLogin())
}

func (b *reviewBox) credentialMounts() []string {
	others := slices.DeleteFunc(slices.Clone(b.credentials), b.ownLogin())
	others = append(others, existingState(b.shellFileLogins)...)
	var argv, hiddenDirs []string
	for _, mount := range hostsandbox.CredentialMounts(others) {
		argv = append(argv, mount.Argv()...)
		if mount.Dir {
			hiddenDirs = append(hiddenDirs, mount.Dest)
		}
	}
	return append(argv, pairs("--remount-ro", hiddenDirs)...)
}

func hiddenBinary(bin string, hidden, writable []string) []string {
	dirs, files := binaryReach(bin, slices.Concat(hidden, snapshotBases(writable)))
	var out []string
	for _, path := range slices.Concat(dirs, files) {
		if inside(path, hidden) {
			out = append(out, path)
		}
	}
	return out
}

func inside(path string, roots []string) bool {
	return slices.ContainsFunc(roots, func(root string) bool {
		return hostsandbox.Within(path, root) && path != root
	})
}

func pairs(option string, paths []string) []string {
	out := make([]string, 0, 2*len(paths))
	for _, path := range paths {
		out = append(out, option, path)
	}
	return out
}

func binds(option string, paths []string) []string {
	var out []string
	for _, path := range paths {
		out = append(out, option, path, path)
	}
	return out
}

func existingState(state []statePath) []string {
	var out []string
	for _, s := range state {
		out = append(out, s.existing()...)
	}
	return out
}

// bwrap refuses to mount over a symlink; /var/run to /run on most distros is
// covered by its target.
func hiddenRoots(stat func(string) (os.FileMode, bool)) []string {
	var out []string
	for _, dir := range bwrapHiddenRoots {
		if mode, ok := stat(dir); ok && mode.IsDir() {
			out = append(out, dir)
		}
	}
	return out
}

func lstatMode(path string) (os.FileMode, bool) {
	info, err := os.Lstat(path)
	if err != nil {
		return 0, false
	}
	return info.Mode(), true
}

func hiddenResolver(hidden []string) (string, bool) {
	resolved, err := filepath.EvalSymlinks("/etc/resolv.conf")
	if err != nil || !under(resolved, hidden) {
		return "", false
	}
	return resolved, true
}

func under(path string, roots []string) bool {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	return slices.ContainsFunc(roots, func(root string) bool {
		return hostsandbox.Within(path, root) && path != root
	})
}

func (b *reviewBox) makeStateDirs() error {
	for _, s := range b.state {
		if !s.prefix {
			_ = storepath.MkdirAll(s.path, viewDirMode) //nolint:errcheck // best effort: an unmade directory stays read-only
		}
	}
	must := slices.Concat(b.dirs, slices.DeleteFunc(slices.Clone(b.readOnly), func(r statePath) bool {
		return !b.insideData(r)
	}))
	for _, d := range must {
		if err := makeOwnDir(d.path); err != nil {
			return err
		}
	}
	return nil
}

func makeOwnDir(path string) error {
	_ = storepath.MkdirAll(path, viewDirMode) //nolint:errcheck // the check below decides
	if info, err := os.Lstat(path); err != nil || !info.IsDir() {
		return jq.NewErrf("the state directory %s could not be made as a directory of its own", path)
	}
	return nil
}

func (b *reviewBox) insideData(r statePath) bool {
	return !r.prefix && slices.ContainsFunc(b.state, func(s statePath) bool {
		return !s.prefix && hostsandbox.Within(r.path, s.path) && r.path != s.path
	})
}

func (s statePath) existing() []string {
	if s.prefix {
		return s.prefixed()
	}
	if _, err := os.Lstat(s.path); err != nil {
		return nil
	}
	return []string{s.path}
}

func (s statePath) prefixed() []string {
	dir, stem := filepath.Dir(s.path), filepath.Base(s.path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), stem) {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out
}

func newReviewBox(def *agentcatalog.Launch, env, credentials []string) (*reviewBox, error) {
	resolved, err := hostsandbox.ResolvePaths(credentials, true)
	if err != nil {
		return nil, err //nolint:wrapcheck // the shared resolver names the offending location
	}
	box := &reviewBox{credentials: resolved, operator: def.Source == agentSourcePrefs}
	if len(def.StateWritable) == 0 && len(def.StateReadOnly) == 0 {
		return box, nil
	}
	home, ok := hostsandbox.Home(env)
	if !ok || !filepath.IsAbs(home) {
		return nil, jq.NewErrf("HOME is unset or relative in the child environment, so %s's state paths "+
			"cannot be named", def.Name)
	}
	resolvedHome, err := hostsandbox.ResolvePath(home)
	if err != nil {
		return nil, jq.NewErrf("HOME cannot be resolved: %v", err)
	}
	box.home = resolvedHome
	if err := box.resolveState(def, env); err != nil {
		return nil, err
	}
	return box, box.checkState()
}

func (b *reviewBox) resolveState(def *agentcatalog.Launch, env []string) error {
	var err error
	if b.state, err = stateEntries(def, b.home, env, def.StateWritable); err != nil {
		return err
	}
	if b.readOnly, err = stateEntries(def, b.home, env, def.StateReadOnly); err != nil {
		return err
	}
	if b.dirs, err = stateEntries(def, b.home, env, def.StateDirs); err != nil {
		return err
	}
	return b.resolveProject(def, env)
}

func (b *reviewBox) resolveProject(def *agentcatalog.Launch, env []string) error {
	if def.ProjectState == nil {
		return nil
	}
	projects, err := stateEntry(def, b.home, env, def.ProjectState.Root)
	if err != nil {
		return err
	}
	b.projects, b.project = &projects, def.ProjectState
	return nil
}

func stateEntries(def *agentcatalog.Launch, home string, env, rels []string) ([]statePath, error) {
	out := make([]statePath, 0, len(rels))
	for _, rel := range rels {
		s, err := stateEntry(def, home, env, rel)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

func stateEntry(def *agentcatalog.Launch, home string, env []string, rel string) (statePath, error) {
	trimmed := strings.TrimSuffix(rel, "*")
	if why := agentcatalog.StatePathShape(trimmed); why != "" {
		return statePath{}, jq.NewErrf("%s's state path %q %s", def.Name, rel, why)
	}
	base, tail, relocated := home, trimmed, false
	for _, v := range def.StateEnv {
		value := hostsandbox.EnvLookup(env, v.Name)
		if !strings.HasPrefix(trimmed+slash, v.Root+slash) || !filepath.IsAbs(value) {
			continue
		}
		resolved, err := resolveStateRoot(value)
		if err != nil {
			return statePath{}, jq.NewErrf("%s cannot be resolved: %v", v.Name, err)
		}
		base, tail, relocated = resolved, strings.TrimPrefix(strings.TrimPrefix(trimmed, v.Root), slash), true
		break
	}
	return statePath{
		path: filepath.Join(base, filepath.FromSlash(tail)), base: base, prefix: trimmed != rel, relocated: relocated,
	}, nil
}

type stateLinkError struct{ at, text string }

func (e *stateLinkError) Error() string { return e.text }

func resolveStateRoot(value string) (string, error) {
	if info, err := os.Lstat(value); err == nil && info.Mode()&fs.ModeSymlink != 0 {
		return "", &stateLinkError{at: value, text: "the state root " + value +
			" is a symlink; point the variable at the directory the link names"}
	}
	return hostsandbox.ResolvePath(value) //nolint:wrapcheck // caller names the relocation variable
}

func (b *reviewBox) checkState() error {
	homes := hostsandbox.ExpandRealpaths([]string{b.home})
	credentials := slices.DeleteFunc(slices.Clone(b.credentials), b.ownLogin())
	made := slices.Concat(b.state, b.dirs)
	if b.projects != nil {
		made = append(made, *b.projects)
	}
	for _, s := range made {
		if err := b.checkEntry(s, homes, credentials); err != nil {
			return err
		}
	}
	for _, s := range b.readOnly {
		if err := checkBase(s, homes); err != nil {
			return err
		}
	}
	return nil
}

func (b *reviewBox) ownLogin() func(string) bool {
	if b.operator {
		return func(string) bool { return false }
	}
	var own []string
	for _, s := range b.state {
		own = append(own, s.path)
	}
	own = hostsandbox.ExpandRealpaths(own)
	prefixes := prefixEntries(b.state)
	return func(credential string) bool {
		return slices.Contains(own, credential) ||
			slices.ContainsFunc(prefixes, func(s statePath) bool { return s.encloses(credential) })
	}
}

func prefixEntries(state []statePath) []statePath {
	var out []statePath
	for _, s := range state {
		if !s.prefix {
			continue
		}
		for _, dir := range hostsandbox.ExpandRealpaths([]string{filepath.Dir(s.path)}) {
			out = append(out, statePath{path: filepath.Join(dir, filepath.Base(s.path)), prefix: true})
		}
	}
	return out
}

func (b *reviewBox) checkEntry(s statePath, homes, credentials []string) error {
	if err := s.linkFree(); err != nil {
		return err
	}
	if err := checkBase(s, homes); err != nil {
		return err
	}
	for _, path := range hostsandbox.ExpandRealpaths([]string{s.path}) {
		spelled := statePath{path: path, prefix: s.prefix}
		if why := spelled.check(homes, credentials, b.operator); why != "" {
			return jq.NewErrf("the state path %s %s", s.path, why)
		}
	}
	return nil
}

func checkBase(s statePath, homes []string) error {
	if !s.relocated {
		return nil
	}
	base := s.base
	if info, err := os.Lstat(base); err == nil && info.Mode()&fs.ModeSymlink != 0 {
		return jq.NewErrf("the state root %s is a symlink; point the variable that relocates it at the directory "+
			"the link names", base)
	}
	for _, path := range hostsandbox.ExpandRealpaths([]string{base}) {
		_, root := hostsandbox.FilesystemRoot(path)
		if root || slices.ContainsFunc(homes, func(home string) bool { return hostsandbox.Within(home, path) }) {
			return jq.NewErrf("the state root %s is the filesystem root, HOME, or an ancestor of HOME; "+
				"point the variable that relocates it below HOME or elsewhere", base)
		}
	}
	return nil
}

func (s statePath) linkFree() error {
	target := s.path
	if s.prefix {
		target = filepath.Dir(s.path)
	}
	rel, err := filepath.Rel(s.base, target)
	if err != nil || rel == up || strings.HasPrefix(rel, up+string(filepath.Separator)) {
		return jq.NewErrf("the state path %s is not below %s", s.path, s.base)
	}
	if at, linked := firstLink(s.base, rel); linked {
		return &stateLinkError{at: at, text: "the state path " + s.path + " reaches " + at +
			" through a symlink; replace the link with the directory it names"}
	}
	return s.prefixLinkFree()
}

func firstLink(base, rel string) (string, bool) {
	at := base
	for part := range strings.SplitSeq(rel, string(filepath.Separator)) {
		at = filepath.Join(at, part)
		if info, err := os.Lstat(at); err == nil && info.Mode()&fs.ModeSymlink != 0 {
			return at, true
		}
	}
	return "", false
}

func (s statePath) prefixLinkFree() error {
	if !s.prefix {
		return nil
	}
	for _, path := range s.existing() {
		if info, err := os.Lstat(path); err == nil && info.Mode()&fs.ModeSymlink != 0 {
			return jq.NewErrf("the state file %s is a symlink; replace it with the file it names", path)
		}
	}
	return nil
}

func (s statePath) check(homes, credentials []string, operator bool) string {
	if _, root := hostsandbox.FilesystemRoot(s.path); root {
		return "is the filesystem root"
	}
	if slices.ContainsFunc(homes, func(home string) bool { return hostsandbox.Within(home, s.path) }) {
		return "is HOME or one of its ancestors"
	}
	for _, c := range credentials {
		if why := s.overlap(c, operator); why != "" {
			return why
		}
	}
	return ""
}

func (s statePath) overlap(credential string, operator bool) string {
	switch {
	case operator && (s.encloses(credential) || hostsandbox.Within(s.path, credential)):
		return "overlaps the credential path " + credential
	case s.encloses(credential) && credential != s.path:
		return "holds the credential path " + credential
	case hostsandbox.Within(s.path, credential) && credential != s.path:
		return "sits inside the credential path " + credential
	}
	return ""
}

func (s statePath) encloses(path string) bool {
	if !s.prefix {
		return hostsandbox.Within(path, s.path)
	}
	dir := filepath.Dir(s.path)
	rel, err := filepath.Rel(dir, path)
	if err != nil || rel == here || rel == up || strings.HasPrefix(rel, up+string(filepath.Separator)) {
		return false
	}
	first, _, _ := strings.Cut(rel, string(filepath.Separator))
	return strings.HasPrefix(first, filepath.Base(s.path))
}

// ReviewSandbox is the posture a review launch of req's agent takes, as a
// --print render reports it, for a caller that plans a launch without making
// it. It is nil for an unknown agent and when the commander simulates its
// processes, and the refusal the launch would return when the review policy
// is refused.
func ReviewSandbox(ctx context.Context, req *core.RunRequest, agents []config.PersonalAgent,
) (*core.RunSandbox, *core.RefusalError) {
	render := *req
	render.Print = true
	st := &state{req: &render, defs: agents}
	def, ok := st.lookupAgent(render.Agent)
	if !ok {
		return nil, nil
	}
	st.sandboxArgs(&def)
	if ref := st.settleBox(ctx, &def); ref != nil {
		return nil, ref
	}
	return st.box.data(true), nil
}
