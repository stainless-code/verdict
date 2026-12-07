package egress

import (
	"io"
	"net"
	"sync"
	"time"
)

const overCapacity = "HTTP/1.1 503 Service Unavailable\r\nConnection: close\r\nContent-Length: 0\r\n\r\n"

// capped turns away the connections past its slots, so one launch cannot spend
// verdict's descriptors. A tunnel is a connection and holds its slot.
type capped struct {
	net.Listener
	slots chan struct{}
	over  func()
}

// Accept implements [net.Listener].
func (c *capped) Accept() (net.Conn, error) {
	for {
		conn, err := c.Listener.Accept()
		if err != nil {
			return nil, err //nolint:wrapcheck // net/http reads the listener's own error
		}
		select {
		case c.slots <- struct{}{}:
			return &slot{Conn: conn, free: sync.OnceFunc(func() { <-c.slots })}, nil
		default:
			c.over()
			turnAway(conn)
		}
	}
}

func turnAway(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	if err := conn.SetWriteDeadline(time.Now().Add(time.Second)); err != nil {
		return
	}
	_, _ = io.WriteString(conn, overCapacity) //nolint:errcheck // the caller may already be gone
}

// slot is one accepted connection, giving its place back when it ends.
type slot struct {
	net.Conn
	free func()
}

// Close implements [net.Conn].
func (s *slot) Close() error {
	defer s.free()
	return s.Conn.Close() //nolint:wrapcheck // a net.Conn passes its own error
}

// CloseWrite forwards the half close the embedded interface hides.
func (s *slot) CloseWrite() error {
	closeWrite(s.Conn)
	return nil
}
