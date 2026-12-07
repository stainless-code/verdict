//go:build unix

package egress

import (
	"context"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

// pair is the two ends of a loopback connection.
func pair(t *testing.T) (near, far *net.TCPConn) {
	t.Helper()
	ln, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	near, err = net.DialTCP("tcp", nil, ln.Addr().(*net.TCPAddr)) //nolint:errcheck,forcetypeassert // a TCP listener
	if err != nil {
		t.Fatal(err)
	}
	far, err = ln.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	for _, conn := range []*net.TCPConn{near, far} {
		t.Cleanup(func() { _ = conn.Close() })
		if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	return near, far
}

// carried runs the relay between a new client and host, closing done when it
// lets go of them.
func carried(t *testing.T, linger time.Duration) (agent, host *net.TCPConn, done chan struct{}) {
	t.Helper()
	agent, client := pair(t)
	remote, host := pair(t)
	for _, conn := range []*net.TCPConn{client, remote} {
		if err := conn.SetDeadline(time.Time{}); err != nil {
			t.Fatal(err)
		}
	}
	done = make(chan struct{})
	go func() {
		defer close(done)
		carry(client, func(context.Context) (net.Conn, error) { return remote, nil }, linger)
	}()
	return agent, host, done
}

// TestRelayLetsGoOfASilentClientOnceTheHostIsDone: an agent that never closes
// its side would otherwise hold a descriptor and two goroutines a connection.
func TestRelayLetsGoOfASilentClientOnceTheHostIsDone(t *testing.T) {
	t.Parallel()
	_, host, done := carried(t, 50*time.Millisecond)
	_ = host.Close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Error("the relay still held a connection the host had closed")
	}
}

// TestRelayCarriesAReplyThatOutlastsTheLinger: a client that has finished
// sending waits as long as the host takes.
func TestRelayCarriesAReplyThatOutlastsTheLinger(t *testing.T) {
	t.Parallel()
	agent, host, done := carried(t, 50*time.Millisecond)
	if err := agent.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if _, err := io.WriteString(host, "late"); err != nil {
		t.Fatal(err)
	}
	_ = host.Close()
	got, err := io.ReadAll(agent)
	if err != nil || string(got) != "late" {
		t.Errorf("read %q, %v; want the reply", got, err)
	}
	<-done
}

// TestRelayKeepsAnUploadAfterTheHostStopsSending: the other half close, with
// the client still talking.
func TestRelayKeepsAnUploadAfterTheHostStopsSending(t *testing.T) {
	t.Parallel()
	agent, host, done := carried(t, 500*time.Millisecond)
	if err := host.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	for range 12 {
		time.Sleep(100 * time.Millisecond)
		if _, err := io.WriteString(agent, "."); err != nil {
			t.Fatal(err)
		}
	}
	if err := agent.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(host)
	if want := strings.Repeat(".", 12); err != nil || string(got) != want {
		t.Errorf("the host read %q, %v; want %q", got, err, want)
	}
	<-done
}
