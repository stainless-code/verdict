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

const lookupTimeout = 3 * time.Second

// sharedSpace is RFC 6598's, which carriers and some VPNs number from and one
// cloud serves its metadata inside.
var sharedSpace = netip.PrefixFrom(netip.AddrFrom4([net.IPv4len]byte{100, 64}), 10)

var errHostLocal = errors.New("the address is on this machine or its link")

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

func operatorProxy(env []string) (*upstream, error) {
	name, value := firstSet(env, "https_proxy", "HTTPS_PROXY", "all_proxy", "ALL_PROXY")
	if value == "" {
		return &upstream{}, nil
	}
	if !strings.Contains(value, "://") {
		value = schemeHTTP + "://" + value
	}
	parsed, err := url.Parse(value)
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

func notAProxy(addr netip.Addr) bool {
	return agentcatalog.HostLocal(addr) && !addr.Unmap().IsLoopback()
}

func firstSet(env []string, names ...string) (name, value string) {
	for _, name := range names {
		if value := hostsandbox.EnvLookup(env, name); value != "" {
			return name, value
		}
	}
	return "", ""
}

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

func (u *upstream) through(ctx context.Context, address string) (net.Conn, error) {
	via := u.proxy.Host
	if u.proxy.Port() == "" {
		via = net.JoinHostPort(u.proxy.Hostname(), map[string]string{schemeHTTP: "80", schemeHTTPS: tlsPort}[u.proxy.Scheme])
	}
	conn, err := u.dialTCP(ctx, via, notAProxy)
	if err != nil {
		return nil, jq.Sealed("connect to your proxy", err)
	}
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
