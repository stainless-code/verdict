//go:build darwin

package run

import (
	"context"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/secretfiles"
	"github.com/stainless-code/verdict/internal/testenv"
)

const serviceScript = "#!/bin/sh\n" +
	"{ /usr/bin/defaults write \"$SERVICE_DOMAIN\" k v && echo defaults=written || echo defaults=denied\n" +
	"  printf verdict-sandbox | /usr/bin/pbcopy && echo pasteboard=written || echo pasteboard=denied\n" +
	"} 2>&1\n" +
	"printf '%s' '" + reviewDoc + "' > .verdict/state/42/review.json\n"

func TestReviewSandboxClosesMacOSServices(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	serviceDomain := fmt.Sprintf("com.stainless.verdict.sandbox-test.%d.%d", os.Getpid(), time.Now().UnixNano())
	t.Cleanup(func() {
		del := exec.Command("/usr/bin/defaults", "delete", serviceDomain) //nolint:noctx // cleanup outlives t.Context
		del.WaitDelay = commandWait
		if out, err := del.CombinedOutput(); err != nil {
			t.Logf("defaults delete %s: %v: %s", serviceDomain, err, out)
		}
	})
	_, ref, log := sandboxedRun(t, confinedRoot(t), t.TempDir(), serviceScript, "SERVICE_DOMAIN="+serviceDomain)
	if ref != nil {
		t.Fatalf("review refused: %v", ref)
	}
	if !strings.Contains(log, "defaults=denied") || !strings.Contains(log, "pasteboard=denied") {
		t.Errorf("services log:\n%s\nwant both denied", log)
	}
	read := exec.CommandContext(t.Context(), "/usr/bin/defaults", "read", serviceDomain)
	read.WaitDelay = commandWait
	if out, err := read.CombinedOutput(); err == nil {
		t.Errorf("the preference domain exists after the review: %s", out)
	}
}

const commandWait = 5 * time.Second

const lsregisterPath = "/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/" +
	"Support/lsregister"

const windowServerProbe = "ObjC.import('CoreGraphics'); ObjC.import('stdlib');" +
	"var l = $.CGWindowListCopyWindowInfo(1, 0); var n = l ? $.CFArrayGetCount(l) : -1;" +
	"console.log('windows: ' + n); $.exit(n > 0 ? 0 : 3)"

const machScript = "#!/bin/sh\n" +
	"app=\"$TMPDIR/Planted.app\"\n" +
	"/bin/mkdir -p \"$app/Contents/MacOS\"\n" +
	"printf '<?xml version=\"1.0\"?><plist version=\"1.0\"><dict><key>CFBundleIdentifier</key>" +
	"<string>com.stainless.verdict.planted</string><key>CFBundleExecutable</key><string>x</string></dict></plist>' " +
	"> \"$app/Contents/Info.plist\"\n" +
	"{ " + lsregisterPath + " -f \"$app\" && echo lsregister=registered || echo lsregister=denied\n" +
	"  /usr/bin/shortcuts list && echo shortcuts=listed || echo shortcuts=denied\n" +
	"  /usr/bin/osascript -l JavaScript -e \"" + windowServerProbe + "\" && echo windowserver=reached " +
	"|| echo windowserver=denied\n" +
	"  /usr/bin/curl -sS -o /dev/null \"http://localhost:$STUB_PORT/\" && echo dns=resolved || echo dns=failed\n" +
	"  /usr/bin/curl -sS -o /dev/null --cacert \"$STUB_CERT\" \"$STUB_TLS\" && echo tls=done || echo tls=failed\n" +
	"  /usr/bin/security verify-cert -c \"$STUB_CERT\"\n" +
	"} 2>&1\n" +
	"printf '%s' '" + reviewDoc + "' > .verdict/state/42/review.json\n"

func TestReviewSandboxDeniesMachServicesPastTheAllowlist(t *testing.T) {
	requireReviewSandbox(t)
	plain, tlsSrv, cert := machStubs(t, t.TempDir())
	plainPort, tlsPort := stubPort(t, plain), portOf(t, tlsSrv.URL)
	home := t.TempDir()
	writeUnder(t, home, filepath.Join(".config", "verdict", "settings.json"),
		`{"sandbox":{"loopback_ports":[`+plainPort+`,`+tlsPort+`]}}`)
	_, ref, log := sandboxedRun(t, confinedRoot(t), home, machScript,
		"STUB_PORT="+plainPort,
		"STUB_TLS="+tlsSrv.URL, "STUB_CERT="+cert)
	if ref != nil {
		t.Fatalf("review refused: %v", ref)
	}
	for _, want := range []string{
		"lsregister=denied", "shortcuts=denied", "windowserver=denied", "dns=resolved", "tls=done",
		"CSSMERR_TP_NOT_TRUSTED",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("mach log lacks %q:\n%s", want, log)
		}
	}
}

func stubPort(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return port
}

func machStubs(t *testing.T, dir string) (plain, tlsSrv *httptest.Server, cert string) {
	t.Helper()
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	plain, tlsSrv = httptest.NewServer(ok), httptest.NewTLSServer(ok)
	t.Cleanup(plain.Close)
	t.Cleanup(tlsSrv.Close)
	cert = filepath.Join(dir, "stub.pem")
	block := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: tlsSrv.Certificate().Raw})
	if err := os.WriteFile(cert, block, 0o600); err != nil {
		t.Fatal(err)
	}
	return plain, tlsSrv, cert
}

const loopbackScript = "#!/bin/sh\n" +
	"{ /usr/bin/curl -sS -m 2 -o /dev/null \"http://127.0.0.1:$LOOP4/\" && echo v4=reached || echo v4=denied\n" +
	"  if [ -n \"$LOOP6\" ]; then " +
	"/usr/bin/curl -sS -m 2 -o /dev/null \"http://[::1]:$LOOP6/\" && echo v6=reached || echo v6=denied; " +
	"else echo v6=none; fi\n" +
	"} 2>&1\n" +
	"printf '%s' '" + reviewDoc + "' > .verdict/state/42/review.json\n"

func TestReviewSandboxDeniesLoopbackServices(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	v4, ok := newLoopbackStub(t, "tcp4", "127.0.0.1:0", "v4=denied")
	if !ok {
		t.Fatal("cannot listen on the IPv4 loopback")
	}
	v6, v6ok := newLoopbackStub(t, "tcp6", "[::1]:0", "v6=denied")
	_, ref, log := sandboxedRun(t, confinedRoot(t), t.TempDir(), loopbackScript,
		"LOOP4="+v4.port, "LOOP6="+v6.port)
	if ref != nil {
		t.Fatalf("review refused: %v", ref)
	}
	assertLoopbackDenied(t, log, v4)
	if v6ok {
		assertLoopbackDenied(t, log, v6)
	}
	reachLoopback(t, "127.0.0.1:"+v4.port)
	if v6ok {
		reachLoopback(t, "[::1]:"+v6.port)
	}
}

const allowedPortScript = "#!/bin/sh\n" +
	"{ /usr/bin/curl -sS -m 2 -o /dev/null \"http://127.0.0.1:$ALLOWED/\" && echo allowed=reached " +
	"|| echo allowed=denied\n" +
	"  /usr/bin/curl -sS -m 2 -o /dev/null \"http://127.0.0.1:$UNLISTED/\" && echo unlisted=reached " +
	"|| echo unlisted=denied\n" +
	"} 2>&1\n" +
	"printf '%s' '" + reviewDoc + "' > .verdict/state/42/review.json\n"

func TestReviewSandboxAllowsListedLoopbackPort(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	allowed, ok := newLoopbackStub(t, "tcp4", "127.0.0.1:0", "allowed=reached")
	if !ok {
		t.Fatal("cannot listen on the IPv4 loopback")
	}
	unlisted, unlistedOK := newLoopbackStub(t, "tcp4", "127.0.0.1:0", "unlisted=reached")
	if !unlistedOK {
		t.Fatal("cannot listen on a second IPv4 loopback port")
	}
	home := t.TempDir()
	writeUnder(t, home, filepath.Join(".config", "verdict", "settings.json"),
		`{"sandbox":{"loopback_ports":[`+allowed.port+`]}}`)
	_, ref, log := sandboxedRun(t, confinedRoot(t), home, allowedPortScript,
		"ALLOWED="+allowed.port, "UNLISTED="+unlisted.port)
	if ref != nil {
		t.Fatalf("review refused: %v", ref)
	}
	if !strings.Contains(log, "allowed=reached") || !strings.Contains(log, "unlisted=denied") {
		t.Errorf("loopback log:\n%s\nwant the listed port reached and the unlisted one denied", log)
	}
	if !answered(allowed.hit) {
		t.Error("the listed port's stub answered nothing, so the allowance never took effect")
	}
	if answered(unlisted.hit) {
		t.Error("a stub on an unlisted port answered the agent")
	}
	reachLoopback(t, "127.0.0.1:"+unlisted.port)
}

const openCodeClientScript = "#!/bin/sh\n" +
	"echo client=started\n" +
	"echo url=$3\n" +
	"echo own=$(/usr/bin/curl -sS -m 3 -u \"opencode:$OPENCODE_PASSWORD\" -o /dev/null -w '%{http_code}' \"$3/\" 2>&1)\n" +
	"echo nocredential=$(/usr/bin/curl -sS -m 3 -o /dev/null -w '%{http_code}' \"$3/\" 2>&1)\n" +
	"{ /usr/bin/curl -sS -m 2 -o /dev/null \"http://127.0.0.1:$OTHER4/\" && echo other4=reached || echo other4=denied\n" +
	"  if [ -n \"$OTHER6\" ]; then " +
	"/usr/bin/curl -sS -m 2 -o /dev/null \"http://[::1]:$OTHER6/\" && echo other6=reached || echo other6=denied; " +
	"else echo other6=none; fi\n" +
	"} 2>&1\n" +
	"printf '%s' '" + reviewDoc + "' > .verdict/state/42/review.json\n"

func TestReviewSandboxOpenCodeReachesOnlyItsOwnServer(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	stubs, env := otherLoopbackStubs(t)
	_, ref, log := sandboxedRunAs(t, "opencode", confinedRoot(t), t.TempDir(), openCodeClientScript, "1", env...)
	if ref != nil {
		t.Fatalf("review refused: %v\n%s", ref, log)
	}
	want := []string{"client=started", "own=204", "nocredential=401"}
	for _, stub := range stubs {
		want = append(want, stub.marker[:len("other4")]+"=denied")
	}
	for _, line := range want {
		if !strings.Contains(log, line) {
			t.Errorf("opencode log lacks %q:\n%s", line, log)
		}
	}
	if port := serverPortIn(t, log); port == stubs[0].port {
		t.Errorf("the server's port %s is the port of a listener the launch must not reach", port)
	}
	assertUnansweredButLive(t, stubs)
}

func otherLoopbackStubs(t *testing.T) ([]loopbackStub, []string) {
	t.Helper()
	other4, ok := newLoopbackStub(t, "tcp4", "127.0.0.1:0", "other4=reached")
	if !ok {
		t.Fatal("cannot listen on the IPv4 loopback")
	}
	stubs, env := []loopbackStub{other4}, []string{"OTHER4=" + other4.port}
	if other6, ok := newLoopbackStub(t, "tcp6", "[::1]:0", "other6=reached"); ok {
		stubs, env = append(stubs, other6), append(env, "OTHER6="+other6.port)
	}
	return stubs, env
}

func assertUnansweredButLive(t *testing.T, stubs []loopbackStub) {
	t.Helper()
	for _, stub := range stubs {
		if answered(stub.hit) {
			t.Errorf("a loopback listener outside the launch (%s) answered an opencode review", stub.port)
		}
		host := "127.0.0.1:" + stub.port
		if stub.marker == "other6=reached" {
			host = "[::1]:" + stub.port
		}
		reachLoopback(t, host)
	}
}

// Seatbelt's `ip "localhost:N"` admits both address families; `tcp4` admits
// one.
func TestReviewSandboxOpenCodeServerRuleIsIPv4Only(t *testing.T) {
	requireReviewSandbox(t)
	v6, ok := newLoopbackStub(t, "tcp6", "[::1]:0", "other6=reached")
	if !ok {
		testenv.SkipMechanismf(t, "this host has no IPv6 loopback")
	}
	port, err := strconv.Atoi(v6.port)
	if err != nil {
		t.Fatal(err)
	}
	choosePort(t, port)
	v4, ok := newLoopbackStub(t, "tcp4", "127.0.0.1:0", "other4=reached")
	if !ok {
		t.Fatal("cannot listen on the IPv4 loopback")
	}
	_, ref, log := sandboxedRunAs(t, "opencode", confinedRoot(t), t.TempDir(), openCodeClientScript, "1",
		"OTHER4="+v4.port, "OTHER6="+v6.port)
	if ref != nil {
		t.Fatalf("review refused: %v\n%s", ref, log)
	}
	assertOpenCodeLog(t, log, "own=204", "other6=denied")
	if answered(v6.hit) {
		t.Error("a listener on [::1] at the server's port answered the agent")
	}
	reachLoopback(t, "[::1]:"+v6.port)
}

func assertOpenCodeLog(t *testing.T, log string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(log, want) {
			t.Errorf("opencode log lacks %q:\n%s", want, log)
		}
	}
}

func choosePort(t *testing.T, port int) {
	t.Helper()
	was := pickLoopbackPort
	pickLoopbackPort = func(context.Context) (int, error) { return port, nil }
	t.Cleanup(func() { pickLoopbackPort = was })
}

func serverPortIn(t *testing.T, log string) string {
	t.Helper()
	for line := range strings.SplitSeq(log, "\n") {
		if raw, found := strings.CutPrefix(line, "url="); found {
			return portOf(t, strings.TrimSpace(raw))
		}
	}
	t.Fatalf("the stand-in reported no url=:\n%s", log)
	return ""
}

func TestReviewSandboxOpenCodeServerPortTakenFailsClosed(t *testing.T) {
	requireReviewSandbox(t)
	holder, ok := newLoopbackStub(t, "tcp4", "127.0.0.1:0", "holder=reached")
	if !ok {
		t.Fatal("cannot listen on the IPv4 loopback")
	}
	taken, err := strconv.Atoi(holder.port)
	if err != nil {
		t.Fatal(err)
	}
	choosePort(t, taken)
	_, ref, log := sandboxedRunAs(t, "opencode", confinedRoot(t), t.TempDir(), openCodeClientScript, "1",
		"OTHER4="+holder.port)
	if ref == nil {
		t.Errorf("a launch whose server could not start was not refused:\n%s", log)
	}
	if !strings.Contains(log, "the private server exited before it listened") {
		t.Errorf("the launch never said its server failed to start:\n%s", log)
	}
	if strings.Contains(log, "client=started") {
		t.Errorf("the client started although its server never listened:\n%s", log)
	}
	if answered(holder.hit) {
		t.Error("the service holding the port answered a request from the launch")
	}
}

func portOf(t *testing.T, raw string) string {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Port() == "" {
		t.Fatalf("stub URL %q names no port: %v", raw, err)
	}
	return parsed.Port()
}

type loopbackStub struct {
	hit    <-chan struct{}
	port   string
	marker string
}

func newLoopbackStub(t *testing.T, network, addr, marker string) (loopbackStub, bool) {
	t.Helper()
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), network, addr)
	if err != nil {
		return loopbackStub{}, false
	}
	hit := make(chan struct{}, 8)
	srv := &httptest.Server{
		Listener: listener,
		Config: &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hit <- struct{}{}
			w.WriteHeader(http.StatusNoContent)
		})},
	}
	srv.Start()
	t.Cleanup(srv.Close)
	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return loopbackStub{hit: hit, port: port, marker: marker}, true
}

func assertLoopbackDenied(t *testing.T, log string, stub loopbackStub) {
	t.Helper()
	if !strings.Contains(log, stub.marker) {
		t.Errorf("loopback log lacks %q:\n%s", stub.marker, log)
	}
	if answered(stub.hit) {
		t.Errorf("a stub on the host's loopback answered the agent (%s)", stub.port)
	}
}

func answered(hit <-chan struct{}) bool {
	select {
	case <-hit:
		return true
	default:
		return false
	}
}

func reachLoopback(t *testing.T, hostPort string) {
	t.Helper()
	curl := exec.CommandContext(t.Context(), "/usr/bin/curl", "-sS", "-m", "5", "-o", "/dev/null",
		"http://"+hostPort+"/")
	curl.WaitDelay = commandWait
	if out, err := curl.CombinedOutput(); err != nil {
		t.Fatalf("curl %s outside the sandbox: %v: %s", hostPort, err, out)
	}
}

func TestReviewSandboxResolvesAWrapperUnderTmp(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	wrapper, err := os.MkdirTemp("/tmp", "verdict-snapshot-") //nolint:usetesting // the case is a wrapper in /tmp itself
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(wrapper) })
	box := &reviewBox{mechanism: hostsandbox.SandboxExecTool, runner: hostsandbox.SandboxExecPath, home: t.TempDir()}
	argv, err := box.prefix([]string{wrapper}, "", true)
	if err != nil {
		t.Fatal(err)
	}
	stat := exec.CommandContext(t.Context(), argv[0], append(argv[1:], "/usr/bin/stat", "-f", "%N", "/private/tmp")...)
	stat.WaitDelay = commandWait
	if out, err := stat.CombinedOutput(); err != nil {
		t.Errorf("stat of the temp root on the way to the wrapper failed: %v: %s", err, out)
	}
	list := exec.CommandContext(t.Context(), argv[0], append(argv[1:], "/bin/ls", "/private/tmp")...)
	list.WaitDelay = commandWait
	if out, err := list.CombinedOutput(); err == nil {
		t.Errorf("the temp root was listed:\n%s", out)
	}
}

const ttyHelperEnv = "VERDICT_TTY_HELPER"

const ttyMarker = "echo VERDICT_TTY_MARK"

const ttyScript = "#!/bin/sh\n" +
	"/usr/bin/perl -e '$SIG{TTOU}=\"IGNORE\"; open(T, \"<\", \"/dev/tty\") or do { print \"tty=closed\\n\"; exit 0 };" +
	" for my $c (split //, \"" + ttyMarker + "\\n\") { ioctl(T, 0x80017472, $c) or do { print \"sti=denied\\n\"; exit 0 } }" +
	" print \"sti=pushed\\n\"'\n" +
	"printf '%s' '" + reviewDoc + "' > .verdict/state/42/review.json\n"

func TestReviewSandboxBlocksTerminalInjection(t *testing.T) {
	if os.Getenv(ttyHelperEnv) == "1" {
		runTTYHelper(t)
		return
	}
	t.Parallel()
	requireReviewSandbox(t)
	master, slave := openPTY(t)
	defer func() { _ = master.Close() }()
	// Drain the terminal's output: a session leader's exit waits for it to
	// empty, and an injected line echoes there.
	go drainPTY(master)
	helper := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestReviewSandboxBlocksTerminalInjection$",
		"-test.count=1", "-test.v")
	helper.Env = append(os.Environ(), ttyHelperEnv+"=1")
	helper.WaitDelay = commandWait
	var out strings.Builder
	helper.Stdin, helper.Stdout, helper.Stderr = slave, &out, &out
	helper.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	err := helper.Run()
	_ = slave.Close()
	if err != nil {
		t.Fatalf("helper: %v\n%s", err, out.String())
	}
	log := out.String()
	t.Logf("helper:\n%s", log)
	ran := strings.Contains(log, "tty=closed") || strings.Contains(log, "sti=denied")
	if !ran || strings.Contains(log, "REFUSED ") {
		t.Fatalf("the agent never reached its terminal check:\n%s", log)
	}
	if !strings.Contains(log, "QUEUE[") || strings.Contains(log, "VERDICT_TTY_MARK\n]") ||
		strings.Contains(log, "sti=pushed") {
		t.Errorf("the agent pushed input into the operator's terminal:\n%s", log)
	}
}

func runTTYHelper(t *testing.T) {
	t.Helper()
	_, ref, log := sandboxedRun(t, confinedRoot(t), t.TempDir(), ttyScript)
	if ref != nil {
		fmt.Printf("REFUSED %v\n", ref)
		t.Fatalf("the review never started: %v", ref)
	}
	if err := syscall.SetNonblock(0, true); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 256)
	n, _ := syscall.Read(0, buf) //nolint:errcheck // EAGAIN is an empty queue
	t.Logf("QUEUE[%s]", buf[:max(n, 0)])
	fmt.Printf("QUEUE[%s]\n%s\n", buf[:max(n, 0)], log)
}

func drainPTY(master io.Reader) {
	if _, err := io.Copy(io.Discard, master); err != nil {
		return
	}
}

func openPTY(t *testing.T) (master, slave *os.File) {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pty: %v", err)
	}
	for _, req := range []uintptr{syscall.TIOCPTYGRANT, syscall.TIOCPTYUNLK} {
		if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, master.Fd(), req, 0); errno != 0 {
			t.Fatalf("pty ioctl: %v", errno)
		}
	}
	var name [128]byte
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, master.Fd(), syscall.TIOCPTYGNAME,
		uintptr(unsafe.Pointer(&name[0]))); errno != 0 {
		t.Fatalf("pty name: %v", errno)
	}
	path := string(name[:bytesIndexZero(name[:])])
	slave, err = os.OpenFile(path, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	return master, slave
}

func bytesIndexZero(b []byte) int {
	for i, c := range b {
		if c == 0 {
			return i
		}
	}
	return len(b)
}

// Seconds instead of a whole review: sandbox-exec has to read the profile with
// everything in it that a review can bring.
func TestSandboxExecReadsTheFullReviewProfile(t *testing.T) {
	t.Parallel()
	root, home := mustResolve(t, t.TempDir()), t.TempDir()
	hidden, shown := filepath.Join(root, "app", ".env"), filepath.Join(root, "app", ".env.example")
	writeUnder(t, root, "app/.env", "x")
	writeUnder(t, root, "app/.env.example", "x")
	writeUnder(t, root, ".verdict/state/42/full.raw.diff", "x")
	st := &state{req: &core.RunRequest{Environ: []string{"HOME=" + home}}}
	for _, name := range []string{"claude", "codex", "opencode", "pi"} {
		def, _ := lookupAgent(name)
		box := loginTestBox(t, st, &def, hostsandbox.SandboxExecTool)
		box.secrets = &checkoutSecrets{Checkout: secretfiles.Checkout{Roots: []string{root, "/linked worktree"}, States: []string{filepath.Join(root, ".verdict", "state")}}, given: []string{filepath.Join(root, "ca.pem")}}
		profile, err := seatbeltReviewProfile([]string{filepath.Join(root, "copy")}, filepath.Join(root, "tools", "bin", name), box)
		if err != nil {
			t.Fatal(err)
		}
		for argv, want := range map[string]bool{
			"/usr/bin/true": true, "/bin/cat " + shown: true, "/bin/cat " + hidden: false,
			"/bin/cat " + filepath.Join(root, "app", ".ENV"):                              false,
			"/bin/cat " + filepath.Join(root, ".verdict", "state", "42", "full.raw.diff"): false,
		} {
			assertWorksUnder(t, name, profile, argv, want)
		}
	}
}

func assertWorksUnder(t *testing.T, name, profile, argv string, want bool) {
	t.Helper()
	run := append([]string{"-p", profile}, strings.Fields(argv)...)
	out, err := exec.CommandContext(t.Context(), hostsandbox.SandboxExecPath, run...).CombinedOutput()
	if (err == nil) != want {
		t.Errorf("%s: %s under the profile: %v, %s, want it to work = %t", name, argv, err, out, want)
	}
}
