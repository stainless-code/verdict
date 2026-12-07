package egress

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/jq"
)

// lookupTimeout bounds checking a name the operator's proxy will resolve.
const lookupTimeout = 3 * time.Second

// sharedSpace is RFC 6598's, which carriers and some VPNs number from and one
// cloud serves its metadata inside.
var sharedSpace = netip.PrefixFrom(netip.AddrFrom4([net.IPv4len]byte{100, 64}), 10)

// errHostLocal is a destination that resolved to this machine, its link, or
// its cloud's metadata service, where a listed host may not be.
var errHostLocal = errors.New("the address is on this machine or its link")

// upstream is how a listed host is reached: directly, or through the
// operator's own egress proxy.
type upstream struct {
	proxy    *url.URL
	resolver *net.Resolver
	direct   []string
}

// CheckEnv reports a proxy setting in env that a launch's proxy could not
// chain through.
func CheckEnv(env []string) error {
	_, err := operatorProxy(env)
	return err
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
	if addr, err := netip.ParseAddr(parsed.Hostname()); err == nil && notAProxy(addr) {
		return nil, jq.NewErrf("%s names an unspecified, link-local, or metadata address, "+
			"which verdict's review proxy never connects to", name)
	}
	_, direct := firstSet(env, "no_proxy", "NO_PROXY")
	return &upstream{proxy: parsed, direct: strings.Split(direct, ",")}, nil
}

// notAProxy is where even the operator's own proxy may not be. Loopback is
// theirs to name: the agent cannot reach it, only be tunneled by it.
func notAProxy(addr netip.Addr) bool {
	return agentcatalog.HostLocal(addr) && !addr.Unmap().IsLoopback()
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
	return underDomain(host, strings.Trim(entry, "[]"))
}

func underDomain(host, domain string) bool {
	domain = agentcatalog.CanonicalHost(strings.TrimPrefix(strings.TrimPrefix(domain, "*"), "."))
	return domain != "" && (host == domain || strings.HasSuffix(host, "."+domain))
}

// dial connects to address directly or through the operator's proxy.
func (u *upstream) dial(ctx context.Context, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, jq.Sealed("read the destination", err)
	}
	if u.proxy == nil || u.bypasses(host, port) {
		return u.dialTCP(ctx, address, offLimits(host, net.InterfaceAddrs))
	}
	if u.leadsHome(ctx, host) {
		return nil, errHostLocal //nolint:wrapcheck // this package's own sentinel
	}
	return u.through(ctx, address)
}

// offLimits is where the listed host may not lead. A name may not lead into
// the shared address space, nor to an address of the machine's own, where a
// service bound to every interface answers; an entry that spells such an
// address is the operator choosing it. interfaces is asked as each address is
// about to be reached, so one gained during the lookup counts.
func offLimits(host string, interfaces func() ([]net.Addr, error)) func(netip.Addr) bool {
	if _, err := netip.ParseAddr(host); err == nil {
		return agentcatalog.HostLocal
	}
	return func(addr netip.Addr) bool {
		if agentcatalog.HostLocal(addr) || sharedSpace.Contains(agentcatalog.Unwrapped(addr)) {
			return true
		}
		own, err := interfaces()
		return err != nil || isOneOf(own, addr)
	}
}

func isOneOf(own []net.Addr, addr netip.Addr) bool {
	want := agentcatalog.Unwrapped(addr)
	return slices.ContainsFunc(own, func(a net.Addr) bool {
		network, ok := a.(*net.IPNet)
		if !ok {
			return false
		}
		held, ok := netip.AddrFromSlice(network.IP)
		return ok && agentcatalog.Unwrapped(held) == want
	})
}

// leadsHome reports a name that resolves here to where no host may be: the
// operator's proxy may sit on this machine and would connect there. A name
// only their proxy resolves is its to judge.
func (u *upstream) leadsHome(ctx context.Context, host string) bool {
	ctx, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()
	resolver := u.resolver
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	addrs, err := resolver.LookupNetIP(ctx, "ip", host)
	return err == nil && slices.ContainsFunc(addrs, offLimits(host, net.InterfaceAddrs))
}

// dialTCP checks the address each attempt is about to reach, after resolution:
// a check on the name would pass whatever the next lookup answered.
func (u *upstream) dialTCP(ctx context.Context, address string, refused func(netip.Addr) bool) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: dialTimeout, Resolver: u.resolver, Control: control(refused)}
	return dialer.DialContext(ctx, "tcp", address) //nolint:wrapcheck // the caller reads errHostLocal through it
}

func control(refused func(netip.Addr) bool) func(string, string, syscall.RawConn) error {
	return func(_, address string, _ syscall.RawConn) error {
		if resolved, err := netip.ParseAddrPort(address); err != nil || refused(resolved.Addr()) {
			return errHostLocal //nolint:wrapcheck // as above
		}
		return nil
	}
}

// through opens a tunnel to address on the operator's proxy.
func (u *upstream) through(ctx context.Context, address string) (net.Conn, error) {
	via := u.proxy.Host
	if u.proxy.Port() == "" {
		via = net.JoinHostPort(u.proxy.Hostname(), map[string]string{schemeHTTP: "80", schemeHTTPS: tlsPort}[u.proxy.Scheme])
	}
	conn, err := u.dialTCP(ctx, via, notAProxy)
	if err != nil {
		return nil, jq.Sealed("connect to your proxy", err)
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
	if resp.StatusCode != http.StatusOK {
		// Closing the body reads what is left of it, so the connection goes
		// first.
		_ = conn.Close()
		_ = resp.Body.Close()
		return nil, jq.NewErrf("the proxy answered %d to CONNECT", resp.StatusCode)
	}
	_ = resp.Body.Close()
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
