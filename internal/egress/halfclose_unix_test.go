//go:build unix

package egress_test

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/egress"
)

// lateReply is long enough to span several reads.
var lateReply = strings.Repeat("reply.", 1000)

// answerLate reads everything the client sends, and answers only a while after
// the client has said it is finished.
func answerLate(conn net.Conn, from io.Reader) {
	got, err := io.ReadAll(from)
	if err != nil {
		return
	}
	time.Sleep(20 * time.Millisecond)
	_, _ = io.WriteString(conn, string(got)+lateReply) //nolint:errcheck // the client asserts what arrives
}

// accepting serves every connection to a loopback listener with handle.
func accepting(t *testing.T, handle func(net.Conn)) net.Listener {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go serveEach(ln, handle)
	return ln
}

func serveEach(ln net.Listener, handle func(net.Conn)) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go func() {
			defer func() { _ = conn.Close() }()
			handle(conn)
		}()
	}
}

// lateOperator is an operator's proxy whose far end answers late.
func lateOperator(conn net.Conn) {
	reader := bufio.NewReader(conn)
	if _, err := http.ReadRequest(reader); err != nil {
		return
	}
	if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	answerLate(conn, reader)
}

// halfCloser is a connection that can end its own sending alone.
type halfCloser interface {
	net.Conn
	CloseWrite() error
}

// openTunnel returns the connection and what it reads once the tunnel is up.
func openTunnel(t *testing.T, proxy *egress.Proxy, target string) (halfCloser, *bufio.Reader) {
	t.Helper()
	conn, ok := dialSocket(t, proxy).(halfCloser)
	if !ok {
		t.Fatal("a unix connection cannot half close")
	}
	request := "CONNECT " + target + " HTTP/1.1\r\nHost: " + target + "\r\nProxy-Authorization: " +
		basic(proxy.Token()) + "\r\n\r\n"
	if _, err := io.WriteString(conn, request); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	resp, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT %s = %d", target, resp.StatusCode)
	}
	return conn, reader
}

// wantTheLateReply sends, ends the client's side, and wants every byte of an
// answer that had not started yet.
func wantTheLateReply(t *testing.T, proxy *egress.Proxy, target string) {
	t.Helper()
	conn, reader := openTunnel(t, proxy, target)
	if _, err := io.WriteString(conn, "hello"); err != nil {
		t.Fatal(err)
	}
	if err := conn.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(reader)
	if want := "hello" + lateReply; err != nil || string(got) != want {
		t.Errorf("%s: after the half close the client read %d bytes, %v; want %d", target, len(got), err, len(want))
	}
}

// TestProxyCarriesTheReplyAfterTheClientHalfCloses: a client that has sent all
// it will is still waiting for its answer.
func TestProxyCarriesTheReplyAfterTheClientHalfCloses(t *testing.T) {
	t.Parallel()
	port := portOf(t, accepting(t, func(conn net.Conn) { answerLate(conn, conn) }))
	wantTheLateReply(t, start(t, egress.Config{LoopbackPorts: []int{port}}), "localhost:"+strconv.Itoa(port))
	operator := accepting(t, lateOperator).Addr().String()
	chained := start(t, egress.Config{Allow: []string{"provider.test:443"}, Env: []string{"HTTPS_PROXY=" + operator}})
	wantTheLateReply(t, chained, "provider.test:443")
}

// TestProxyCarriesWhatTheClientSendsAfterTheServerHalfCloses is the other
// direction on its own.
func TestProxyCarriesWhatTheClientSendsAfterTheServerHalfCloses(t *testing.T) {
	t.Parallel()
	heard := make(chan string, 1)
	port := portOf(t, accepting(t, func(conn net.Conn) {
		if half, ok := conn.(halfCloser); ok {
			_ = half.CloseWrite() //nolint:errcheck // the client asserts the end it sees
		}
		got, _ := io.ReadAll(conn) //nolint:errcheck // a short read fails the comparison
		heard <- string(got)
	}))
	proxy := start(t, egress.Config{LoopbackPorts: []int{port}})
	conn, reader := openTunnel(t, proxy, "localhost:"+strconv.Itoa(port))
	if _, err := reader.ReadByte(); err == nil {
		t.Fatal("the server's end of stream never arrived")
	}
	if _, err := io.WriteString(conn, "still here"); err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	select {
	case got := <-heard:
		if got != "still here" {
			t.Errorf("the server heard %q after ending its own side", got)
		}
	case <-time.After(prompt):
		t.Error("the server never saw the client finish")
	}
}
