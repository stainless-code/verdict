package verifycore

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/envsecret"
	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
)

const (
	codeMissingPatch = "missing-patch"
	codeNoVerifyCmd  = "no-verify-cmd"
	codeBadTimeout   = "bad-timeout"
	codeVerifyFailed = "verify-failed"
	codeCanceled     = "canceled"
	msgCanceled      = "canceled before verify completed"
	patchFile        = "patch.json"
	noVerifyCmdMsg   = "patch.json carries no verifyCmd to execute"
	msgVerifyFailed  = "verify failed: %v"
)

func missingPatchRefusal(dir string) *core.RefusalError {
	return &core.RefusalError{
		Code:    codeMissingPatch,
		Message: core.Msgf("missing %s/patch.json (nothing claimed to verify)", dir),
	}
}

func corruptStoreRefusal(dir string) *core.RefusalError {
	return &core.RefusalError{
		Code:    codeCorruptStore,
		Message: core.Msgf("patch store %s/patch.json is unreadable (restore it from backup, then re-run)", dir),
	}
}

// preflightRefusal rejects the request shapes that outrank every gate: a
// canceled context and the mutually exclusive sandbox flags. Checking the
// flags here keeps bad-flags dominant over a later verify-destructive or
// bundle refusal.
func preflightRefusal(ctx context.Context, req *Request) *core.RefusalError {
	if ref := sandboxFlagsRefusal(req); ref != nil {
		return ref
	}
	if req.Rerun && deepGroup(req) {
		return &core.RefusalError{Code: codeBadFlags, Message: "--rerun replays the recorded commands; " +
			"drop --group and --command"}
	}
	if err := ctx.Err(); err != nil {
		return &core.RefusalError{Code: codeCanceled, Message: msgCanceled}
	}
	return nil
}

// deepGroup reports whether the request asks for deep group validation, which
// takes the group path instead of the ordinary patch path.
func deepGroup(req *Request) bool {
	return req.Group != "" || req.Command != ""
}

// Run executes the verify verb: bundle gates, the allowlist gate, the
// watchdog spawn, and the patch record. It never writes stdout/stderr or
// exits; human lines stream through the runtime progress observer, stores
// go through the shared atomic path, and the envelope inputs come back in
// the response for the adapter to render.
func Run(ctx context.Context, req *Request) (*Response, *core.RefusalError) {
	st := &state{req: req, warnings: append([]string{}, req.Warnings...)}
	if ref := preflightRefusal(ctx, req); ref != nil {
		return nil, st.withWarnings(ref)
	}
	// verify writes into the bundle, so it resolves it like every other
	// writing verb: a symlinked bundle directory refuses instead of steering
	// the receipt outside the repository.
	dir, ref := readcommon.ResolveWritableBundleDir(req.RepoRootPath(), req.Pr)
	if ref != nil {
		return nil, st.withWarnings(ref)
	}
	switch {
	case req.Rerun:
		return rerun(ctx, req, dir, req.TimeUTC())
	case deepGroup(req):
		return RunGroup(ctx, req, dir, req.TimeUTC())
	}
	// Pin the bundle before reading anything from it: patch.json is read
	// through the root, so a symlink escaping the bundle refuses here, before
	// any command runs, and every later write lands in this same directory.
	bundle, ref := openPatchBundle(dir)
	if ref != nil {
		return nil, st.withWarnings(ref)
	}
	defer bundle.close()
	now := req.TimeUTC()
	vcmd, ref := bundle.acceptedCmd(req.Expect)
	if ref != nil {
		return nil, st.withWarnings(ref)
	}
	timeout, ok := parseTimeout(req.TimeoutRaw)
	if !ok {
		return nil, st.withWarnings(&core.RefusalError{Code: codeBadTimeout, Message: core.Msgf(
			"timeout must be a positive number of seconds, got '%s'", req.TimeoutRaw)})
	}
	if ref := Check(vcmd); ref != nil {
		return nil, st.withWarnings(ref)
	}
	return st.execute(ctx, bundle, now, vcmd, timeout)
}

type state struct {
	req      *Request
	warnings []string
	env      []string
	// share is the base configuration's verify.share list; shared is what
	// this run resolved and exposed from it.
	share  []string
	shared []sharedDir
	// allowed is the environment names this run passes on top of the default
	// allowlist; differs is how a replay's posture departs from its record.
	allowed []string
	differs []string
}

func (st *state) withWarnings(ref *core.RefusalError) *core.RefusalError {
	ref.Warnings = st.warnings
	return ref
}

func (st *state) warn(msg string) {
	st.warnings = append(st.warnings, msg)
	if st.req.Runtime != nil {
		st.req.Warn(msg)
	}
}

func (st *state) human(line string) {
	if st.req.Runtime != nil {
		st.req.Human(line)
	}
}

func (st *state) runtime() *core.Runtime {
	return st.req.Runtime
}

// prepareExecute checks the runtime can run the command, resolves the child
// environment from the bundle's base, and refuses a damaged history before
// anything runs: this run could not be added to it.
func (st *state) prepareExecute(bundle *bundleHandle) (core.Commander, *core.RefusalError) {
	commander := st.commander()
	if commander == nil {
		return nil, st.withWarnings(&core.RefusalError{
			Code:    codeVerifyFailed,
			Message: "verify failed: no commander in runtime",
		})
	}
	if ref := st.prepareEnv(bundle.dir, readcommon.BundleBase(bundle.dir, nil)); ref != nil {
		return nil, st.withWarnings(ref)
	}
	if _, ref := bundle.history(); ref != nil {
		return nil, st.withWarnings(ref)
	}
	return commander, nil
}

func (st *state) execute(
	ctx context.Context, bundle *bundleHandle, now, vcmd string, timeout int,
) (resp *Response, ref *core.RefusalError) {
	commander, ref := st.prepareExecute(bundle)
	if ref != nil {
		return nil, ref
	}
	// The command runs in a snapshot of the content, and the receipt names
	// that content's tree: what record and post compare with the tree they
	// grade, whatever happens to the user's checkout meanwhile.
	snap, ref := st.takeSnapshot(ctx, commander, st.req.RepoRootPath(), timeout)
	if ref != nil {
		return nil, st.withWarnings(ref)
	}
	// A backstop for the refusal paths; the run removes it as soon as the
	// command ends, so a cleanup warning reaches the response.
	defer func() { st.finishSnapshot(ctx, snap, ref) }()
	runRoot, tree := snap.dir, snap.content.Tree
	if resp, ref, done := st.replayStale(ctx, commander, bundle.dir, now, tree); done {
		return resp, ref
	}
	sb, ref := st.sandboxed(ctx, commander, runRoot, runRoot)
	if ref != nil {
		return nil, st.withWarnings(ref)
	}
	// The previous receipt goes before the command starts, so a run that
	// fails, aborts, or cannot record never leaves an earlier pass; the sig
	// was read when the bundle was pinned, before the command could edit it.
	if ref := bundle.dropReceipt(ReceiptFile); ref != nil {
		st.releaseSandbox(sb)
		return nil, st.withWarnings(ref)
	}
	receipt := &core.VerifyReceipt{
		SchemaVersion: receiptSchema, Command: vcmd, Sig: bundle.sig, Tree: tree, At: now, Shared: sharedRels(st.shared),
		Sandboxed: sb.full(), SandboxMechanism: sb.name(), EnvAllowlist: st.allowed,
	}
	st.notePosture(sb)
	st.human(core.Msgf("» verify: %s (timeout %ss)", vcmd, st.req.TimeoutRaw))
	res, ref := runCommand(ctx, commander, vcmd, timeout, commandDir(runRoot, sb), st.childEnv(), sb)
	st.reportShares(sb)
	st.releaseSandbox(sb)
	st.removeSnapshot(ctx, snap)
	snap = nil
	if ctx.Err() != nil {
		return nil, st.withWarnings(&core.RefusalError{Code: codeCanceled, Message: msgCanceled})
	}
	if ref != nil {
		return nil, st.withWarnings(ref)
	}
	receipt.Exit, receipt.TimedOut = res.ExitCode, res.TimedOut
	return st.record(ctx, bundle, now, res, sb, receipt)
}

func (st *state) commander() core.Commander {
	var commander core.Commander
	if rt := st.runtime(); rt != nil {
		commander = rt.Commander
	}
	return commander
}

// sandboxed prepares the opt-in wrapper, or returns nil for an unwrapped run.
// The full flag and the network-only opt-in are exclusive, and only the
// network-only path carries the no-mount warning the caller must see.
func (st *state) sandboxed(ctx context.Context, commander core.Commander, workDir, root string) (*sandbox, *core.RefusalError) {
	if ref := sandboxFlagsRefusal(st.req); ref != nil {
		return nil, ref
	}
	if !st.req.Sandbox && !st.req.SandboxNetworkOnly {
		return nil, nil
	}
	// The physical root, as group mode already passes: patch mode reaches
	// here with the literal repo root (often "."), which may be a symlink,
	// and every mount and rule below is decided against one spelling.
	literal := root
	root, ref := canonicalRoot(root)
	if ref != nil {
		return nil, ref
	}
	if workDir == literal {
		// The command runs at the root; give it the same physical spelling
		// the mounts and rules use.
		workDir = root
	}
	sb, ref := prepareSandbox(ctx, commander, workDir, root, st.sandboxInputs(), st.req.SandboxNetworkOnly)
	if ref == nil {
		ref = st.socketsWidened(sb)
	}
	if ref != nil {
		st.releaseSandbox(sb)
		return nil, ref
	}
	st.warnSandboxLimits(sb)
	return sb, nil
}

// warnSandboxLimits surfaces what the wrapper leaves exposed: the
// network-only mode's missing isolation, and verdict's own secrets wherever
// the command can read other processes' environments.
func (st *state) warnSandboxLimits(sb *sandbox) {
	if sb.networkOnly {
		st.human("» sandbox: network-only (unshare --net) — no mount, filesystem, or PID isolation")
		st.warn(msgSandboxNetworkOnly)
	}
	if sb.unixSockets() {
		st.warn(msgSandboxUnixSockets)
	}
	if w := exposedSecretsWarning(sb.name(), st.req.Environ); w != "" {
		st.warn(w)
	}
}

// sandboxInputs is what the credential table resolves against: the child
// environment, the snapshotted verdict environment (a relocation variable the
// allowlist drops still names a store on disk), and the account home.
func (st *state) sandboxInputs() sandboxInputs {
	account := st.req.accountHome
	if account == "" {
		account = hostsandbox.AccountHome()
	}
	return sandboxInputs{childEnv: st.childEnv(), hostEnv: st.req.Environ, accountHome: account, shared: &st.shared}
}

// releaseSandbox removes the mechanism's private state as soon as the command
// is done, and warns when any of it survived, so a stranded directory is
// visible in the same response instead of silently left behind.
func (st *state) releaseSandbox(sb *sandbox) {
	if err := sb.close(); err != nil {
		st.warn("sandbox cleanup: the private directory could not be fully removed (" + err.Error() +
			"); remove it by hand")
	}
}

// sandboxFlagsRefusal keeps the two sandbox opt-ins mutually exclusive: the
// caller states the exact boundary they accept instead of one flag silently
// winning over the other.
func sandboxFlagsRefusal(req *Request) *core.RefusalError {
	if !req.Sandbox || !req.SandboxNetworkOnly {
		return nil
	}
	return &core.RefusalError{Code: codeBadFlags, Message: "--sandbox and --sandbox-network-only are mutually exclusive: " +
		"--sandbox enforces the full bwrap/sandbox-exec shape, --sandbox-network-only accepts network isolation alone; pass one"}
}

// commandDir is where the verify command runs: the repo root, spelled
// physically for a wrapped run so it matches the mounts and the probe.
func commandDir(root string, sb *sandbox) string {
	if sb == nil {
		return root
	}
	if physical, ref := canonicalRoot(root); ref == nil {
		return physical
	}
	return root
}

func runCommand(ctx context.Context, commander core.Commander, vcmd string, timeout int,
	dir string, env []string, sb *sandbox,
) (core.Result, *core.RefusalError) {
	argv := []string{"bash", "-c", vcmd}
	var files []*os.File
	if sb != nil {
		argv = sb.argv(vcmd)
		env = sb.childEnv(env)
		files = sb.files
	}
	tctx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
	defer cancel()
	res, ref, err := sb.spawn(tctx, commander, &core.Command{
		Argv:       argv,
		Env:        env,
		Dir:        dir,
		ExtraFiles: files,
		OutputCap:  coreexec.VerifyOutputCap,
	})
	if ref != nil {
		return core.Result{}, ref
	}
	if err != nil {
		return core.Result{}, failed(err)
	}
	return res, nil
}

func failed(err error) *core.RefusalError {
	return &core.RefusalError{Code: codeVerifyFailed, Message: core.Msgf(msgVerifyFailed, err)}
}

func (st *state) record(ctx context.Context, bundle *bundleHandle, now string, res core.Result, sb *sandbox,
	receipt *core.VerifyReceipt,
) (*Response, *core.RefusalError) {
	dir := bundle.dir
	combined := res.Stdout + res.Stderr
	// Sanitize the whole capture before cutting: a cut first could leave the
	// unrecognizable second half of a credential at the tail's left edge.
	tail := coreexec.TrimTail(lastBytes(sanitizeTail(combined, st.req.Environ), tailCap))
	st.human(core.Msgf("» exit=%d timed_out=%s", res.ExitCode, strconv.FormatBool(res.TimedOut)))
	if ref := bundle.unchanged(); ref != nil {
		return nil, st.withWarnings(ref)
	}
	if err := atomic.WriteFileModeIn(bundle.root, verifyOutName, []byte(combined), verifyOutputMode); err != nil {
		return nil, st.withWarnings(failed(err))
	}
	if ref := recordTimeoutMarker(bundle, timeoutMarker(st.req.TimeoutRaw, res.TimedOut, res.Decoy)); ref != nil {
		return nil, st.withWarnings(ref)
	}
	if ref := st.recordPatch(bundle, receipt, res, tail, sb); ref != nil {
		return nil, st.withWarnings(ref)
	}
	status := runStatus(res.ExitCode == 0 && !res.TimedOut)
	if ref := st.recordProof(ctx, bundle, receipt, status, sb); ref != nil {
		return nil, st.withWarnings(ref)
	}
	st.human(core.Msgf("receipt: %s/%s", dir, ReceiptFile))
	resp := st.response(dir, now, res.ExitCode, res.TimedOut, tail, sb)
	resp.Data.Tree, resp.Data.Receipt = receipt.Tree, dir+"/"+ReceiptFile
	resp.Data.Status = status
	return resp, nil
}

func (st *state) response(dir, now string, exit int, timedOut bool, tail string, sb *sandbox) *Response {
	next := "proof failed — fix, do not claim"
	if exit == 0 && !timedOut {
		next = "proof holds — revalidator may VERIFY"
	}
	data := &core.VerifyData{
		Exit: exit, TimedOut: timedOut, OutputTail: tail, Patch: dir,
		Sandboxed: sb.full(), SandboxMechanism: sb.name(), Shared: sharedRels(st.shared),
	}
	return &Response{
		Repo:     st.req.Repo,
		Pr:       st.req.Pr,
		At:       now,
		Data:     data,
		Warnings: st.warnings,
		Next:     next,
		Exit:     exit,
		TimedOut: timedOut,
		Tail:     tail,
		PatchDir: dir,
		differs:  st.differs,
	}
}

// recordPatch merges the outcome into patch.json. A replayed command may no
// longer be the one patch.json proposes; its outcome is written there only
// while it is.
func (st *state) recordPatch(bundle *bundleHandle, receipt *core.VerifyReceipt, res core.Result, tail string,
	sb *sandbox,
) *core.RefusalError {
	if st.req.replay != nil && !proposes(bundle, receipt.Command) {
		return nil
	}
	st.human(core.Msgf("recorded into %s/patch.json", bundle.dir))
	return recordOutcome(bundle, receipt.At, res.ExitCode, res.TimedOut, tail, sb)
}

// recordProof adds the run to the history, then writes its receipt: a run the
// history cannot take leaves no receipt to be graded.
func (st *state) recordProof(ctx context.Context, bundle *bundleHandle, receipt *core.VerifyReceipt, status string,
	sb *sandbox,
) *core.RefusalError {
	if ref := st.appendHistory(ctx, bundle, &core.VerifyRun{
		At: receipt.At, Command: receipt.Command, Sig: receipt.Sig, Tree: receipt.Tree, Status: status,
		Rerun: st.req.replay != nil, Exit: new(receipt.Exit), TimedOut: receipt.TimedOut,
		Sandboxed: receipt.Sandboxed, SandboxMechanism: receipt.SandboxMechanism, SandboxUnixSockets: sb.unixSockets(),
		EnvAllowlist: receipt.EnvAllowlist, Shared: receipt.Shared,
	}); ref != nil {
		return ref
	}
	return bundle.writeReceipt(receipt)
}

// runStatus is the status of a run that executed.
func runStatus(passed bool) string {
	if passed {
		return core.VerifyFreshPass
	}
	return core.VerifyFail
}

// proposes reports whether patch.json still names command as its verifyCmd.
func proposes(bundle *bundleHandle, command string) bool {
	raw, err := bundle.read(patchFile)
	vcmd, ref := verifyCmdOf(bundle.dir, raw, err)
	return ref == nil && vcmd == command
}

func (st *state) childEnv() []string {
	return st.env
}

// expectedRefusal holds the run to the check a caller's gate accepted, judged
// on the snapshot the run and its receipt use: the same command, and no
// finding named but the expected one.
func expectedRefusal(want *ExpectedCheck, dir, sig, vcmd string) *core.RefusalError {
	if want == nil {
		return nil
	}
	if ref := attributionRefusal(want, dir, sig); ref != nil {
		return ref
	}
	if vcmd != want.Command {
		return &core.RefusalError{Code: codeNoVerifyCmd, Message: core.Msgf(
			"patch.json's verifyCmd is not the one read for finding %s, so nothing ran",
			readcommon.Prefix(want.Finding))}
	}
	return nil
}

// attributionRefusal holds the snapshot's finding name to the gate's: a
// check read as named keeps its name, and a name it carries is the
// expected finding's.
func attributionRefusal(want *ExpectedCheck, dir, sig string) *core.RefusalError {
	if sig == "" {
		if !want.Named {
			return nil
		}
		return &core.RefusalError{Code: codeNoVerifyCmd, Message: core.Msgf(
			"patch.json no longer names finding %s, so nothing ran",
			readcommon.Prefix(want.Finding))}
	}
	entries, err := readcommon.LoadFindings(dir)
	if err != nil {
		return failed(err)
	}
	if named := readcommon.ResolveSig(entries, sig); named != want.Finding {
		return &core.RefusalError{Code: codeNoVerifyCmd, Message: core.Msgf(
			"patch.json's verifyCmd checks finding %s, not %s",
			readcommon.Prefix(sig), readcommon.Prefix(want.Finding))}
	}
	return nil
}

// verifyCmdOf is one patch.json read's verifyCmd with `jq -r` semantics: a
// missing or null verifyCmd reads empty (refusing no-verify-cmd, the
// fallback a corrupt store gets); any other
// non-string renders the way jq -r would print it.
func verifyCmdOf(dir string, raw []byte, err error) (string, *core.RefusalError) {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", missingPatchRefusal(dir)
	case err != nil:
		// A patch.json the pinned root will not open (a symlink out of the
		// bundle, a directory, a FIFO) is a damaged store, never a command.
		return "", corruptStoreRefusal(dir)
	}
	doc, err := jq.Decode(raw)
	if err != nil {
		return "", &core.RefusalError{Code: codeNoVerifyCmd, Message: noVerifyCmdMsg}
	}
	m, ok := jq.AsMap(doc)
	if !ok {
		return "", &core.RefusalError{Code: codeNoVerifyCmd, Message: noVerifyCmdMsg}
	}
	vcmdRaw, ok := m["verifyCmd"]
	if !ok || vcmdRaw == nil {
		return "", &core.RefusalError{Code: codeNoVerifyCmd, Message: noVerifyCmdMsg}
	}
	vcmd := jq.R(vcmdRaw)
	if vcmd == "" {
		return "", &core.RefusalError{Code: codeNoVerifyCmd, Message: noVerifyCmdMsg}
	}
	return vcmd, nil
}

func parseTimeout(s string) (int, bool) {
	if !jq.Digits(s) {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

// recordOutcome merges the watchdog result into patch.json, preserving key
// order (existing keys keep position, new keys append).
func recordOutcome(bundle *bundleHandle, now string, exit int, timedOut bool, tail string, sb *sandbox) *core.RefusalError {
	dir := bundle.dir
	raw, err := bundle.read(patchFile)
	if err != nil {
		return missingPatchRefusal(dir)
	}
	doc, err := jq.DecodeOrdered(raw)
	if err != nil {
		return corruptStoreRefusal(dir)
	}
	m, ok := doc.(*jq.Obj)
	if !ok {
		return corruptStoreRefusal(dir)
	}
	m.Set("verifyExit", exit)
	m.Set("verifiedAt", now)
	m.Set("timedOut", timedOut)
	m.Set("verifiedTail", tail)
	// Both keys describe this run alone: `sandboxed` only for the full shape,
	// the mechanism for any wrapper, and neither survives from an earlier run.
	if sb.full() {
		m.Set("sandboxed", true)
	} else {
		m.Delete("sandboxed")
	}
	if name := sb.name(); name != "" {
		m.Set("sandboxMechanism", name)
	} else {
		m.Delete("sandboxMechanism")
	}
	if err := atomic.WriteFileIn(bundle.root, patchFile, []byte(m.MarshalPretty()+"\n")); err != nil {
		return &core.RefusalError{Code: codeVerifyFailed, Message: core.Msgf("could not write %s/patch.json: %v", dir, err)}
	}
	return nil
}

// raw output can carry a printed credential, so it is owner-only like .run.out.
const verifyOutputMode = 0o600

// recordTimeoutMarker writes the run's timeout marker, emptying it after a
// run that did not time out.
func recordTimeoutMarker(bundle *bundleHandle, marker string) *core.RefusalError {
	if err := atomic.WriteFileIn(bundle.root, verifyTimeoutName, []byte(marker)); err != nil {
		return failed(err)
	}
	return nil
}

func timeoutMarker(timeoutS string, timedOut, decoy bool) string {
	if !timedOut {
		return ""
	}
	if decoy {
		return orphanMarker
	}
	return timeoutLine(timeoutS)
}

func timeoutLine(timeoutS string) string {
	return "timeout after " + timeoutS + "s\n"
}

const orphanMarker = "orphaned command tree killed after exit\n"

func lastBytes(s string, n int) string {
	if len(s) > n {
		s = s[len(s)-n:]
	}
	return s
}

// redactSecrets returns the recorded tail with every secret-named environment
// variable's value — when 8+ chars — replaced literally. The full .verify.out
// keeps raw output for operator debugging; only the tail is filtered.
//
// The matching is [envsecret.ScrubValues], shared with the launcher's tail
// scrub so two overlapping credentials are hidden in one pass rather than
// leaking whichever tail survived the first replacement. What lives here is
// only the policy: environment values under a secret-shaped name, and the
// 8-character floor that keeps a short value from shredding the tail.
func redactSecrets(tail string, environ []string) string {
	return envsecret.ScrubValues(tail, secretValues(environ))
}

// secretValues collects the environment values the redactor hides: the value
// of every secret-shaped variable that is long enough to be a credential. The
// tail is matched after its control characters are stripped, so a value that
// itself carries one (a token read from a CRLF file keeps its \r) is listed in
// its stripped form too.
func secretValues(environ []string) []string {
	var values []string
	for _, kv := range environ {
		if _, value, ok := secretEntry(kv); ok {
			values = withStripped(values, value)
		}
	}
	return values
}

// secretEntry splits one NAME=value entry and reports whether the redactor
// treats it as a secret: a secret-shaped name with a credential-length value.
// The sandbox warning shares this rule, so it names exactly what gets redacted.
func secretEntry(kv string) (name, value string, ok bool) {
	name, value, found := strings.Cut(kv, "=")
	if !found || len(value) < secretMinLen || !envsecret.IsSecret(name) {
		return "", "", false
	}
	return name, value, true
}

// withStripped appends value and, when stripping control characters changes
// it and leaves a credential-length remainder, the stripped form as well.
func withStripped(values []string, value string) []string {
	values = append(values, value)
	if clean := stripControlChars(value); clean != value && len(clean) >= secretMinLen {
		values = append(values, clean)
	}
	return values
}

// StripControlledSecrets returns secrets plus the control-stripped form of
// each one that a control character changes, for matching text that already
// went through [SanitizeTail].
func StripControlledSecrets(secrets []string) []string {
	var out []string
	for _, v := range secrets {
		out = withStripped(out, v)
	}
	return out
}

const secretMinLen = 8

const redacted = envsecret.Redacted

// tailCap is the recorded tail size (tail -c 4000).
const tailCap = 4000
