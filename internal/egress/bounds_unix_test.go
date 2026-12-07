//go:build unix

package egress_test

import (
	"bufio"
	"errors"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/egress"
)

// prompt is how long a bounded operation may take before it counts as hung,
// far under every timeout the proxy arms.
const prompt = 5 * time.Second

// send writes request to the proxy over a connection that gives up after
// prompt.
func send(t *testing.T, proxy *egress.Proxy, request string) *bufio.Reader {
	t.Helper()
	conn, err := (&net.Dialer{}).DialContext(t.Context(), "unix", proxy.Socket())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := conn.SetDeadline(time.Now().Add(prompt)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(conn, request); err != nil {
		t.Fatal(err)
	}
	return bufio.NewReader(conn)
}

// wantHangUp wants status and then the end of the connection.
func wantHangUp(t *testing.T, name string, reader *bufio.Reader, status int) {
	t.Helper()
	resp, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Errorf("%s: no answer: %v", name, err)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != status || !resp.Close {
		t.Errorf("%s = %d, close %v; want %d and Connection: close", name, resp.StatusCode, resp.Close, status)
	}
	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		t.Errorf("%s: %v", name, err)
	}
	if _, err := reader.ReadByte(); !errors.Is(err, io.EOF) {
		t.Errorf("%s: the connection stayed open: %v", name, err)
	}
}

// TestProxyHangsUpOnEveryRefusal: a request body that never arrives must not
// hold the connection, so no answer waits for one.
func TestProxyHangsUpOnEveryRefusal(t *testing.T) {
	t.Parallel()
	proxy := start(t, egress.Config{})
	const stalled = " HTTP/1.1\r\nHost: a.test\r\nContent-Length: 10000\r\n"
	auth := "Proxy-Authorization: " + basic(proxy.Token()) + "\r\n"
	for name, tc := range map[string]struct {
		request string
		status  int
	}{
		"a stalled POST without a token": {"POST http://a.test/" + stalled + "\r\n", http.StatusProxyAuthRequired},
		"a stalled chunked CONNECT": {
			"CONNECT a.test:443 HTTP/1.1\r\nHost: a.test:443\r\nTransfer-Encoding: chunked\r\n\r\n",
			http.StatusProxyAuthRequired,
		},
		"a stalled OPTIONS *":          {"OPTIONS *" + stalled + "\r\n", http.StatusProxyAuthRequired},
		"a stalled plain-HTTP POST":    {"POST http://a.test/" + stalled + auth + "\r\n", http.StatusMethodNotAllowed},
		"a stalled unlisted CONNECT":   {"CONNECT a.test:443" + stalled + auth + "\r\n", http.StatusForbidden},
		"an ordinary unlisted CONNECT": {"CONNECT a.test:443 HTTP/1.1\r\nHost: a.test:443\r\n" + auth + "\r\n", http.StatusForbidden},
	} {
		wantHangUp(t, name, send(t, proxy, tc.request), tc.status)
	}
}

// silent is an operator's proxy that reads the tunnel request and never
// answers it.
func silent(t *testing.T) (address string, asked <-chan struct{}) {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	read := make(chan struct{})
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		if _, err := bufio.NewReader(conn).ReadString('\n'); err != nil {
			return
		}
		close(read)
		_, _ = io.Copy(io.Discard, conn) //nolint:errcheck // held until the proxy hangs up
	}()
	return ln.Addr().String(), read
}

// wantCloses closes the proxy and fails when that waits on anything.
func wantCloses(t *testing.T, proxy *egress.Proxy) {
	t.Helper()
	closed := make(chan error, 1)
	go func() { closed <- proxy.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Errorf("Close = %v", err)
		}
	case <-time.After(prompt):
		t.Fatalf("Close was still waiting after %v", prompt)
	}
}

// TestCloseDoesNotWaitForARequestInFlight: a request that declares a body
// stops net/http noticing its client is gone, so only the proxy's own context
// can end what it is waiting on.
func TestCloseDoesNotWaitForARequestInFlight(t *testing.T) {
	t.Parallel()
	operator, asked := silent(t)
	proxy := start(t, egress.Config{Allow: []string{"provider.test:443"}, Env: []string{"HTTPS_PROXY=" + operator}})
	send(t, proxy, "CONNECT provider.test:443 HTTP/1.1\r\nHost: provider.test:443\r\nContent-Length: 1\r\n"+
		"Proxy-Authorization: "+basic(proxy.Token())+"\r\n\r\n")
	select {
	case <-asked:
	case <-time.After(prompt):
		t.Fatal("the proxy never asked the operator's proxy")
	}
	wantCloses(t, proxy)
}

// TestProxyRefusesAddressesTheListMayNotHold: the list is checked when it is
// read, and the proxy does not rely on that.
func TestProxyRefusesAddressesTheListMayNotHold(t *testing.T) {
	t.Parallel()
	operator := startOperator(t)
	_, port := service(t)
	suffix := ":" + strconv.Itoa(port)
	targets := []string{
		"0.0.0.0" + suffix, "[::]" + suffix, "x.localhost" + suffix, "ip6-localhost" + suffix,
		"ip6-loopback" + suffix, "localhost.localdomain" + suffix, "169.254.169.254:80", "[fe80::1]:443",
		"[64:ff9b::7f00:1]:443", "[fd00:ec2::254]:80",
	}
	proxy := start(t, egress.Config{
		Allow: targets, LoopbackPorts: []int{port}, Env: []string{"HTTPS_PROXY=" + operator.address},
	})
	wantStatus(t, proxy, http.StatusForbidden, targets...)
	if asked := operator.requests(); len(asked) != 0 {
		t.Errorf("left the host: %q", asked)
	}
}

// TestProxyMatchesAnAddressHoweverItIsSpelled: the entry and the request are
// read the same way.
func TestProxyMatchesAnAddressHoweverItIsSpelled(t *testing.T) {
	t.Parallel()
	entry, why := agentcatalog.EgressHost("2001:0DB8:0::1")
	if why != "" {
		t.Fatal(why)
	}
	operator := startOperator(t)
	proxy := start(t, egress.Config{Allow: []string{entry}, Env: []string{"HTTPS_PROXY=" + operator.address}})
	wantBanner(t, proxy, "[2001:db8::1]:443", "[2001:0db8:0:0:0:0:0:1]:443")
}

// TestProxyRefusesANameThatLeadsHome: the list names hosts and the lookup
// decides where they are, so the address is checked, directly and when the
// operator's proxy would carry the tunnel.
func TestProxyRefusesANameThatLeadsHome(t *testing.T) {
	t.Parallel()
	_, port := service(t)
	for name, addr := range map[string]string{
		"loopback": "127.0.0.1", "ipv6 loopback": "::1", "unspecified": "0.0.0.0", "mapped": "::ffff:127.0.0.1",
		"nat64": "64:ff9b::7f00:1", "metadata": "169.254.169.254", "ipv6 link-local": "fe80::1",
		"alibaba metadata": "100.100.100.200", "translated alibaba metadata": "64:ff9b::6464:64c8",
		"aws ipv6 metadata": "fd00:ec2::254", "shared address space": "100.64.0.1", "its far end": "100.127.255.254",
	} {
		operator := startOperator(t)
		wantNoWayHome(t, name, addr, port, nil)
		wantNoWayHome(t, name+" behind a proxy", addr, port, []string{"HTTPS_PROXY=http://" + operator.address})
		if asked := operator.requests(); len(asked) != 0 {
			t.Errorf("%s: the operator's proxy was asked to open it: %q", name, asked)
		}
	}
}

// wantNoWayHome lists a name that resolves to addr, on a port the launch also
// holds for loopback, and wants it refused and named.
func wantNoWayHome(t *testing.T, name, addr string, port int, env []string) {
	t.Helper()
	target := "rebind.test:" + strconv.Itoa(port)
	tune := egress.Defaults()
	tune.Resolver = resolving(map[string]string{"rebind.test": addr})
	proxy := startTuned(t, egress.Config{Allow: []string{target}, LoopbackPorts: []int{port}, Env: env}, tune)
	if status, _ := connect(t, proxy, target); status != http.StatusForbidden {
		t.Errorf("%s: CONNECT = %d, want 403", name, status)
	}
	if got := proxy.Refused(); !slices.Equal(got, []string{target}) {
		t.Errorf("%s: refused = %q, want the warning to name it", name, got)
	}
}

// TestProxyReachesTheOperatorsProxyByName: loopback is the operator's to name
// for their own proxy, where the agent cannot reach it.
func TestProxyReachesTheOperatorsProxyByName(t *testing.T) {
	t.Parallel()
	operator := startOperator(t)
	_, port, err := net.SplitHostPort(operator.address)
	if err != nil {
		t.Fatal(err)
	}
	// 0.0.0.0 reaches the same listener, so only the check keeps it closed.
	for addr, want := range map[string]int{"127.0.0.1": http.StatusOK, "0.0.0.0": http.StatusBadGateway} {
		tune := egress.Defaults()
		tune.Resolver = resolving(map[string]string{"corp-proxy.test": addr, "provider.test": "192.0.2.7"})
		proxy := startTuned(t, egress.Config{
			Allow: []string{"provider.test:443"}, Env: []string{"HTTPS_PROXY=http://corp-proxy.test:" + port},
		}, tune)
		if status, _ := connect(t, proxy, "provider.test:443"); status != want {
			t.Errorf("a proxy at %s: CONNECT = %d, want %d", addr, status, want)
		}
	}
}

// dialSocket is one connection to the proxy that has sent nothing.
func dialSocket(t *testing.T, proxy *egress.Proxy) net.Conn {
	t.Helper()
	conn, err := (&net.Dialer{}).DialContext(t.Context(), "unix", proxy.Socket())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := conn.SetDeadline(time.Now().Add(prompt)); err != nil {
		t.Fatal(err)
	}
	return conn
}

// served reports whether the proxy answered a request itself. One turned away
// may be hung up on before it has finished writing, which is not an answer.
func served(t *testing.T, proxy *egress.Proxy) bool {
	t.Helper()
	conn := dialSocket(t, proxy)
	defer func() { _ = conn.Close() }()
	const target = "provider.test:443"
	if _, err := io.WriteString(conn, "CONNECT "+target+" HTTP/1.1\r\nHost: "+target+"\r\n"+
		"Proxy-Authorization: "+basic(proxy.Token())+"\r\n\r\n"); err != nil {
		return false
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodConnect})
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusForbidden
}

// waitForASlot asks until a connection is served again.
func waitForASlot(t *testing.T, proxy *egress.Proxy) {
	t.Helper()
	for deadline := time.Now().Add(prompt); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if served(t, proxy) {
			return
		}
	}
	t.Error("a closed connection never gave its place back")
}

// TestProxyCapsTheConnectionsALaunchHolds: each one costs verdict
// descriptors, whether or not it ever says anything.
func TestProxyCapsTheConnectionsALaunchHolds(t *testing.T) {
	t.Parallel()
	tune := egress.Defaults()
	tune.MaxConns = 3
	proxy := startTuned(t, egress.Config{}, tune)
	held := []net.Conn{dialSocket(t, proxy), dialSocket(t, proxy), dialSocket(t, proxy)}
	wantHangUp(t, "the connection past the cap", bufio.NewReader(dialSocket(t, proxy)), http.StatusServiceUnavailable)
	if got := proxy.Overflowed(); got != 1 {
		t.Errorf("Overflowed = %d, want 1", got)
	}
	_ = held[0].Close()
	waitForASlot(t, proxy)
}

// TestProxyDefaultsToACap pins that Start bounds a launch at all.
func TestProxyDefaultsToACap(t *testing.T) {
	t.Parallel()
	if got := egress.Defaults(); got.MaxConns != 128 || got.Idle != 15*time.Minute {
		t.Errorf("defaults = %d connections, %v idle", got.MaxConns, got.Idle)
	}
}

// TestProxyEndsATunnelThatSaysNothing frees what an abandoned tunnel holds.
func TestProxyEndsATunnelThatSaysNothing(t *testing.T) {
	t.Parallel()
	port := holding(t)
	tune := egress.Defaults()
	tune.Idle = 50 * time.Millisecond
	proxy := startTuned(t, egress.Config{LoopbackPorts: []int{port}}, tune)
	target := "localhost:" + strconv.Itoa(port)
	reader := send(t, proxy, "CONNECT "+target+" HTTP/1.1\r\nHost: "+target+"\r\n"+
		"Proxy-Authorization: "+basic(proxy.Token())+"\r\n\r\n")
	resp, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT = %d", resp.StatusCode)
	}
	if _, err := reader.ReadByte(); !errors.Is(err, io.EOF) {
		t.Errorf("the silent tunnel stayed open: %v", err)
	}
}

// ticking is a loopback service that says one byte every tick, count times.
func ticking(t *testing.T, tick time.Duration, count int) int {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		tickOn(conn, tick, count)
	}()
	return portOf(t, ln)
}

func tickOn(conn net.Conn, tick time.Duration, count int) {
	for range count {
		time.Sleep(tick)
		if _, err := conn.Write([]byte(".")); err != nil {
			return
		}
	}
}

// TestProxyKeepsATunnelThatIsTalking: the bound is on silence, not on how long
// an answer streams, one direction included.
func TestProxyKeepsATunnelThatIsTalking(t *testing.T) {
	t.Parallel()
	const count = 40
	port := ticking(t, 25*time.Millisecond, count)
	tune := egress.Defaults()
	tune.Idle = 500 * time.Millisecond
	proxy := startTuned(t, egress.Config{LoopbackPorts: []int{port}}, tune)
	status, reader := ask(t, proxy, http.MethodConnect, "localhost:"+strconv.Itoa(port), basic(proxy.Token()))
	if status != http.StatusOK {
		t.Fatalf("CONNECT = %d", status)
	}
	got, err := io.ReadAll(reader)
	if err != nil || len(got) != count {
		t.Errorf("the stream carried %d bytes, %v; want %d", len(got), err, count)
	}
}

// ownAddress is an address of this machine's that is neither loopback nor
// link-local.
func ownAddress(t *testing.T) string {
	t.Helper()
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, addr := range addrs {
		if ip, ok := addr.(*net.IPNet); ok && ip.IP.IsGlobalUnicast() {
			return ip.IP.String()
		}
	}
	t.Skip("this host has no address beyond loopback and link-local")
	return ""
}

// TestProxyRefusesANameThatLeadsToThisMachinesAddress: a service bound to
// every interface answers there as it does on loopback.
func TestProxyRefusesANameThatLeadsToThisMachinesAddress(t *testing.T) {
	t.Parallel()
	addr := ownAddress(t)
	wantNoWayHome(t, "this machine", addr, 9, nil)
	operator := startOperator(t)
	wantNoWayHome(t, "this machine behind a proxy", addr, 9, []string{"HTTPS_PROXY=http://" + operator.address})
}
