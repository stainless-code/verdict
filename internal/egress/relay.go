package egress

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/stainless-code/verdict/internal/childenv"
	"github.com/stainless-code/verdict/internal/jq"
)

// RelayFlag is the hidden command that runs the relay inside the sandbox. It
// is spelled as a flag so that a binary that does not know it, a test binary
// among them, fails instead of running whatever it runs with no arguments.
const RelayFlag = "--verdict-egress-relay"

// RelayBinary is where the sandbox mounts the relay, in a hidden root so no
// host path decides whether it is reachable.
const RelayBinary = "/run/verdict-egress/verdict"

// ControlFD is the descriptor the sandbox holds [Proxy.Control] as: the first
// extra file of the launch.
const ControlFD = 3

// firstPort is where the relay serves the agent's proxy variables: below the
// kernel's ephemeral range, so an agent's own server on a port it did not
// choose cannot take it.
const firstPort = 18080

// relayLinger is how long a silent client keeps a connection whose host side
// has finished.
const relayLinger = 30 * time.Second

// noForwards stands for an empty forward list in the relay's argv.
const noForwards = "-"

const (
	exitRelayFailed = 126
	exitNotStarted  = 127
	exitSignaled    = 128
)

// The relay's own arguments, as RelayArgv writes them; the command follows.
const (
	argControl = iota
	argPort
	argForwards
	argDash
	argCommand
)

// Port is the relay's proxy port, clear of the listed ports it also serves.
func Port(listed []int) int {
	port := firstPort
	for slices.Contains(listed, port) {
		port++
	}
	return port
}

// RelayArgv is the argv the sandbox runs ahead of the agent's own.
func RelayArgv(listed []int) []string {
	forwards := make([]string, 0, len(listed))
	for _, port := range listed {
		if name := strconv.Itoa(port); !slices.Contains(forwards, name) {
			forwards = append(forwards, name)
		}
	}
	joined := strings.Join(forwards, ",")
	if joined == "" {
		joined = noForwards
	}
	return []string{RelayBinary, RelayFlag, strconv.Itoa(ControlFD), strconv.Itoa(Port(listed)), joined, "--"}
}

// proxyVariables are every spelling of a proxy setting a client reads.
var proxyVariables = []string{
	"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "FTP_PROXY", "NO_PROXY", "NODE_USE_ENV_PROXY",
	"npm_config_proxy", "npm_config_https_proxy", "npm_config_noproxy",
}

// Env points a launch's clients at the relay. Every inherited proxy variable
// goes: an operator's NO_PROXY naming a provider would send it direct, into a
// namespace with no route. Their proxy is chained by the host side instead.
func Env(env []string, token string, listed []int) []string {
	out := slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.ContainsFunc(proxyVariables, func(v string) bool { return strings.EqualFold(v, name) })
	})
	proxy := (&url.URL{
		Scheme: schemeHTTP, User: url.UserPassword(proxyUser, token),
		Host: net.JoinHostPort(loopback4, strconv.Itoa(Port(listed))),
	}).String()
	const bypass = localhost + "," + loopback4 + "," + loopback6
	return append(
		out,
		"HTTP_PROXY="+proxy, "HTTPS_PROXY="+proxy, "ALL_PROXY="+proxy,
		"http_proxy="+proxy, "https_proxy="+proxy, "all_proxy="+proxy,
		"NO_PROXY="+bypass, "no_proxy="+bypass,
		// Node's own fetch reads none of them without it.
		"NODE_USE_ENV_PROXY=1",
	)
}

// Relay runs inside the sandbox: it serves the namespace's loopback, runs the
// agent's command, and answers with its exit status.
func Relay(args []string, stderr io.Writer) int {
	if len(args) <= argCommand || args[argDash] != "--" {
		_, _ = fmt.Fprintln(stderr, "verdict: the egress relay is started by the review sandbox, not by hand")
		return exitRelayFailed
	}
	argv := args[argCommand:]
	control, err := inherited(args[argControl])
	if err == nil {
		err = serve(control, args[argPort], args[argForwards])
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "verdict: the review sandbox's network could not be set up: %v\n", err)
		return exitRelayFailed
	}
	//nolint:gosec // G204: the argv verdict built for the agent, run as is
	cmd := exec.CommandContext(context.Background(), argv[0], argv[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err = childenv.Apply(cmd); err == nil {
		err = cmd.Run()
	}
	return exitStatus(err, stderr)
}

func exitStatus(err error, stderr io.Writer) int {
	var exited *exec.ExitError
	switch {
	case err == nil:
		return 0
	case !errors.As(err, &exited):
		_, _ = fmt.Fprintf(stderr, "verdict: the agent could not be started: %v\n", err)
		return exitNotStarted
	}
	if status, ok := exited.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return exitSignaled + int(status.Signal())
	}
	return exited.ExitCode()
}

// inherited takes the descriptor fd names from the sandbox. It is closed once
// copied, and the copy closes on exec, so the agent starts with neither.
func inherited(fd string) (*net.UnixConn, error) {
	n, err := strconv.Atoi(fd)
	if err != nil || n < ControlFD {
		return nil, jq.NewErrf("%q names no inherited descriptor", fd)
	}
	file := os.NewFile(uintptr(n), "control")
	defer func() { _ = file.Close() }()
	return unixConn(file)
}

// serve listens on the proxy port, where the agent speaks to the proxy itself,
// and on each listed port, where it believes it speaks to the host's service.
func serve(control *net.UnixConn, proxyPort, forwards string) error {
	raw := func(context.Context) (net.Conn, error) { return handOver(control) }
	if err := listen(proxyPort, raw); err != nil {
		return err
	}
	if forwards == noForwards {
		return nil
	}
	auth := ""
	if proxy, err := url.Parse(os.Getenv("HTTPS_PROXY")); err == nil {
		auth = userAuth(proxy.User)
	}
	for port := range strings.SplitSeq(forwards, ",") {
		if err := listen(port, forwarded(raw, net.JoinHostPort(localhost, port), auth)); err != nil {
			return err
		}
	}
	return nil
}

// forwarded connects to the proxy and asks it for the host's target.
func forwarded(proxy opener, target, auth string) opener {
	return func(ctx context.Context) (net.Conn, error) {
		conn, err := proxy(ctx)
		if err != nil {
			return nil, err
		}
		tunneled, err := connect(conn, target, auth)
		if err != nil {
			_ = conn.Close()
		}
		return tunneled, err
	}
}

// listen carries every connection to port on either loopback address to what
// open returns. The listeners live as long as the relay does.
func listen(port string, open opener) error {
	for _, host := range []string{loopback4, loopback6} {
		ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", net.JoinHostPort(host, port))
		if err != nil {
			if host == loopback6 {
				continue // a host with IPv6 turned off
			}
			return err //nolint:wrapcheck // the caller prints it
		}
		go accept(ln, open)
	}
	return nil
}

func accept(ln net.Listener, open opener) {
	for {
		client, err := ln.Accept()
		if err != nil {
			return
		}
		go carry(client, open, relayLinger)
	}
}

// carry ends once both sides have. After the host's side has, a client that
// sends nothing for linger is let go: the host may have closed the whole
// connection, which only a write would show.
func carry(client net.Conn, open opener, linger time.Duration) {
	defer func() { _ = client.Close() }()
	remote, err := open(context.Background())
	if err != nil {
		return
	}
	defer func() { _ = remote.Close() }()
	var finished atomic.Bool
	silent := time.AfterFunc(linger, func() {
		_ = client.Close()
		_ = remote.Close()
	})
	silent.Stop()
	defer silent.Stop()
	sent := touching{from: client, touch: func() {
		if finished.Load() {
			silent.Reset(linger)
		}
	}}
	splice(client, sent, remote, ending{from: remote, ended: func() {
		finished.Store(true)
		silent.Reset(linger)
	}})
}

// ending reports the read that finds there is nothing more.
type ending struct {
	from  io.Reader
	ended func()
}

// Read implements [io.Reader].
func (e ending) Read(b []byte) (int, error) {
	n, err := e.from.Read(b)
	if err != nil {
		e.ended()
	}
	return n, err //nolint:wrapcheck // io.Copy reads io.EOF itself
}
