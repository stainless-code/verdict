package extensioncore

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/contenttree"
	"github.com/stainless-code/verdict/internal/core"
	verifycore "github.com/stainless-code/verdict/internal/core/verify"
	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/storepath"
)

// Host runs extensions on this machine.
type Host struct {
	// Commander runs the program. It must enforce [core.Command.MemoryCap],
	// as the watchdog does.
	Commander core.Commander
	// Env is verdict's own environment: the homes and relocation variables the
	// credential table resolves under, and the secrets redacted from what a
	// program prints. No program inherits it.
	Env []string
	// Root is the reviewed checkout, empty when there is none.
	Root string
	// Deny are further directories no program may read, such as the
	// checkout's git directory.
	Deny []string
}

// EnvWarning is the warning a macOS run gives when verdict's own environment
// carries secrets, "" otherwise: no program inherits them, but Seatbelt cannot
// stop one reading them out of verdict's process or any other of yours.
func (h *Host) EnvWarning() string {
	if runtime.GOOS != goosDarwin {
		return ""
	}
	names := verifycore.ExposedSecretNames(h.Env)
	if names == "" {
		return ""
	}
	return core.Msgf("sandbox-exec cannot hide other processes' environments from an extension (macOS "+
		"kern.procargs2), and verdict's own environment carries %s — unset them, or run it in a Linux VM "+
		"(%s)", names, core.ProcessEnvironmentsURL)
}

// Content is the reviewed content one run sees.
type Content struct {
	// Fill writes the content into the empty directory view and returns the
	// slash-form paths it wrote.
	Fill func(ctx context.Context, view string) ([]string, error)
	// Changed are the changed files and their changed lines.
	Changed []Changed
}

const (
	probeTimeout = 30 * time.Second
	killGrace    = 2 * time.Second
	cleanupSlack = 10 * time.Minute

	// maxFileSizeBlocks caps any file a program writes, in the shell's
	// 512-byte blocks: 512 MiB in dash, 1 GiB where the shell counts 1 KiB.
	maxFileSizeBlocks = 1 << 20
	cpuHardSlack      = 5
	// The exit statuses of a program a resource limit signaled: 128 plus
	// SIGXCPU and SIGXFSZ.
	exitCPU      = 152
	exitFileSize = 153

	stderrTail = 400

	leftFD    = "3"
	leftTries = "20"

	probeScript = `test -r . && test -x "$1" && : > "$TMPDIR/probe" && rm "$TMPDIR/probe"`

	mib = 1 << 20
)

type launch struct {
	ext   *config.PersonalExtension
	tools map[string]string
	box   box
	files []string
}

// Scan runs one evidence extension over content and returns what it reported.
// The entry's programs are checked against their digests first, and every
// failure after that refuses: no partial answer is returned.
func (h *Host) Scan(ctx context.Context, ext *config.PersonalExtension, content Content) (*Evidence, error) {
	if err := h.Check(ext); err != nil {
		return nil, err
	}
	l, done, err := h.start(ctx, ext, content)
	if err != nil {
		return nil, err
	}
	defer done()
	input, err := h.request(l, content.Changed)
	if err != nil {
		return nil, refuseExtensionf(codeFailed, ext.Name, "%v", err)
	}
	output, err := h.execute(ctx, l, input)
	if err != nil {
		return nil, err
	}
	return h.read(l, output, content.Changed)
}

func (h *Host) start(ctx context.Context, ext *config.PersonalExtension, content Content) (*launch, func(), error) {
	if runtime.GOOS != goosLinux && runtime.GOOS != goosDarwin {
		return nil, nil, refuseExtensionf(codeSandbox, ext.Name, "%s has no OS sandbox verdict can run an extension in", runtime.GOOS)
	}
	cache, run, err := h.runDir(ext)
	if err != nil {
		return nil, nil, refuseExtensionf(codeSandbox, ext.Name, "%v", err)
	}
	done := func() { _ = contenttree.RemoveTree(run) } //nolint:errcheck // swept by a later run once past its deadline
	l, err := h.prepare(ctx, ext, run, content)
	if err != nil {
		done()
		return nil, nil, err
	}
	l.box.deny = append(l.box.deny, cache)
	return l, done, nil
}

func (h *Host) runDir(ext *config.PersonalExtension) (cache, run string, err error) {
	home := hostsandbox.CacheHome(map[string]string{
		"HOME":           hostsandbox.EnvLookup(h.Env, "HOME"),
		"XDG_CACHE_HOME": hostsandbox.EnvLookup(h.Env, "XDG_CACHE_HOME"),
	}, runtime.GOOS)
	if home == "" {
		return "", "", jq.NewErrf("no cache directory (XDG_CACHE_HOME, else HOME) is set to hold the run's directory")
	}
	cache = filepath.Join(contenttree.Resolved(home), "verdict")
	dir := filepath.Join(cache, "extensions")
	root := h.Root
	if root == "" {
		root = filepath.Join(dir, "no-checkout")
	} else if contenttree.Inside(root, dir) {
		return "", "", jq.NewErrf("%s is inside the reviewed checkout — set XDG_CACHE_HOME outside it", dir)
	}
	if err := storepath.MkdirAll(dir, dirPerm); err != nil {
		return "", "", jq.Sealed("make "+dir, err)
	}
	at, err := hostsandbox.Replaceable(dir, OthersWrite)
	if err != nil {
		return "", "", err //nolint:wrapcheck // the shared walk's message is the refusal's reason
	}
	if at != "" {
		return "", "", jq.NewErrf("another user can write %s, on the way to %s — set XDG_CACHE_HOME somewhere private", at, dir)
	}
	contenttree.SweepStranded(root, dir, time.Now())
	deadline := time.Now().Add(time.Duration(ext.TimeoutSeconds)*time.Second + probeTimeout + cleanupSlack)
	run, err = contenttree.NewSnapshotDir(root, dir, deadline)
	return cache, run, err //nolint:wrapcheck // contenttree seals its own messages
}

func (h *Host) prepare(ctx context.Context, ext *config.PersonalExtension, run string, content Content) (*launch, error) {
	b := box{
		view: filepath.Join(run, "view"), bin: filepath.Join(run, "bin"), tmp: filepath.Join(run, "tmp"),
		deny:   h.Deny,
		inputs: hostsandbox.Inputs{AccountHome: hostsandbox.AccountHome(), ChildEnv: h.Env, HostEnv: h.Env},
	}
	b.program = filepath.Join(b.bin, filepath.Base(ext.Path))
	b.reviewed = cmp.Or(h.Root, b.view)
	if h.Root != "" {
		b.deny = append([]string{h.Root}, h.Deny...)
	}
	tools, copies, err := b.lay(ext)
	if err != nil {
		return nil, refuseExtensionf(codeSandbox, ext.Name, "the run's directory cannot be made: %v", err)
	}
	files, err := content.Fill(ctx, b.view)
	if err != nil {
		return nil, refuseExtensionf(codeContent, ext.Name, "the reviewed content cannot be read: %v", err)
	}
	for i, pin := range pins(ext) {
		if err := copyPinned(ext.Name, pin, copies[i]); err != nil {
			return nil, err
		}
	}
	return &launch{ext: ext, box: b, tools: tools, files: files}, nil
}

func (b *box) lay(ext *config.PersonalExtension) (tools map[string]string, copies []string, err error) {
	copies = []string{b.program}
	dirs := []string{b.view, b.bin, b.tmp, filepath.Join(b.tmp, hostsandbox.CacheDir), filepath.Join(b.bin, "tools")}
	tools = map[string]string{}
	for _, tool := range ext.Tools {
		dir := filepath.Join(b.bin, "tools", tool.Name)
		tools[tool.Name] = filepath.Join(dir, filepath.Base(tool.Path))
		dirs, copies = append(dirs, dir), append(copies, tools[tool.Name])
	}
	for _, dir := range dirs {
		if err := storepath.Mkdir(dir, dirPerm); err != nil {
			return nil, nil, err //nolint:wrapcheck // the caller words the refusal
		}
	}
	return tools, copies, nil
}

func (h *Host) execute(ctx context.Context, l *launch, input []byte) ([]byte, error) {
	name := l.ext.Name
	probeCtx, cancelProbe := context.WithTimeout(ctx, probeTimeout)
	defer cancelProbe()
	probe := &core.Command{
		Argv: []string{shell, "-c", probeScript, "verdict-probe", l.box.program},
		Env:  l.box.childEnv(runtime.GOOS), Dir: l.box.view, OutputCap: stderrTail, NewSession: true,
	}
	res, err := h.confined(probeCtx, l, probe)
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case err != nil:
		return nil, refuseExtensionf(codeSandbox, name, "the sandbox cannot be built: %v", err)
	case res.ExitCode != 0 || res.TimedOut:
		return nil, refuseExtensionf(codeSandbox, name, "the sandbox does not work here (probe exit %d): %s",
			res.ExitCode, h.tail(res.Stdout+res.Stderr))
	}
	return h.run(ctx, l, input)
}

func (h *Host) run(ctx context.Context, l *launch, input []byte) ([]byte, error) {
	ext := l.ext
	runCtx, cancel := context.WithTimeout(ctx, time.Duration(ext.TimeoutSeconds)*time.Second)
	defer cancel()
	stdout := &capped{limit: MaxOutputBytes, over: cancel}
	cmd := &core.Command{
		Argv: []string{shell, "-c", limitScript(ext, runtime.GOOS), "verdict-limits", l.box.program},
		Env:  l.box.childEnv(runtime.GOOS), Dir: l.box.view, Stdin: bytes.NewReader(input),
		StdoutSink: stdout, OutputCap: MaxOutputBytes, GracePeriod: killGrace, NewSession: true,
		MemoryCap: int64(ext.MemoryMiB) * mib,
	}
	res, err := h.confined(runCtx, l, cmd)
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case err != nil && errors.Is(runCtx.Err(), context.DeadlineExceeded):
		return nil, refuseExtensionf(codeLimit, ext.Name, "its time limit of %d seconds was over before the program started: %v",
			ext.TimeoutSeconds, err)
	case err != nil:
		return nil, refuseExtensionf(codeSandbox, ext.Name, "the program could not be run: %v", err)
	}
	return stdout.buf.Bytes(), h.classify(ext, &res, stdout)
}

// limitScript sets the limits the kernel enforces, then becomes the program.
// On Linux it runs the program as a child instead: the sandbox's PID namespace
// takes every process with it, so only from inside can one the program left
// behind be seen. `kill -0 -1` succeeds while the namespace holds any process
// but its first and this shell, zombies included until they are collected.
func limitScript(ext *config.PersonalExtension, goos string) string {
	limits := "ulimit -c 0 && ulimit -f " + strconv.Itoa(maxFileSizeBlocks) +
		" && ulimit -S -t " + strconv.Itoa(ext.CPUSeconds) +
		" && ulimit -H -t " + strconv.Itoa(ext.CPUSeconds+cpuHardSlack)
	if goos != goosLinux {
		return limits + ` && exec "$@"`
	}
	return limits + ` || exit
"$@" ` + leftFD + `>&-
status=$?
tries=0
while kill -0 -1 2>/dev/null; do
	[ "$tries" -lt ` + leftTries + ` ] || { echo left >&` + leftFD + `; break; }
	tries=$((tries+1))
	sleep 0.025
done
exit "$status"`
}

func (l *launch) messages(changed []Changed) (*hostHello, *scanRequest) {
	ext := l.ext
	if changed == nil {
		changed = []Changed{}
	}
	return &hostHello{
		Type: typeHello, Kind: ext.Kind, Name: ext.Name, ProtocolVersions: []string{ProtocolVersion},
		Limits: wireLimits{
			TimeoutSeconds: ext.TimeoutSeconds, CPUSeconds: ext.CPUSeconds, MemoryMiB: ext.MemoryMiB,
			MaxOutputBytes: MaxOutputBytes, MaxCandidates: MaxCandidates,
		},
	}, &scanRequest{
		Type: typeRequest, Method: methodScan,
		Params: scanParams{View: l.box.view, Changed: changed, Tools: l.tools},
	}
}

func (h *Host) request(l *launch, changed []Changed) ([]byte, error) {
	return requestLines(l.messages(changed))
}

func (h *Host) classify(ext *config.PersonalExtension, res *core.Result, stdout *capped) error {
	if ref := passedLimit(ext, res, stdout); ref != nil {
		return ref
	}
	switch {
	case res.Decoy:
		return refuseExtension(codeFailed, ext.Name, "the program left processes running behind it, which were killed")
	case res.ExitCode != 0:
		return h.exited(ext, res, stdout)
	}
	return nil
}

func passedLimit(ext *config.PersonalExtension, res *core.Result, stdout *capped) *core.RefusalError {
	name := ext.Name
	switch {
	case res.MemoryExceeded:
		return refuseExtensionf(codeLimit, name, "the program passed its memory limit of %d MiB", ext.MemoryMiB)
	case res.MemoryUnmeasured:
		return refuseExtension(codeSandbox, name, "the program's memory could no longer be measured, so it was killed")
	case stdout.exceeded:
		return refuseExtensionf(codeLimit, name, "the program printed over %d bytes", MaxOutputBytes)
	case res.StderrTruncated:
		return refuseExtensionf(codeLimit, name, "the program printed over %d bytes to stderr", MaxOutputBytes)
	case res.TimedOut && !res.Decoy:
		return refuseExtensionf(codeLimit, name, "the program ran past its time limit of %d seconds", ext.TimeoutSeconds)
	case res.ExitCode == exitCPU:
		return refuseExtensionf(codeLimit, name, "the program passed its CPU limit of %d seconds", ext.CPUSeconds)
	case res.ExitCode == exitFileSize:
		return refuseExtension(codeLimit, name, "the program wrote a file over the size limit")
	}
	return nil
}

func (h *Host) exited(ext *config.PersonalExtension, res *core.Result, stdout *capped) error {
	if _, bad := parseReply(stdout.buf.Bytes(), ext.Kind, ext.Name); bad != nil && bad.Code != codeBadOutput {
		return refuseExtensionf(bad.Code, ext.Name, "the program exited %d: %s", res.ExitCode, h.redact(bad.reason))
	}
	return refuseExtensionf(codeFailed, ext.Name, "the program exited %d: %s", res.ExitCode, h.tail(res.Stderr))
}

func (h *Host) confined(ctx context.Context, l *launch, cmd *core.Command) (core.Result, error) {
	if runtime.GOOS != goosDarwin {
		return h.bwrapped(ctx, l, cmd)
	}
	prefix, err := l.box.seatbelt(os.TempDir())
	if err != nil {
		return core.Result{}, err
	}
	cmd.Argv = append(prefix, cmd.Argv...)
	return h.Commander.Run(ctx, cmd) //nolint:wrapcheck // the caller words the failure
}

func (h *Host) bwrapped(ctx context.Context, l *launch, cmd *core.Command) (core.Result, error) {
	left, err := unnamedFile()
	if err != nil {
		return core.Result{}, err
	}
	defer func() { _ = left.Close() }()
	launch, err := l.box.launch(cmd.Argv, left)
	if err != nil {
		return core.Result{}, err
	}
	res, refused, err := hostsandbox.Run(ctx, launch, func(argv []string, files []*os.File) (core.Result, error) {
		held := *cmd
		held.Argv, held.ExtraFiles = argv, files
		if again, ok := held.Stdin.(io.Seeker); ok {
			_, _ = again.Seek(0, io.SeekStart) //nolint:errcheck // a reader that cannot rewind is read from where it stands
		}
		return h.Commander.Run(ctx, &held)
	}, core.Result.OwnOutput)
	if refused != nil {
		return res, refused //nolint:wrapcheck // the gate's message is the refusal's reason
	}
	markLeftBehind(&res, left)
	return res, err //nolint:wrapcheck // as above
}

func (b *box) launch(command []string, left *os.File) (*hostsandbox.Launch, error) {
	plan, err := b.bwrap()
	if err != nil {
		return nil, err
	}
	return &hostsandbox.Launch{
		Argv: append(plan.prefix, command...), Extra: []*os.File{left}, Hidden: plan.hidden, Unmoved: plan.unmoved,
		Rules: hostsandbox.Rules{CountedMemory: true}, Remedy: "move files out of the directories the sandbox rebuilds",
		Again: func() (*hostsandbox.Launch, error) { return b.launch(command, left) },
	}, nil
}

func markLeftBehind(res *core.Result, left *os.File) {
	if info, err := left.Stat(); (err != nil || info.Size() > 0) && !res.TimedOut {
		res.TimedOut, res.Decoy = true, true
	}
}

func unnamedFile() (*os.File, error) {
	f, err := os.CreateTemp("", "verdict-left-*")
	if err != nil {
		return nil, jq.Sealed("make the run's report file", err)
	}
	if err := storepath.Remove(f.Name()); err != nil {
		_ = f.Close()
		return nil, jq.Sealed("unlink the run's report file", err)
	}
	return f, nil
}

func (h *Host) redact(text string) string {
	return core.FoldLine(verifycore.SanitizeTail(text, h.Env))
}

func (h *Host) tail(text string) string {
	text = strings.TrimSpace(h.redact(strings.TrimSpace(text)))
	if text == "" {
		return "no output"
	}
	if len(text) <= stderrTail {
		return text
	}
	cut := len(text) - stderrTail
	for cut < len(text) && !utf8.RuneStart(text[cut]) {
		cut++
	}
	return "…" + text[cut:]
}

type capped struct {
	over     func()
	buf      bytes.Buffer
	limit    int
	exceeded bool
}

func (c *capped) Write(p []byte) (int, error) {
	n := len(p)
	if room := c.limit - c.buf.Len(); n > room {
		p = p[:max(room, 0)]
		if !c.exceeded {
			c.exceeded = true
			c.over()
		}
	}
	c.buf.Write(p)
	return n, nil
}
