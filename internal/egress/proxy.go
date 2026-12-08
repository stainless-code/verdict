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
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/storepath"
)

// proxyUser is the user half of the launch's proxy credentials.
const proxyUser = "verdict"

const (
	dialTimeout   = 30 * time.Second
	headerTimeout = 30 * time.Second
	// readTimeout bounds one whole request, and idleTimeout the wait for
	// another; a tunnel outlives both.
	readTimeout = time.Minute
	idleTimeout = time.Minute
	// tunnelIdle ends a tunnel that carried nothing either way. It is longer
	// than a model thinks before it answers.
	tunnelIdle = 15 * time.Minute
	// maxConns is far above what one agent opens at once.
	maxConns  = 128
	maxHeader = 16 << 10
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

// tuning is what a test shortens or stands in for.
type tuning struct {
	Resolver *net.Resolver
	Idle     time.Duration
	MaxConns int
}

// Proxy serves one launch. Only its token opens it: sibling launches can see
// the same filesystem, where a unix socket is reachable whatever the network.
type Proxy struct {
	server     *http.Server
	upstream   *upstream
	ctx        context.Context //nolint:containedctx // the proxy's own lifetime, which its tunnels follow
	cancel     context.CancelFunc
	dir        string
	socket     string
	token      string
	auth       []byte
	allow      []string
	ports      []int
	refused    []string
	handlers   sync.WaitGroup
	idle       time.Duration
	overflowed int
	mu         sync.Mutex
	closed     bool
}

// Start listens on a socket in a private directory of its own. The context
// bounds every connection the proxy makes, and so does Close.
func Start(ctx context.Context, cfg Config) (*Proxy, error) {
	return start(ctx, cfg, tuning{Idle: tunnelIdle, MaxConns: maxConns})
}

func start(ctx context.Context, cfg Config, tune tuning) (*Proxy, error) {
	up, err := operatorProxy(cfg.Env)
	if err != nil {
		return nil, err
	}
	up.resolver = tune.Resolver
	token := rand.Text()
	dir, err := socketDir()
	if err != nil {
		return nil, err
	}
	p := &Proxy{
		upstream: up, dir: dir, socket: filepath.Join(dir, "s"), idle: tune.Idle,
		token: token, auth: []byte(basicAuth(proxyUser, token)),
		allow: slices.Clone(cfg.Allow), ports: slices.Clone(cfg.LoopbackPorts),
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, "unix", p.socket)
	if err != nil {
		_ = storepath.RemoveAll(dir)
		return nil, jq.Sealed("listen for the review's egress proxy", err)
	}
	p.ctx, p.cancel = context.WithCancel(ctx)
	p.server = &http.Server{
		Handler: p, ReadHeaderTimeout: headerTimeout, ReadTimeout: readTimeout, IdleTimeout: idleTimeout,
		MaxHeaderBytes: maxHeader,
		// net/http would answer OPTIONS * itself, before the token is read.
		DisableGeneralOptionsHandler: true,
	}
	listener := &capped{Listener: ln, slots: make(chan struct{}, tune.MaxConns), over: p.overflow}
	go func() { _ = p.server.Serve(listener) }() //nolint:errcheck // ends when Close closes the server
	return p, nil
}

// socketDir makes the socket's private directory, in /tmp when TMPDIR is too
// long a prefix for a socket address.
func socketDir() (string, error) {
	const pattern = "verdict-egress-*"
	dir, err := os.MkdirTemp("", pattern)
	if err == nil && len(dir)+len("/s") > maxSocketPath {
		_ = storepath.Remove(dir)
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

// Overflowed counts the connections turned away because the launch already
// held as many as it may.
func (p *Proxy) Overflowed() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.overflowed
}

func (p *Proxy) overflow() {
	p.mu.Lock()
	p.overflowed++
	p.mu.Unlock()
}

// Close ends every connection and whatever is being waited on for one, and
// removes the socket.
func (p *Proxy) Close() error {
	p.mu.Lock()
	p.closed = true
	p.mu.Unlock()
	p.cancel()
	err := p.server.Close()
	p.handlers.Wait()
	return errors.Join(err, storepath.RemoveAll(p.dir)) //nolint:wrapcheck // the caller only reports it
}

// ServeHTTP implements [http.Handler].
func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !p.enter() {
		return
	}
	defer p.handlers.Done()
	if subtle.ConstantTimeCompare([]byte(r.Header.Get(headerAuth)), p.auth) != 1 {
		w.Header().Set("Proxy-Authenticate", `Basic realm="verdict"`)
		deny(w, http.StatusProxyAuthRequired, "verdict: this review's proxy needs its token")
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
	// Not the request's context: net/http cancels it when a client that has
	// finished sending is seen to, while it still waits for the tunnel.
	remote, err := dial(p.ctx) //nolint:contextcheck // the proxy's lifetime on purpose, per above
	switch {
	case errors.Is(err, errHostLocal):
		p.refuse(w, r.Host, http.StatusForbidden, "verdict: this host resolves to an address on this machine or its link")
	case err != nil:
		deny(w, http.StatusBadGateway, "verdict: could not connect to the destination")
	default:
		p.tunnel(w, remote)
	}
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
	deny(w, status, why)
}

// deny answers and ends the connection. net/http would first read what is left
// of the request, however slowly it came, so no more of it is accepted.
func deny(w http.ResponseWriter, status int, why string) {
	w.Header().Set("Connection", "close")
	_ = http.NewResponseController(w).SetReadDeadline(time.Now()) //nolint:errcheck // readTimeout still bounds it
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
	host = agentcatalog.CanonicalHost(host)
	if namesLoopback(host) {
		return p.loopbackRoute(port)
	}
	address := net.JoinHostPort(host, port)
	if neverReached(host) || !slices.Contains(p.allow, address) {
		return nil, false
	}
	return func(ctx context.Context) (net.Conn, error) { return p.upstream.dial(ctx, address) }, true
}

// namesLoopback is the one way a client asks for the host's own service.
func namesLoopback(host string) bool {
	addr, err := netip.ParseAddr(host)
	return host == localhost || err == nil && addr.IsLoopback()
}

// neverReached refuses what the list may not hold, whatever it holds.
func neverReached(host string) bool {
	addr, err := netip.ParseAddr(host)
	return agentcatalog.LoopbackName(host) || err == nil && agentcatalog.HostLocal(addr)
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

// tunnel carries the two connections until both sides finish, the proxy
// closes, or neither says anything for p.idle.
func (p *Proxy) tunnel(w http.ResponseWriter, remote net.Conn) {
	defer func() { _ = remote.Close() }()
	client, buffered, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	defer func() { _ = client.Close() }()
	shut := func() {
		_ = client.Close()
		_ = remote.Close()
	}
	defer context.AfterFunc(p.ctx, shut)()
	// The server's read deadline for the request is still armed.
	if err := client.SetDeadline(time.Time{}); err != nil {
		return
	}
	if _, err := io.WriteString(client, established); err != nil {
		return
	}
	idle := time.AfterFunc(p.idle, shut)
	defer idle.Stop()
	touch := func() { idle.Reset(p.idle) }
	splice(client, touching{from: buffered, touch: touch}, remote, touching{from: remote, touch: touch})
}

// touching reports every read that carried something.
type touching struct {
	from  io.Reader
	touch func()
}

// Read implements [io.Reader].
func (t touching) Read(b []byte) (int, error) {
	n, err := t.from.Read(b)
	if n > 0 {
		t.touch()
	}
	return n, err //nolint:wrapcheck // io.Copy reads io.EOF itself
}

// splice copies both ways until each side has finished sending. The readers
// are the connections' own, or what is already buffered ahead of them.
func splice(client net.Conn, fromClient io.Reader, remote net.Conn, fromRemote io.Reader) {
	var up sync.WaitGroup
	up.Go(func() {
		_, _ = io.Copy(remote, fromClient) //nolint:errcheck // either side may end a tunnel any way it likes
		closeWrite(remote)
	})
	_, _ = io.Copy(client, fromRemote) //nolint:errcheck // as above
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
