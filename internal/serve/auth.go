package serve

import (
	"crypto/rand"
	"crypto/subtle"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
)

const (
	loopbackV4   = "127.0.0.1"
	loopbackName = "localhost"
	loopbackV6   = "::1"
	cookiePrefix = "verdict_session_"
	bearerPrefix = "Bearer "
	originScheme = "http://"
)

func newToken() string { return rand.Text() }

func (s *Server) tokenEqual(candidate string) bool {
	return equalSecret(candidate, s.token)
}

func equalSecret(candidate, secret string) bool {
	if len(candidate) != len(secret) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(candidate), []byte(secret)) == 1
}

func (s *Server) cookieName() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cookiePrefix + strconv.Itoa(s.port)
}

func (s *Server) cookieValue(r *http.Request) string {
	cookie, err := r.Cookie(s.cookieName())
	if err != nil {
		return ""
	}
	return cookie.Value
}

func (s *Server) authorized(r *http.Request) bool {
	if value := s.cookieValue(r); value != "" && s.tokenEqual(value) {
		return true
	}
	header := r.Header.Get("Authorization")
	value, ok := strings.CutPrefix(header, bearerPrefix)
	return ok && s.tokenEqual(value)
}

func tokenInQuery(r *http.Request) bool {
	_, ok := r.URL.Query()["token"]
	return ok
}

func queryToken(r *http.Request) string {
	values := r.URL.Query()["token"]
	if len(values) == 0 {
		return ""
	}
	return values[0]
}

// setSessionCookie writes the exchange cookie: HttpOnly, SameSite=Strict,
// Path=/v1, no Max-Age (it dies with the browser), no Secure (plain HTTP on
// loopback).
//
// Under --embed-vscode the page is third-party inside the editor window, where
// a browser sends only a SameSite=None cookie, which must be Secure; loopback
// counts as a secure origin, and Partitioned keys the cookie to the editor.
// The Origin gate and the CSRF header, not SameSite, then stop a cross-site
// write.
func (s *Server) setSessionCookie(w http.ResponseWriter) {
	cookie := &http.Cookie{
		Name:     s.cookieName(),
		Value:    s.token,
		Path:     "/v1",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	}
	if s.cfg.EmbedVSCode {
		cookie.SameSite, cookie.Secure, cookie.Partitioned = http.SameSiteNoneMode, true, true
	}
	http.SetCookie(w, cookie)
}

func isLoopback(host string) bool {
	switch host {
	case loopbackV4, loopbackName, loopbackV6:
		return true
	default:
		return false
	}
}

// isWildcard reports a bind-all address (0.0.0.0, ::). It names no host a
// client can call by, yet a browser will still reach http://0.0.0.0:<port>, so
// allowlisting it would hand a hostile page a name that passes the Host gate.
func isWildcard(host string) bool {
	addr, err := netip.ParseAddr(strings.Trim(host, "[]"))
	return err == nil && addr.Unmap().IsUnspecified()
}

func startHost(bind string) string {
	if !isWildcard(bind) {
		return bind
	}
	if addr, err := netip.ParseAddr(strings.Trim(bind, "[]")); err == nil && addr.Unmap().Is6() {
		return loopbackV6
	}
	return loopbackV4
}

func (s *Server) hostAllowed(host string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.hosts[host]
}

func (s *Server) originAllowed(origin string) bool {
	if origin == "" {
		return true
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.origins[origin]
}

func (s *Server) refreshAllowlists() {
	port := strconv.Itoa(s.port)
	hosts := map[string]bool{
		net.JoinHostPort(loopbackV4, port):   true,
		net.JoinHostPort(loopbackName, port): true,
		net.JoinHostPort(loopbackV6, port):   true,
	}
	origins := map[string]bool{
		originScheme + net.JoinHostPort(loopbackV4, port):   true,
		originScheme + net.JoinHostPort(loopbackName, port): true,
		originScheme + net.JoinHostPort(loopbackV6, port):   true,
	}
	if !isLoopback(s.cfg.Host) && !isWildcard(s.cfg.Host) {
		host := net.JoinHostPort(s.cfg.Host, port)
		hosts[host] = true
		origins[originScheme+host] = true
	}
	s.mu.Lock()
	s.hosts = hosts
	s.origins = origins
	s.mu.Unlock()
}
