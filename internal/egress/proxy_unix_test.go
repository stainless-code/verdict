//go:build unix

package egress_test

import (
	"bufio"
	"encoding/base64"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stainless-code/verdict/internal/egress"
)

const banner = "banner\n"

func portOf(t *testing.T, ln net.Listener) int {
	t.Helper()
	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("%v is not a TCP address", ln.Addr())
	}
	return addr.Port
}

// service listens on host loopback and greets every connection.
func service(t *testing.T) (address string, port int) {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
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
	return ln.Addr().String(), portOf(t, ln)
}

// operator is the operator's own proxy: it records what it was asked and
// greets every tunnel it opens.
type operator struct {
	address string
	asked   []string
	mu      sync.Mutex
}

func startOperator(t *testing.T) *operator {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	o := &operator{address: ln.Addr().String()}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		o.mu.Lock()
		o.asked = append(o.asked, strings.TrimSpace(r.Method+" "+r.Host+" "+r.Header.Get("Proxy-Authorization")))
		o.mu.Unlock()
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = io.WriteString(conn, "HTTP/1.1 200 Connection established\r\n\r\n"+banner) //nolint:errcheck // as above
	})}
	go func() { _ = server.Serve(ln) }() //nolint:errcheck // ends when the cleanup closes it
	t.Cleanup(func() { _ = server.Close() })
	return o
}

func (o *operator) requests() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Clone(o.asked)
}

func start(t *testing.T, cfg egress.Config) *egress.Proxy {
	t.Helper()
	tune := egress.Defaults()
	tune.Resolver = resolving(nil)
	return startTuned(t, cfg, tune)
}

func startTuned(t *testing.T, cfg egress.Config, tune egress.Tuning) *egress.Proxy {
	t.Helper()
	proxy, err := egress.StartTuned(t.Context(), cfg, tune)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = proxy.Close() })
	return proxy
}

func basic(password string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte("verdict:"+password))
}

// ask sends one request to the proxy and returns its status and the stream
// behind the answer.
func ask(t *testing.T, proxy *egress.Proxy, method, target, auth string) (int, *bufio.Reader) {
	t.Helper()
	conn, err := (&net.Dialer{}).DialContext(t.Context(), "unix", proxy.Socket())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	host, line := target, target
	if method != http.MethodConnect {
		line = "http://" + target + "/"
	}
	request := method + " " + line + " HTTP/1.1\r\nHost: " + host + "\r\n"
	if auth != "" {
		request += "Proxy-Authorization: " + auth + "\r\n"
	}
	if _, err := io.WriteString(conn, request+"\r\n"); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	resp, err := http.ReadResponse(reader, &http.Request{Method: method})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode, reader
}

func connect(t *testing.T, proxy *egress.Proxy, target string) (status int, got string) {
	t.Helper()
	status, reader := ask(t, proxy, http.MethodConnect, target, basic(proxy.Token()))
	if status == http.StatusOK {
		got, _ = reader.ReadString('\n') //nolint:errcheck // a short read fails the caller's comparison
	}
	return status, got
}

// TestProxyNeedsTheLaunchToken: a sibling launch can open the socket file, so
// only the token tells them apart.
func TestProxyNeedsTheLaunchToken(t *testing.T) {
	t.Parallel()
	operator := startOperator(t)
	cfg := egress.Config{Allow: []string{"provider.test:443"}, Env: []string{"HTTPS_PROXY=http://" + operator.address}}
	proxy, sibling := start(t, cfg), start(t, cfg)
	if proxy.Token() == sibling.Token() || len(proxy.Token()) < 20 {
		t.Fatalf("tokens %q and %q are not one secret per launch", proxy.Token(), sibling.Token())
	}
	for name, auth := range map[string]string{
		"no credentials": "", "a wrong token": basic("guess"), "a sibling's token": basic(sibling.Token()),
		"the bare token": proxy.Token(),
	} {
		if status, _ := ask(t, proxy, http.MethodConnect, "provider.test:443", auth); status != http.StatusProxyAuthRequired {
			t.Errorf("%s = %d, want 407", name, status)
		}
	}
	if asked := operator.requests(); len(asked) != 0 {
		t.Errorf("an unauthenticated request left the host: %q", asked)
	}
	if refused := proxy.Refused(); len(refused) != 0 {
		t.Errorf("refused = %q, want an unauthenticated caller to write nothing into the warning", refused)
	}
}

// wantStatus asks for each target and wants the same answer.
func wantStatus(t *testing.T, proxy *egress.Proxy, status int, targets ...string) {
	t.Helper()
	for _, target := range targets {
		if got, _ := connect(t, proxy, target); got != status {
			t.Errorf("CONNECT %s = %d, want %d", target, got, status)
		}
	}
}

// wantBanner asks for each target and wants a tunnel that carries the greeting.
func wantBanner(t *testing.T, proxy *egress.Proxy, targets ...string) {
	t.Helper()
	for _, target := range targets {
		if status, got := connect(t, proxy, target); status != http.StatusOK || got != banner {
			t.Errorf("CONNECT %s = %d %q, want the tunnel", target, status, got)
		}
	}
}

// TestProxyTunnelsOnlyAllowedHosts: one entry opens one host and port.
func TestProxyTunnelsOnlyAllowedHosts(t *testing.T) {
	t.Parallel()
	operator := startOperator(t)
	proxy := start(t, egress.Config{
		Allow: []string{"provider.test:443"}, Env: []string{"HTTPS_PROXY=http://" + operator.address},
	})
	wantBanner(t, proxy, "provider.test:443", "PROVIDER.test.:443")
	denied := []string{
		"provider.test:8443", "other.test:443", "api.provider.test:443", "provider.test.evil.test:443",
		"169.254.169.254:80", "[fe80::1]:443", "0.0.0.0:443",
	}
	wantStatus(t, proxy, http.StatusForbidden, append(denied, "other.test:443")...)
	if status, _ := ask(t, proxy, http.MethodGet, "provider.test", basic(proxy.Token())); status != http.StatusMethodNotAllowed {
		t.Errorf("a plain-HTTP forward = %d, want 405", status)
	}
	want := []string{"CONNECT provider.test:443", "CONNECT provider.test:443"}
	if got := operator.requests(); !slices.Equal(got, want) {
		t.Errorf("left the host: %q, want %q", got, want)
	}
	if got := proxy.Refused(); !slices.Equal(got, append(denied, "provider.test")) {
		t.Errorf("refused = %q, want each destination once, in order", got)
	}
}

// TestProxyReachesOnlyListedLoopbackPorts: the allowlist cannot name host
// loopback; the port list is the one way to it.
func TestProxyReachesOnlyListedLoopbackPorts(t *testing.T) {
	t.Parallel()
	_, listed := service(t)
	other, otherPort := service(t)
	unlisted := ":" + strconv.Itoa(otherPort)
	proxy := start(t, egress.Config{
		Allow:         []string{other, "localhost" + unlisted},
		LoopbackPorts: []int{listed},
	})
	port := ":" + strconv.Itoa(listed)
	wantBanner(t, proxy, "localhost"+port, "127.0.0.1"+port, "[::1]"+port)
	wantStatus(t, proxy, http.StatusForbidden,
		"localhost"+unlisted, "127.0.0.1"+unlisted, "127.1.2.3"+unlisted, "[::ffff:127.0.0.1]"+unlisted)
}

// TestProxyChainsTheOperatorsProxy: the agent can no longer reach it, so the
// host side carries their egress through it, credentials and all.
func TestProxyChainsTheOperatorsProxy(t *testing.T) {
	t.Parallel()
	operator, ignored := startOperator(t), startOperator(t)
	proxy := start(t, egress.Config{
		Allow: []string{"provider.test:443"},
		Env: []string{
			"HTTPS_PROXY=http://" + ignored.address,
			"https_proxy=http://me:secret@" + operator.address,
		},
	})
	if status, got := connect(t, proxy, "provider.test:443"); status != http.StatusOK || got != banner {
		t.Fatalf("CONNECT through the operator's proxy = %d %q", status, got)
	}
	want := []string{"CONNECT provider.test:443 Basic " + base64.StdEncoding.EncodeToString([]byte("me:secret"))}
	if got := operator.requests(); !slices.Equal(got, want) {
		t.Errorf("the operator's proxy saw %q, want %q", got, want)
	}
	if got := ignored.requests(); len(got) != 0 {
		t.Errorf("the lower-case variable did not win: %q", got)
	}
}

// TestProxyAnswersAnUnreachableHost keeps a failed dial from reading as a
// refusal.
func TestProxyAnswersAnUnreachableHost(t *testing.T) {
	t.Parallel()
	closed, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := closed.Addr().String()
	_ = closed.Close()
	proxy := start(t, egress.Config{Allow: []string{"provider.test:443"}, Env: []string{"HTTPS_PROXY=" + address}})
	if status, _ := connect(t, proxy, "provider.test:443"); status != http.StatusBadGateway {
		t.Errorf("CONNECT with the operator's proxy down = %d, want 502", status)
	}
	if refused := proxy.Refused(); len(refused) != 0 {
		t.Errorf("refused = %q, want none for an allowed host", refused)
	}
}

// TestProxyBoundsWhatAnAgentWritesIntoTheWarning: the destination is agent
// text the operator reads.
func TestProxyBoundsWhatAnAgentWritesIntoTheWarning(t *testing.T) {
	t.Parallel()
	proxy := start(t, egress.Config{})
	connect(t, proxy, "run;this.test:443")
	for i := range 40 {
		connect(t, proxy, "h"+strconv.Itoa(i)+".test:443")
	}
	refused := proxy.Refused()
	if len(refused) != 32 || refused[0] != "(an unprintable host)" || refused[1] != "h0.test:443" {
		t.Errorf("refused = %d entries starting %q, want 32 with the odd one masked", len(refused), refused[:2])
	}
}

// TestStartRefusesAProxyItCannotChain: running without it would send the
// review's traffic around the operator's egress control.
func TestStartRefusesAProxyItCannotChain(t *testing.T) {
	t.Parallel()
	_, err := egress.Start(t.Context(), egress.Config{Env: []string{"ALL_PROXY=socks5://me:secret@proxy.test:1080"}})
	if err == nil || !strings.Contains(err.Error(), "ALL_PROXY must name an http or https proxy") {
		t.Fatalf("Start = %v, want a refusal naming the variable", err)
	}
	if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "proxy.test") {
		t.Errorf("the refusal quotes the operator's value: %v", err)
	}
}

// holding is a loopback service that accepts and then says nothing.
func holding(t *testing.T) int {
	t.Helper()
	held, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = held.Close() })
	return portOf(t, held)
}

// TestCloseEndsTunnelsAndRemovesTheSocket: nothing a launch opened outlives
// it.
func TestCloseEndsTunnelsAndRemovesTheSocket(t *testing.T) {
	t.Parallel()
	port := holding(t)
	proxy := start(t, egress.Config{LoopbackPorts: []int{port}})
	dir := filepath.Dir(proxy.Socket())
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("socket directory = %v, %v; want it private", info, err)
	}
	status, reader := ask(t, proxy, http.MethodConnect, "localhost:"+strconv.Itoa(port), basic(proxy.Token()))
	if status != http.StatusOK {
		t.Fatalf("CONNECT = %d", status)
	}
	if err := proxy.Close(); err != nil {
		t.Fatalf("Close = %v", err)
	}
	if _, err := reader.ReadByte(); err == nil {
		t.Error("the tunnel stayed open after Close")
	}
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the socket directory survived Close: %v", err)
	}
}
