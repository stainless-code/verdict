package verifycore

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"unsafe"

	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/testenv"
)

// python is what the probes below are written in: bash opens no unix socket
// and makes no system call by number.
const python = "/usr/bin/python3"

// socketProbe tries the host's sockets, then what a test suite does of its
// own: a pair, and a server on its own loopback.
const socketProbe = `import errno, socket, sys
def dial(name, address):
    try:
        s = socket.socket(socket.AF_UNIX)
        s.connect(address)
        print(name + "=reached")
    except OSError as e:
        print(name + "=" + errno.errorcode[e.errno])
dial("file", sys.argv[1])
dial("abstract", "\0" + sys.argv[2])
a, b = socket.socketpair()
a.send(b"x")
print("pair=" + b.recv(1).decode())
server = socket.socket()
server.bind(("127.0.0.1", 0))
server.listen()
socket.create_connection(server.getsockname(), 5)
print("tcp=connected")
`

// keyProbe reads a key by its serial number, then adds and requests one.
const keyProbe = `import ctypes, errno, os, sys
libc = ctypes.CDLL(None, use_errno=True)
add, request, keyctl = {"x86_64": (248, 249, 250), "aarch64": (217, 218, 219)}[os.uname().machine]
def call(name, *args):
    got = libc.syscall(*[ctypes.c_long(a) if isinstance(a, int) else a for a in args])
    if got < 0:
        print(name + "=" + errno.errorcode[ctypes.get_errno()])
    return got
buf = ctypes.create_string_buffer(64)
n = call("keyctl", keyctl, 11, int(sys.argv[1]), buf, 64)
if n >= 0:
    print("keyctl=" + buf.raw[:n].decode())
if call("add_key", add, b"user", b"verdict-test-added", b"x", 1, -3) >= 0:
    print("add_key=added")
if call("request_key", request, b"user", b"verdict-test-absent", None, 0) >= 0:
    print("request_key=found")
`

// hostSockets is a filesystem socket in dir and an abstract one, both
// answering on the host.
func hostSockets(t *testing.T, dir string) (file, abstract string) {
	t.Helper()
	file = filepath.Join(dir, "s")
	abstract = "verdict-test-verify-" + strconv.Itoa(os.Getpid()) + "-" + filepath.Base(dir)
	answerOn(t, file)
	answerOn(t, "@"+abstract)
	return file, abstract
}

// answerOn listens on a unix address until the test ends, greeting whoever
// connects.
func answerOn(t *testing.T, address string) {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_, _ = io.WriteString(conn, "host") //nolint:errcheck // the probe only connects
			_ = conn.Close()
		}
	}()
}

// verified runs vcmd as verify does, gate and all, in the full sandbox of a
// run whose own HOME and verdict HOME are home, with extra in its environment.
func verified(t *testing.T, home, script, vcmd string, extra ...string) core.Result {
	t.Helper()
	root := t.TempDir()
	writeSandboxFile(t, filepath.Join(root, ".git", "HEAD"), "ref: refs/heads/main\n")
	writeSandboxFile(t, filepath.Join(root, "probe.py"), script)
	env := append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + home}, extra...)
	ctx, cancel := probeContext()
	defer cancel()
	sb, ref := prepareSandbox(ctx, coreexec.Watchdog{}, root, root,
		sandboxInputs{childEnv: env, hostEnv: env, accountHome: home}, false)
	if ref != nil {
		t.Fatalf("prepareSandbox: %v", ref)
	}
	t.Cleanup(func() { closeSandbox(t, sb) })
	res, ref := runCommand(ctx, coreexec.Watchdog{}, vcmd, 60, root, env, sb)
	if ref != nil {
		t.Fatalf("runCommand: %v", ref)
	}
	return res
}

func requireProbes(t *testing.T) {
	t.Helper()
	requireBwrap(t)
	if _, err := os.Stat(python); err != nil {
		testenv.SkipMechanismf(t, "no python3: %v", err)
	}
}

func requireOutput(t *testing.T, res core.Result, want string) {
	t.Helper()
	if res.ExitCode != 0 || res.Stdout != want {
		t.Errorf("command = %d, stderr %q, stdout:\n%s\nwant:\n%s", res.ExitCode, res.Stderr, res.Stdout, want)
	}
}

// TestBwrapReachesNoHostSocket: a read-only mount stops no connect, so a
// daemon's socket anywhere in view would answer the command. What a command
// does of its own still works.
func TestBwrapReachesNoHostSocket(t *testing.T) {
	requireProbes(t)
	home := homeOutsideTmp(t)
	file, abstract := hostSockets(t, home)
	res := verified(t, home, socketProbe, python+" -I probe.py "+file+" "+abstract)
	requireOutput(t, res, "file=EPERM\nabstract=EPERM\npair=x\ntcp=connected\n")
}

// TestBwrapUnixSocketsAreTheOperatorsToOpen: the settings file opens unix
// sockets, and an abstract one still belongs to the host's network.
func TestBwrapUnixSocketsAreTheOperatorsToOpen(t *testing.T) {
	requireProbes(t)
	home := homeOutsideTmp(t)
	writeSandboxFile(t, filepath.Join(home, ".config", "verdict", "settings.json"),
		`{"sandbox":{"verify_unix_sockets":true}}`)
	file, abstract := hostSockets(t, home)
	res := verified(t, home, socketProbe, python+" -I probe.py "+file+" "+abstract)
	requireOutput(t, res, "file=reached\nabstract=ECONNREFUSED\npair=x\ntcp=connected\n")
}

// plantKey puts a key where a login stored in the keyring would be: made in
// this thread's session keyring, where alone its owner may open it to this
// user's other processes, then linked into the user's. A child outside any
// sandbox proves it reads it.
func plantKey(t *testing.T) string {
	t.Helper()
	const (
		sessionKeyring = -3
		userKeyring    = -4
		setPerm        = 5
		link           = 8
		revoke         = 3
		ownerAll       = 0x3f3f0000
	)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	desc, payload := "verdict-verify-test-"+strconv.Itoa(os.Getpid())+"-"+t.Name(), []byte("planted")
	kind, name := []byte("user\x00"), []byte(desc+"\x00")
	session, user := sessionKeyring, userKeyring
	key, _, errno := syscall.Syscall6(syscall.SYS_ADD_KEY, uintptr(unsafe.Pointer(&kind[0])),
		uintptr(unsafe.Pointer(&name[0])), uintptr(unsafe.Pointer(&payload[0])), uintptr(len(payload)),
		uintptr(session), 0)
	if errno != 0 {
		testenv.SkipMechanismf(t, "no kernel keyring here: %v", errno)
	}
	// Revoked, not unlinked: the session keyring holds it too, and can outlive
	// this process.
	t.Cleanup(func() {
		_, _, _ = syscall.Syscall(syscall.SYS_KEYCTL, revoke, key, 0) //nolint:errcheck // best effort
	})
	for _, call := range [][2]uintptr{{setPerm, ownerAll}, {link, uintptr(user)}} {
		if _, _, errno := syscall.Syscall(syscall.SYS_KEYCTL, call[0], key, call[1]); errno != 0 {
			testenv.SkipMechanismf(t, "the key cannot be shared with a child: %v", errno)
		}
	}
	serial := strconv.Itoa(int(key))
	script := filepath.Join(t.TempDir(), "probe.py")
	writeSandboxFile(t, script, keyProbe)
	res, err := (coreexec.Watchdog{}).Run(t.Context(), &core.Command{
		Argv: []string{python, "-I", script, serial}, Env: []string{}, OutputCap: sandboxProbeCap,
	})
	if err != nil || !strings.Contains(res.Stdout, "keyctl=planted\n") {
		testenv.SkipMechanismf(t, "the key cannot be read outside the sandbox either: %v: %s%s",
			err, res.Stdout, res.Stderr)
	}
	return serial
}

// TestBwrapReadsNoKeyOfTheSession: no mount hides a kernel keyring.
func TestBwrapReadsNoKeyOfTheSession(t *testing.T) {
	requireProbes(t)
	serial := plantKey(t)
	res := verified(t, homeOutsideTmp(t), keyProbe, python+" -I probe.py "+serial)
	requireOutput(t, res, "keyctl=EPERM\nadd_key=EPERM\nrequest_key=EPERM\n")
}

// TestBwrapHiddenCredentialDirectoriesTakeNoWrite: a writable memory
// filesystem is memory a command fills with nothing counting it.
func TestBwrapHiddenCredentialDirectoriesTakeNoWrite(t *testing.T) {
	requireBwrap(t)
	home := homeOutsideTmp(t)
	for _, rel := range []string{".ssh/id_ed25519", ".aws/credentials", ".config/gh/hosts.yml"} {
		writeSandboxFile(t, filepath.Join(home, rel), "secret")
	}
	res := verified(t, home, "", `for d in .ssh .aws .config/gh; do `+
		`if { : > "$HOME/$d/filled"; } 2>/dev/null; then echo "$d=writable"; else echo "$d=read-only"; fi; `+
		`echo "$d holds $(ls -A "$HOME/$d" | wc -l)"; done; `+
		`: > own && : > /tmp/own && echo own=writable`)
	requireOutput(t, res, ".ssh=read-only\n.ssh holds 0\n.aws=read-only\n.aws holds 0\n"+
		".config/gh=read-only\n.config/gh holds 0\nown=writable\n")
}

// TestBwrapThatCannotLoadTheFilterRunsNothing: the command never runs without
// it.
func TestBwrapThatCannotLoadTheFilterRunsNothing(t *testing.T) {
	t.Parallel()
	root, home := t.TempDir(), t.TempDir()
	writeSandboxFile(t, filepath.Join(root, ".git", "HEAD"), "ref: refs/heads/main\n")
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home}
	ctx, cancel := probeContext()
	defer cancel()
	sb, ref := prepareSandbox(ctx, noSeccompHost{}, root, root,
		sandboxInputs{childEnv: env, hostEnv: env, accountHome: home}, false)
	if sb != nil {
		closeSandbox(t, sb)
	}
	if ref == nil || ref.Code != codeSandboxUnavailable || !strings.Contains(ref.Message, "system call filter") {
		t.Errorf("ref = %+v, want %s naming the system call filter", ref, codeSandboxUnavailable)
	}
}

// noSeccompHost stands in for a bubblewrap whose kernel loads no filter.
type noSeccompHost struct{}

// Run implements [core.Commander].
func (noSeccompHost) Run(_ context.Context, cmd *core.Command) (core.Result, error) {
	if slices.Contains(cmd.Argv, "--seccomp") {
		return core.Result{ExitCode: 1, Stderr: "bwrap: prctl(PR_SET_SECCOMP): Invalid argument\n"}, nil
	}
	return core.Result{}, nil
}

// TestBwrapStartsWithAStoreInsideAStore: both stay hidden under the outer
// cover, which takes no write.
func TestBwrapStartsWithAStoreInsideAStore(t *testing.T) {
	requireBwrap(t)
	home := homeOutsideTmp(t)
	outer := filepath.Join(home, "secrets")
	writeSandboxFile(t, filepath.Join(outer, "child", "hosts.yml"), "secret")
	res := verified(t, home, "", `ls -A "$HOME/secrets" | wc -l; `+
		`if { : > "$HOME/secrets/filled"; } 2>/dev/null; then echo writable; else echo read-only; fi`,
		"GH_CONFIG_DIR="+filepath.Join(outer, "child"), "DOCKER_CONFIG="+outer)
	requireOutput(t, res, "0\nread-only\n")
}

// TestPlantedKeyEndsWithItsTest: the session keyring can outlive the test
// process, and every key left in it counts against the user's quota.
func TestPlantedKeyEndsWithItsTest(t *testing.T) {
	requireProbes(t)
	var serial string
	t.Run("planted", func(t *testing.T) { serial = plantKey(t) })
	if serial == "" {
		t.Skip("no key was planted")
	}
	key, err := strconv.Atoi(serial)
	if err != nil {
		t.Fatal(err)
	}
	const read = 11
	buf := make([]byte, 64)
	_, _, errno := syscall.Syscall6(syscall.SYS_KEYCTL, read, uintptr(key),
		uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), 0, 0)
	if errno != syscall.EKEYREVOKED {
		t.Errorf("reading the key after its test = %v, want it revoked", errno)
	}
}

// TestReplayLaunchRefusesSocketsOpenedSinceItsCheck drives the launch path a
// replayed check takes: its record kept unix sockets shut, and the settings
// open them now, as an edit made after the up-front check leaves them. The
// wrapper is refused before the command can run; with the setting off, the
// same launch builds.
func TestReplayLaunchRefusesSocketsOpenedSinceItsCheck(t *testing.T) {
	requireBwrap(t)
	if handed, ref := launchReplay(t, false); !handed || ref != nil {
		t.Errorf("with the setting off: wrapper %v, %v", handed, ref)
	}
	handed, ref := launchReplay(t, true)
	if handed {
		t.Error("a wrapper with sockets its record kept shut was handed back to run")
	}
	requireBroaderSockets(t, ref, "group g2 did not run")
}

// launchReplay builds the wrapper for a replay of a check recorded in bwrap
// with unix sockets shut, under settings that open them or not, and reports
// whether a wrapper came back to run.
func launchReplay(t *testing.T, open bool) (bool, *core.RefusalError) {
	t.Helper()
	home := homeOutsideTmp(t)
	writeSandboxFile(t, filepath.Join(home, ".config", "verdict", "settings.json"),
		`{"sandbox":{"verify_unix_sockets":`+strconv.FormatBool(open)+`}}`)
	root := t.TempDir()
	writeSandboxFile(t, filepath.Join(root, ".git", "HEAD"), "ref: refs/heads/main\n")
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home}
	st := &state{req: &Request{
		Sandbox: true, Environ: env, accountHome: home,
		replay: &core.VerifyRun{Group: "g2", SandboxMechanism: "bwrap"},
	}}
	ctx, cancel := probeContext()
	defer cancel()
	sb, ref := st.sandboxed(ctx, coreexec.Watchdog{}, root, root)
	if sb != nil {
		closeSandbox(t, sb)
	}
	return sb != nil, ref
}
