//go:build !unix

package egress

import (
	"net"
	"os"

	"github.com/stainless-code/verdict/internal/jq"
)

var errNoHandoff = jq.NewErr("the review sandbox's proxy needs a unix host")

func newHandoff() (net.Listener, *os.File, error) { return nil, nil, errNoHandoff }

func unixConn(*os.File) (*net.UnixConn, error) { return nil, errNoHandoff }

func handOver(*net.UnixConn) (net.Conn, error) { return nil, errNoHandoff }
