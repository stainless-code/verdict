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

func taken(conn net.Conn) bool {
	if _, err := conn.Write([]byte{0}); err != nil {
		_ = conn.Close()
		return false
	}
	return true
}

// Addr implements [net.Listener].
func (h handed) Addr() net.Addr { return h.LocalAddr() }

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

func awaitTaken(conn *net.UnixConn) error {
	if err := conn.SetReadDeadline(time.Now().Add(handWait)); err != nil {
		return err //nolint:wrapcheck // sealed by the caller
	}
	if _, err := io.ReadFull(conn, make([]byte, 1)); err != nil {
		return err //nolint:wrapcheck // as above
	}
	return conn.SetReadDeadline(time.Time{}) //nolint:wrapcheck // as above
}
