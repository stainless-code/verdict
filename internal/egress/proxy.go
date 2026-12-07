// Package egress is the one way out of the Linux review sandbox, whose network
// namespace has no route anywhere: a CONNECT proxy on a unix socket on the
// host side, and a relay on the namespace's own loopback that carries the
// agent's connections to it. Nothing inside the sandbox is trusted — the relay
// holds nothing the agent does not — so the proxy alone decides what leaves.
//
// A user-mode network stack (slirp4netns, pasta) would not do: it gives the
// namespace a route, so a client that ignores the proxy variables reaches any
// host, and reaching a proxy on host loopback through it opens every other
// service listening there too.
package egress

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/jq"
)

// proxyUser is the user half of the launch's proxy credentials.
const proxyUser = "verdict"

const (
	dialTimeout   = 30 * time.Second
	headerTimeout = 30 * time.Second
	maxHeader     = 16 << 10
	// maxRefused bounds what a hostile agent can make the warning remember.
	maxRefused = 32
	// maxHost is the longest DNS name with a port.
	maxHost = 259
	// maxSocketPath is under the shortest sun_path among the hosts Go builds
	// for.
	maxSocketPath = 100
)

const (
	headerAuth  = "Proxy-Authorization"
	schemeHTTP  = "http"
	schemeHTTPS = "https"
	tlsPort     = "443"
	localhost   = "localhost"
	loopback4   = "127.0.0.1"
	loopback6   = "::1"
	opening     = "open the tunnel"
	established = "HTTP/1.1 200 Connection established\r\n\r\n"
)

// Config is what one launch may reach.
type Config struct {
	// Allow lists the hosts a CONNECT may name, each as host:port.
	Allow []string
	// LoopbackPorts are the host's own services the launch may reach.
	LoopbackPorts []int
	// Env is the operator's environment: their own egress proxy, which the
	// agent can no longer reach itself, is chained through here.
	Env []string
}

// opener makes one connection.
type opener func(context.Context) (net.Conn, error)

// Proxy serves one launch. Only its token opens it: sibling launches can see
// the same filesystem, where a unix socket is reachable whatever the network.
type Proxy struct {
	server   *http.Server
	upstream *upstream
	conns    map[net.Conn]struct{}
	dir      string
	socket   string
	token    string
	auth     []byte
	allow    []string
	ports    []int
	refused  []string
	handlers sync.WaitGroup
	mu       sync.Mutex
	closed   bool
}

// Start listens on a socket in a private directory of its own. The context
// bounds every connection the proxy makes.
func Start(ctx context.Context, cfg Config) (*Proxy, error) {
	up, err := operatorProxy(cfg.Env)
	if err != nil {
		return nil, err
	}
	token := rand.Text()
	dir, err := socketDir()
	if err != nil {
		return nil, err
	}
	p := &Proxy{
		upstream: up, conns: map[net.Conn]struct{}{}, dir: dir, socket: filepath.Join(dir, "s"),
		token: token, auth: []byte(basicAuth(proxyUser, token)),
		allow: slices.Clone(cfg.Allow), ports: slices.Clone(cfg.LoopbackPorts),
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, "unix", p.socket)
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, jq.Sealed("listen for the review's egress proxy", err)
	}
	p.server = &http.Server{
		Handler: p, ReadHeaderTimeout: headerTimeout, MaxHeaderBytes: maxHeader,
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	go func() { _ = p.server.Serve(ln) }() //nolint:errcheck // ends when Close closes the server
	return p, nil
}

// socketDir makes the socket's private directory, in /tmp when TMPDIR is too
// long a prefix for a socket address.
func socketDir() (string, error) {
	const pattern = "verdict-egress-*"
	dir, err := os.MkdirTemp("", pattern)
	if err == nil && len(dir)+len("/s") > maxSocketPath {
		_ = os.Remove(dir)
		dir, err = os.MkdirTemp("/tmp", pattern)
	}
	if err != nil {
		return "", jq.Sealed("create the review's egress proxy directory", err)
	}
	return dir, nil
}

// Socket is the proxy's socket on the host.
func (p *Proxy) Socket() string { return p.socket }

// Token is the password of the launch's proxy credentials.
func (p *Proxy) Token() string { return p.token }

// Refused lists the destinations the proxy turned away, in the order it first
// saw them.
func (p *Proxy) Refused() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.refused)
}

// Close ends every connection and removes the socket.
func (p *Proxy) Close() error {
	p.mu.Lock()
	p.closed = true
	for conn := range p.conns {
		_ = conn.Close()
	}
	p.mu.Unlock()
	err := p.server.Close()
	p.handlers.Wait()
	return errors.Join(err, os.RemoveAll(p.dir)) //nolint:wrapcheck // the caller only reports it
}

// ServeHTTP implements [http.Handler].
func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !p.enter() {
		return
	}
	defer p.handlers.Done()
	if subtle.ConstantTimeCompare([]byte(r.Header.Get(headerAuth)), p.auth) != 1 {
		w.Header().Set("Proxy-Authenticate", `Basic realm="verdict"`)
		http.Error(w, "verdict: this review's proxy needs its token", http.StatusProxyAuthRequired)
		return
	}
	if r.Method != http.MethodConnect {
		p.refuse(w, r.Host, http.StatusMethodNotAllowed, "verdict: this review's proxy tunnels HTTPS (CONNECT) only")
		return
	}
	dial, ok := p.route(r.Host)
	if !ok {
		p.refuse(w, r.Host, http.StatusForbidden, "verdict: this host is not on the review's egress allowlist")
		return
	}
	remote, err := dial(r.Context())
	if err != nil {
		http.Error(w, "verdict: could not connect to the destination", http.StatusBadGateway)
		return
	}
	p.tunnel(w, remote)
}

func (p *Proxy) enter() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return false
	}
	p.handlers.Add(1)
	return true
}

// refuse answers status and remembers the destination for the launch's
// warning.
func (p *Proxy) refuse(w http.ResponseWriter, target string, status int, why string) {
	p.mu.Lock()
	if shown := printableHost(target); len(p.refused) < maxRefused && !slices.Contains(p.refused, shown) {
		p.refused = append(p.refused, shown)
	}
	p.mu.Unlock()
	http.Error(w, why, status)
}

// printableHost keeps an agent-chosen destination from putting its own text
// into a warning the operator reads.
func printableHost(target string) string {
	odd := func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && !strings.ContainsRune(".-_:[]", r)
	}
	if target == "" || len(target) > maxHost || strings.ContainsFunc(target, odd) {
		return "(an unprintable host)"
	}
	return target
}

// route names how to connect to a CONNECT target, false when the launch may
// not.
func (p *Proxy) route(target string) (opener, bool) {
	host, port, err := net.SplitHostPort(target)
	if err != nil {
		return nil, false
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if ip := net.ParseIP(host); host == localhost || ip != nil && ip.IsLoopback() {
		return p.loopbackRoute(port)
	}
	address := net.JoinHostPort(host, port)
	if !slices.Contains(p.allow, address) {
		return nil, false
	}
	return func(ctx context.Context) (net.Conn, error) { return p.upstream.dial(ctx, address) }, true
}

// loopbackRoute opens the host's own loopback for a listed port alone.
func (p *Proxy) loopbackRoute(port string) (opener, bool) {
	n, err := strconv.Atoi(port)
	if err != nil || !slices.Contains(p.ports, n) {
		return nil, false
	}
	return func(ctx context.Context) (net.Conn, error) { return dialLoopback(ctx, port) }, true
}

// dialLoopback reaches a listed service on whichever loopback address it
// listens on.
func dialLoopback(ctx context.Context, port string) (net.Conn, error) {
	var failures []error
	for _, host := range []string{loopback4, loopback6} {
		conn, err := (&net.Dialer{Timeout: dialTimeout}).DialContext(ctx, "tcp", net.JoinHostPort(host, port))
		if err == nil {
			return conn, nil
		}
		failures = append(failures, err)
	}
	return nil, errors.Join(failures...) //nolint:wrapcheck // only the failure itself is read
}

func (p *Proxy) tunnel(w http.ResponseWriter, remote net.Conn) {
	defer p.forget(remote)
	if !p.track(remote) {
		return
	}
	client, buffered, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	defer p.forget(client)
	if !p.track(client) {
		return
	}
	// The server's read deadline for the header is still armed.
	if err := client.SetDeadline(time.Time{}); err != nil {
		return
	}
	if _, err := io.WriteString(client, established); err != nil {
		return
	}
	splice(client, buffered, remote)
}

func (p *Proxy) track(conn net.Conn) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return false
	}
	p.conns[conn] = struct{}{}
	return true
}

func (p *Proxy) forget(conn net.Conn) {
	p.mu.Lock()
	delete(p.conns, conn)
	p.mu.Unlock()
	_ = conn.Close()
}

// splice copies both ways until each side has finished sending. fromClient
// reads the client past whatever was already buffered.
func splice(client net.Conn, fromClient io.Reader, remote net.Conn) {
	var up sync.WaitGroup
	up.Go(func() {
		_, _ = io.Copy(remote, fromClient) //nolint:errcheck // either side may end a tunnel any way it likes
		closeWrite(remote)
	})
	_, _ = io.Copy(client, remote) //nolint:errcheck // as above
	closeWrite(client)
	up.Wait()
}

// closeWrite passes one side's end of stream on, or ends the connection that
// cannot say it.
func closeWrite(conn net.Conn) {
	if half, ok := conn.(interface{ CloseWrite() error }); ok {
		_ = half.CloseWrite() //nolint:errcheck // the peer may already be gone
		return
	}
	_ = conn.Close()
}

// upstream is the operator's own egress proxy and the hosts they reach
// without it.
type upstream struct {
	proxy  *url.URL
	direct []string
}

// operatorProxy reads the operator's proxy variables the way their agent did
// while it shared the host's network.
func operatorProxy(env []string) (*upstream, error) {
	name, value := firstSet(env, "https_proxy", "HTTPS_PROXY", "all_proxy", "ALL_PROXY")
	if value == "" {
		return &upstream{}, nil
	}
	if !strings.Contains(value, "://") {
		value = schemeHTTP + "://" + value
	}
	parsed, err := url.Parse(value)
	// The value may carry credentials, so no refusal quotes it.
	if err != nil || parsed.Hostname() == "" || parsed.Scheme != schemeHTTP && parsed.Scheme != schemeHTTPS {
		return nil, jq.NewErrf("%s must name an http or https proxy, which verdict's review proxy chains through", name)
	}
	_, direct := firstSet(env, "no_proxy", "NO_PROXY")
	return &upstream{proxy: parsed, direct: strings.Split(direct, ",")}, nil
}

// firstSet is the first of names env gives a value.
func firstSet(env []string, names ...string) (name, value string) {
	for _, name := range names {
		if value := hostsandbox.EnvLookup(env, name); value != "" {
			return name, value
		}
	}
	return "", ""
}

// bypasses reports a NO_PROXY match: a host, a domain above it, an address
// range, or `*`, each with an optional port.
func (u *upstream) bypasses(host, port string) bool {
	return slices.ContainsFunc(u.direct, func(entry string) bool {
		return noProxyEntry(strings.ToLower(strings.TrimSpace(entry)), host, port)
	})
}

func noProxyEntry(entry, host, port string) bool {
	if entry == "*" {
		return true
	}
	if _, block, err := net.ParseCIDR(entry); err == nil {
		ip := net.ParseIP(host)
		return ip != nil && block.Contains(ip)
	}
	if only, p, err := net.SplitHostPort(entry); err == nil {
		return p == port && underDomain(host, only)
	}
	return underDomain(host, entry)
}

func underDomain(host, domain string) bool {
	domain = strings.TrimPrefix(strings.TrimPrefix(domain, "*"), ".")
	return domain != "" && (host == domain || strings.HasSuffix(host, "."+domain))
}

// dial connects to address directly or through the operator's proxy.
func (u *upstream) dial(ctx context.Context, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, jq.Sealed("read the destination", err)
	}
	if u.proxy == nil || u.bypasses(host, port) {
		return dialTCP(ctx, address, "connect to the destination")
	}
	return u.through(ctx, address)
}

func dialTCP(ctx context.Context, address, doing string) (net.Conn, error) {
	conn, err := (&net.Dialer{Timeout: dialTimeout}).DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, jq.Sealed(doing, err)
	}
	return conn, nil
}

// through opens a tunnel to address on the operator's proxy.
func (u *upstream) through(ctx context.Context, address string) (net.Conn, error) {
	via := u.proxy.Host
	if u.proxy.Port() == "" {
		via = net.JoinHostPort(u.proxy.Hostname(), map[string]string{schemeHTTP: "80", schemeHTTPS: tlsPort}[u.proxy.Scheme])
	}
	conn, err := dialTCP(ctx, via, "connect to your proxy")
	if err != nil {
		return nil, err
	}
	// A proxy that never answers must not outlive the launch it serves.
	raw := conn
	stop := context.AfterFunc(ctx, func() { _ = raw.Close() })
	defer stop()
	if u.proxy.Scheme == schemeHTTPS {
		conn = tls.Client(conn, &tls.Config{ServerName: u.proxy.Hostname(), MinVersion: tls.VersionTLS12})
	}
	tunneled, err := connect(conn, address, userAuth(u.proxy.User))
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	return tunneled, nil
}

// userAuth is the Proxy-Authorization value for a proxy URL's credentials.
func userAuth(user *url.Userinfo) string {
	if user == nil {
		return ""
	}
	password, _ := user.Password()
	return basicAuth(user.Username(), password)
}

func basicAuth(user, password string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+password))
}

// connect asks the proxy on conn for a tunnel to address.
func connect(conn net.Conn, address, auth string) (net.Conn, error) {
	if err := conn.SetDeadline(time.Now().Add(dialTimeout)); err != nil {
		return nil, jq.Sealed(opening, err)
	}
	request := "CONNECT " + address + " HTTP/1.1\r\nHost: " + address + "\r\n"
	if auth != "" {
		request += headerAuth + ": " + auth + "\r\n"
	}
	if _, err := io.WriteString(conn, request+"\r\n"); err != nil {
		return nil, jq.Sealed(opening, err)
	}
	reader := bufio.NewReader(conn)
	resp, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
	if err != nil {
		return nil, jq.Sealed(opening, err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, jq.NewErrf("the proxy answered %d to CONNECT", resp.StatusCode)
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		return nil, jq.Sealed(opening, err)
	}
	return &bufferedConn{Conn: conn, reader: reader}, nil
}

// bufferedConn keeps the bytes that arrived behind the proxy's answer.
type bufferedConn struct {
	net.Conn
	reader *bufio.Reader
}

// Read implements [net.Conn].
func (c *bufferedConn) Read(b []byte) (int, error) {
	return c.reader.Read(b) //nolint:wrapcheck // a net.Conn passes io.EOF through
}

// CloseWrite forwards the half close the embedded interface hides.
func (c *bufferedConn) CloseWrite() error {
	closeWrite(c.Conn)
	return nil
}
