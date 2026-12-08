//go:build darwin || linux

package run

import (
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/testenv"
)

// requireOwnNetwork skips where no review sandbox has a network of its own.
// CI's Linux lane may not skip: a lane that did would report the boundary
// proven without running it.
func requireOwnNetwork(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("only the Linux review sandbox has a network namespace of its own")
	}
	probe := exec.CommandContext(t.Context(), "bwrap", "--ro-bind", "/", "/", "--dev", "/dev",
		"--proc", "/proc", "--unshare-pid", "--unshare-net", "true")
	probe.WaitDelay = time.Second
	if out, err := probe.CombinedOutput(); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("CI cannot create the network namespace: %v: %s", err, out)
		}
		testenv.SkipMechanismf(t, "bubblewrap cannot create a network namespace here: %v: %s", err, out)
	}
}

// bannerListener answers every connection with banner.
func bannerListener(t *testing.T, network, address, banner string) net.Listener {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), network, address)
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
			_, _ = io.WriteString(conn, banner) //nolint:errcheck // the dialer asserts what arrives
			_ = conn.Close()
		}
	}()
	return ln
}

// upstreamTo is the operator's own egress proxy, which sends every CONNECT to
// the stub provider: verdict must chain through it, and the suite stays
// offline.
func upstreamTo(t *testing.T, provider string, asked chan<- string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked <- r.Method + " " + r.Host
		up, err := (&net.Dialer{}).DialContext(r.Context(), "tcp", provider)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer func() { _ = up.Close() }()
		conn, buffered, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = io.WriteString(conn, "HTTP/1.1 200 Connection established\r\n\r\n") //nolint:errcheck // the client asserts
		go func() { _, _ = io.Copy(up, buffered) }()                               //nolint:errcheck // a tunnel ends any way
		_, _ = io.Copy(conn, up)                                                   //nolint:errcheck // as above
	}))
	t.Cleanup(server.Close)
	return server
}

// assertReached checks what the stand-in agent reported from inside.
func assertReached(t *testing.T, log string) {
	t.Helper()
	for _, want := range []string{
		"abstract=unreachable", "loopback=unreachable", "listed=reached listed-service",
		"provider=200 stub-provider", "stranger=failed",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("the agent's log lacks %q:\n%s", want, log)
		}
	}
}

// assertAsked proves want is the one thing that left the machine.
func assertAsked(t *testing.T, asked <-chan string, want string) {
	t.Helper()
	select {
	case got := <-asked:
		if got != want {
			t.Errorf("the operator's proxy was asked %q, want %q", got, want)
		}
	case <-time.After(15 * time.Second):
		t.Fatalf("the operator's proxy was never asked %q", want)
	}
	if len(asked) != 0 {
		t.Errorf("the operator's proxy was also asked %q: a refused host left the machine", <-asked)
	}
}

// TestLinuxReviewHasItsOwnNetwork is the boundary itself: from inside a real
// review launch, an abstract-namespace socket and a loopback service of the
// host are unreachable, a listed loopback port still answers, TLS to the
// agent's provider completes through verdict's proxy, and any other host is
// refused and named in a warning.
func TestLinuxReviewHasItsOwnNetwork(t *testing.T) {
	t.Parallel()
	requireOwnNetwork(t)
	probe := probeReview(t, "")
	assertReached(t, probe.log)
	assertWarning(t, probe.warnings, "stranger.example:443")
	assertAsked(t, probe.asked, "CONNECT api.anthropic.com:443")
}

// probedReview is what one probing launch reported, warned, and asked the
// operator's proxy.
type probedReview struct {
	asked    <-chan string
	log      string
	warnings []string
}

// probeReview runs the stand-in agent as a real review launch. sandboxSettings
// are further members of the settings file's sandbox object.
func probeReview(t *testing.T, sandboxSettings string, env ...string) probedReview {
	t.Helper()
	return probeReviewAs(t, "pi", visibleTempDir(t), sandboxSettings, env...)
}

// probeReviewAs is probeReview as another row, under the home the caller
// planted.
func probeReviewAs(t *testing.T, name, home, sandboxSettings string, env ...string) probedReview {
	t.Helper()
	abstract := "@verdict-test-" + strconv.Itoa(os.Getpid()) + "-" + filepath.Base(t.TempDir()) + "-" + t.Name()
	bannerListener(t, "unix", abstract, "host-abstract")
	unlisted := bannerListener(t, "tcp", "127.0.0.1:0", "host-loopback")
	listed := bannerListener(t, "tcp", "127.0.0.1:0", "listed-service")
	_, listedPort, err := net.SplitHostPort(listed.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	provider := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "stub-provider") //nolint:errcheck // the agent reports what arrives
	}))
	t.Cleanup(provider.Close)
	asked := make(chan string, 16)
	upstream := upstreamTo(t, provider.Listener.Addr().String(), asked)

	writeUnder(t, home, filepath.Join(".config", "verdict", "settings.json"),
		`{"sandbox":{"loopback_ports":[`+listedPort+`]`+sandboxSettings+`}}`)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	agent := filepath.Join(visibleTempDir(t), name)
	if err := os.Symlink(self, agent); err != nil {
		t.Fatal(err)
	}
	host := &capturedHost{}
	req := request(confinedRoot(t), host)
	req.Agent, req.AllowAgentShell = name, true
	req.LookPath = hostLook(agent)
	req.Environ = append(req.Environ, "HOME="+home, "PATH="+os.Getenv("PATH"),
		"HTTPS_PROXY="+upstream.URL,
		envProbeAbstract+"="+abstract,
		envProbeLoopback+"="+unlisted.Addr().String(),
		envProbeListed+"=127.0.0.1:"+listedPort,
		envProbeCA+"="+string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: provider.Certificate().Raw})))
	req.Environ = append(req.Environ, env...)

	resp, ref := Run(t.Context(), req)
	if ref != nil {
		t.Fatalf("the probing review was refused: %v\n%s", ref, host.output())
	}
	return probedReview{asked: asked, log: host.output(), warnings: resp.Warnings}
}
