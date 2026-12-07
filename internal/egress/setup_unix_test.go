//go:build unix

package egress_test

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/egress"
)

// openingOperator opens the tunnel, reads all the client sends, and answers.
func openingOperator(conn net.Conn) {
	reader := bufio.NewReader(conn)
	if _, err := http.ReadRequest(reader); err != nil {
		return
	}
	if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	if _, err := io.Copy(io.Discard, reader); err != nil {
		return
	}
	_, _ = io.WriteString(conn, lateReply) //nolint:errcheck // the client asserts what arrives
}

// afterTheHalfClose holds each request until the server has seen the client
// finish sending, which it reports by canceling the request's context.
func afterTheHalfClose(t *testing.T) func(http.Handler) http.Handler {
	t.Helper()
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(prompt):
				t.Error("the server never saw the client's half close")
			}
			next.ServeHTTP(w, r)
		})
	}
}

// TestProxyOpensATunnelForAClientThatAlreadyHalfClosed: it has nothing more
// to say and is still waiting to hear. The three steps are ordered by
// handshake: the client half closes, the proxy sees it, and only then is the
// tunnel set up and answered.
//
// Break killed: setting the tunnel up under the request's context, which is
// canceled by then, answers 502.
func TestProxyOpensATunnelForAClientThatAlreadyHalfClosed(t *testing.T) {
	t.Parallel()
	operator := accepting(t, openingOperator).Addr().String()
	proxy := start(t, egress.Config{Allow: []string{"192.0.2.7:443"}, Env: []string{"HTTPS_PROXY=" + operator}})
	egress.Wrap(proxy, afterTheHalfClose(t))
	conn, ok := dialSocket(t, proxy).(halfCloser)
	if !ok {
		t.Fatal("a unix connection cannot half close")
	}
	if _, err := io.WriteString(conn, "CONNECT 192.0.2.7:443 HTTP/1.1\r\nHost: 192.0.2.7:443\r\n"+
		"Proxy-Authorization: "+basic(proxy.Token())+"\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	if err := conn.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	resp, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT = %d, want the tunnel", resp.StatusCode)
	}
	if got, err := io.ReadAll(reader); err != nil || string(got) != lateReply {
		t.Errorf("read %d bytes, %v; want %d", len(got), err, len(lateReply))
	}
}

// stallingRefusal refuses the tunnel and promises a body it never sends.
func stallingRefusal(conn net.Conn) {
	reader := bufio.NewReader(conn)
	if _, err := http.ReadRequest(reader); err != nil {
		return
	}
	_, _ = io.WriteString(conn, "HTTP/1.1 403 Forbidden\r\nContent-Length: 1000000\r\n\r\n") //nolint:errcheck // the client asserts
	_, _ = io.Copy(io.Discard, reader)                                                       //nolint:errcheck // held until the proxy hangs up
}

// TestProxyDoesNotReadAnUpstreamRefusal: the status is the answer.
func TestProxyDoesNotReadAnUpstreamRefusal(t *testing.T) {
	t.Parallel()
	operator := accepting(t, stallingRefusal).Addr().String()
	proxy := start(t, egress.Config{Allow: []string{"192.0.2.7:443"}, Env: []string{"HTTPS_PROXY=" + operator}})
	wantHangUp(t, "an upstream refusal", send(t, proxy, "CONNECT 192.0.2.7:443 HTTP/1.1\r\nHost: 192.0.2.7:443\r\n"+
		"Proxy-Authorization: "+basic(proxy.Token())+"\r\n\r\n"), http.StatusBadGateway)
}
