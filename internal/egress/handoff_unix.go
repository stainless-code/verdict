//go:build unix

package egress

import (
	"io"
	"net"
	"os"
	"syscall"
	"time"

	"github.com/stainless-code/verdict/internal/jq"
)

// The relay reaches the proxy over no socket address, which the launch's
// system call filter would not let it connect to: it inherits one end of a
// pair, and for each connection makes another pair, which the filter allows,
// and passes the proxy one of the two over it. Nothing in the sandbox gains
// from holding that end: it opens only this proxy, which still wants the token.

// maxPassed is the descriptors one message is given room for. The relay sends
// one; the kernel drops whatever does not fit.
//
// The proxy answers a byte on each connection it takes, and the sender keeps
// its copy of the passed end until then: macOS discards what is buffered on a
// socket that is only in flight.
const (
	maxPassed       = 4
	descriptorBytes = 4
	handWait        = 30 * time.Second
)

// handed is a listener on the host's end of the pair: each connection arrives
// as a descriptor.
type handed struct{ *net.UnixConn }

// Accept implements [net.Listener]. A message that carries no socket is
// dropped, since the agent may send what it likes.
func (h handed) Accept() (net.Conn, error) {
	var data [1]byte
	oob := make([]byte, syscall.CmsgSpace(maxPassed*descriptorBytes))
	for {
		n, oobn, _, _, err := h.ReadMsgUnix(data[:], oob)
		switch {
		case err != nil:
			return nil, err //nolint:wrapcheck // net/http reads the listener's own error
		case n == 0 && oobn == 0:
			return nil, io.EOF
		}
		if conn := passed(oob[:oobn]); conn != nil && taken(conn) {
			return conn, nil
		}
	}
}

// taken tells the sender it may let go of its copy, closing a connection that
// cannot be told.
func taken(conn net.Conn) bool {
	if _, err := conn.Write([]byte{0}); err != nil {
		_ = conn.Close()
		return false
	}
	return true
}

// Addr implements [net.Listener].
func (h handed) Addr() net.Addr { return h.LocalAddr() }

// passed is the first descriptor in oob as a connection, nil when there is
// none that is one. Every descriptor received is closed, the connection's own
// among them, which holds a copy.
func passed(oob []byte) net.Conn {
	var conn net.Conn
	for _, fd := range received(oob) {
		file := os.NewFile(uintptr(fd), "passed")
		if conn == nil {
			conn, _ = net.FileConn(file) //nolint:errcheck // not a socket: nothing to serve
		}
		_ = file.Close()
	}
	return conn
}

// received are the descriptors oob carries.
func received(oob []byte) []int {
	messages, err := syscall.ParseSocketControlMessage(oob)
	if err != nil {
		return nil
	}
	var all []int
	for i := range messages {
		if fds, err := syscall.ParseUnixRights(&messages[i]); err == nil {
			all = append(all, fds...)
		}
	}
	return all
}

// socketPair is a connected pair of unix stream sockets, closed on exec.
func socketPair() (near, far *os.File, err error) {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		return nil, nil, jq.Sealed("make a socket pair", err)
	}
	syscall.CloseOnExec(fds[0])
	syscall.CloseOnExec(fds[1])
	return os.NewFile(uintptr(fds[0]), "relay"), os.NewFile(uintptr(fds[1]), "relay"), nil
}

// unixConn is a copy of file as a connection; file stays open.
func unixConn(file *os.File) (*net.UnixConn, error) {
	conn, err := net.FileConn(file)
	if err != nil {
		return nil, jq.Sealed("use a socket descriptor", err)
	}
	unix, ok := conn.(*net.UnixConn)
	if !ok {
		_ = conn.Close()
		return nil, jq.NewErr("the descriptor is not a unix socket")
	}
	return unix, nil
}

// newHandoff is the proxy's listener and the end the sandbox inherits.
func newHandoff() (net.Listener, *os.File, error) {
	near, far, err := socketPair()
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = near.Close() }()
	host, err := unixConn(near)
	if err != nil {
		_ = far.Close()
		return nil, nil, err
	}
	return handed{host}, far, nil
}

// handOver opens one connection to the proxy over control.
func handOver(control *net.UnixConn) (net.Conn, error) {
	near, far, err := socketPair()
	if err != nil {
		return nil, err
	}
	defer func() { _, _ = near.Close(), far.Close() }()
	conn, err := unixConn(near)
	if err != nil {
		return nil, err
	}
	rights := syscall.UnixRights(int(far.Fd()))
	if _, _, err := control.WriteMsgUnix([]byte{0}, rights, nil); err != nil {
		_ = conn.Close()
		return nil, jq.Sealed("hand the proxy a connection", err)
	}
	if err := awaitTaken(conn); err != nil {
		_ = conn.Close()
		return nil, jq.Sealed("hand the proxy a connection", err)
	}
	return conn, nil
}

// awaitTaken reads the proxy's answer, giving up on one that is gone.
func awaitTaken(conn *net.UnixConn) error {
	if err := conn.SetReadDeadline(time.Now().Add(handWait)); err != nil {
		return err //nolint:wrapcheck // sealed by the caller
	}
	if _, err := io.ReadFull(conn, make([]byte, 1)); err != nil {
		return err //nolint:wrapcheck // as above
	}
	return conn.SetReadDeadline(time.Time{}) //nolint:wrapcheck // as above
}
