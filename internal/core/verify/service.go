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

func deepGroup(req *Request) bool {
	return req.Group != "" || req.Command != ""
}

// Run executes the verify verb and returns the envelope inputs for the adapter
// to render.
func Run(ctx context.Context, req *Request) (*Response, *core.RefusalError) {
	st := &state{req: req, warnings: append([]string{}, req.Warnings...)}
	if ref := preflightRefusal(ctx, req); ref != nil {
		return nil, st.withWarnings(ref)
	}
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
	tries    *hostsandbox.Tries
	warnings []string
	env      []string
	share    []string
	shared   []sharedDir
	allowed  []string
	differs  []string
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
	snap, ref := st.takeSnapshot(ctx, commander, st.req.RepoRootPath(), timeout)
	if ref != nil {
		return nil, st.withWarnings(ref)
	}
	defer func() { st.finishSnapshot(ctx, snap, ref) }()
	runRoot, tree := snap.dir, snap.content.Tree
	if resp, ref, done := st.replayStale(ctx, commander, bundle.dir, now, tree); done {
		return resp, ref
	}
	sb, ref := st.sandboxed(ctx, commander, runRoot, runRoot)
	if ref != nil {
		return nil, st.withWarnings(ref)
	}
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

func (st *state) sandboxed(ctx context.Context, commander core.Commander, workDir, root string) (*sandbox, *core.RefusalError) {
	if ref := sandboxFlagsRefusal(st.req); ref != nil {
		return nil, ref
	}
	if !st.req.Sandbox && !st.req.SandboxNetworkOnly {
		return nil, nil
	}
	literal := root
	root, ref := canonicalRoot(root)
	if ref != nil {
		return nil, ref
	}
	if workDir == literal {
		workDir = root
	}
	in, ref := st.sandboxInputs(ctx, commander)
	if ref != nil {
		return nil, ref
	}
	sb, ref := st.buildSandbox(ctx, commander, workDir, root, in)
	if ref != nil {
		return nil, ref
	}
	st.warnSandboxLimits(sb)
	st.sayWhatStaysReadable(sb, in.secrets())
	return sb, nil
}

func (st *state) buildSandbox(
	ctx context.Context, commander core.Commander, workDir, root string, in sandboxInputs,
) (*sandbox, *core.RefusalError) {
	sb, ref := prepareSandbox(ctx, commander, workDir, root, in, st.req.SandboxNetworkOnly)
	if ref == nil {
		ref = st.socketsWidened(sb)
	}
	if ref != nil {
		st.releaseSandbox(sb)
		return nil, ref
	}
	return sb, nil
}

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

func (st *state) sandboxInputs(ctx context.Context, commander core.Commander) (sandboxInputs, *core.RefusalError) {
	account := st.req.accountHome
	if account == "" {
		account = hostsandbox.AccountHome()
	}
	secrets, ref := st.checkoutSecrets(ctx, commander)
	return sandboxInputs{
		childEnv: st.childEnv(), hostEnv: st.req.Environ, accountHome: account,
		checkout: &checkoutInputs{shared: &st.shared, secrets: secrets},
	}, ref
}

// releaseSandbox comes once after the last try of a command, or where none of
// its sandboxes could be built.
func (st *state) releaseSandbox(sb *sandbox) {
	if st.tries != nil {
		st.tries.Close()
		st.tries = nil
	}
	if err := sb.close(); err != nil {
		st.warn("sandbox cleanup: the private directory could not be fully removed (" + err.Error() +
			"); remove it by hand")
	}
}

func sandboxFlagsRefusal(req *Request) *core.RefusalError {
	if !req.Sandbox || !req.SandboxNetworkOnly {
		return nil
	}
	return &core.RefusalError{Code: codeBadFlags, Message: "--sandbox and --sandbox-network-only are mutually exclusive: " +
		"--sandbox enforces the full bwrap/sandbox-exec shape, --sandbox-network-only accepts network isolation alone; pass one"}
}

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
	limited := limitedCommander{commander, time.Duration(timeout) * time.Second}
	res, ref, err := sb.spawn(ctx, limited, &core.Command{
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

// limitedCommander gives each launch the whole limit: the sandbox may have to
// be planned and tried several times before the command starts.
type limitedCommander struct {
	core.Commander

	limit time.Duration
}

func (l limitedCommander) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	ctx, cancel := context.WithTimeout(ctx, l.limit)
	defer cancel()
	return l.Commander.Run(ctx, cmd) //nolint:wrapcheck // the caller words the failure
}

func failed(err error) *core.RefusalError {
	return &core.RefusalError{Code: codeVerifyFailed, Message: core.Msgf(msgVerifyFailed, err)}
}

func (st *state) record(ctx context.Context, bundle *bundleHandle, now string, res core.Result, sb *sandbox,
	receipt *core.VerifyReceipt,
) (*Response, *core.RefusalError) {
	dir := bundle.dir
	combined := res.Stdout + res.Stderr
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

func (st *state) recordPatch(bundle *bundleHandle, receipt *core.VerifyReceipt, res core.Result, tail string,
	sb *sandbox,
) *core.RefusalError {
	if st.req.replay != nil && !proposes(bundle, receipt.Command) {
		return nil
	}
	st.human(core.Msgf("recorded into %s/patch.json", bundle.dir))
	return recordOutcome(bundle, receipt.At, res.ExitCode, res.TimedOut, tail, sb)
}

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

func runStatus(passed bool) string {
	if passed {
		return core.VerifyFreshPass
	}
	return core.VerifyFail
}

func proposes(bundle *bundleHandle, command string) bool {
	raw, err := bundle.read(patchFile)
	vcmd, ref := verifyCmdOf(bundle.dir, raw, err)
	return ref == nil && vcmd == command
}

func (st *state) childEnv() []string {
	return st.env
}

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

func verifyCmdOf(dir string, raw []byte, err error) (string, *core.RefusalError) {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", missingPatchRefusal(dir)
	case err != nil:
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

const verifyOutputMode = 0o600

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

func redactSecrets(tail string, environ []string) string {
	return envsecret.ScrubValues(tail, secretValues(environ))
}

func secretValues(environ []string) []string {
	var values []string
	for _, kv := range environ {
		if _, value, ok := secretEntry(kv); ok {
			values = withStripped(values, value)
		}
	}
	return values
}

func secretEntry(kv string) (name, value string, ok bool) {
	name, value, found := strings.Cut(kv, "=")
	if !found || len(value) < secretMinLen || !envsecret.IsSecret(name) {
		return "", "", false
	}
	return name, value, true
}

func withStripped(values []string, value string) []string {
	values = append(values, value)
	if clean := stripControlChars(value); clean != value && len(clean) >= secretMinLen {
		values = append(values, clean)
	}
	return values
}

// StripControlledSecrets returns secrets plus the control-stripped form of each
// one a control character changes.
func StripControlledSecrets(secrets []string) []string {
	var out []string
	for _, v := range secrets {
		out = withStripped(out, v)
	}
	return out
}

const secretMinLen = 8

const redacted = envsecret.Redacted

const tailCap = 4000
