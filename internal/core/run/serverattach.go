package run

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"syscall"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/jq"
)

// A row whose non-interactive run is a client of a loopback server it starts
// itself (opencode's `run`) would dial a port the kernel picked, and no
// profile rule can name that. A macOS review launch of such a row therefore
// runs the server first, on a port verdict chose, and starts the client
// against it: the profile allows that one port and denies the rest of the
// loopback, as for every other row. Both processes run inside the launch's
// sandbox, one launch wrapper around a small shell script, so the launch is
// still one process tree with one watchdog, one exit status and one stdout.
//
// A port that something else holds when the server starts fails the server:
// the row's own server never moves to another port, so the launch ends without
// the client ever starting, and the allowed port is never one a stranger owns.

// attachScript is the launch wrapper: it starts the server on the chosen port
// with a credential of its own and a pipe from the script as its standard
// input, which the server treats as its lease (it exits when the pipe closes,
// including when the watchdog kills the script), waits for the server to say it
// listens (on that port, in its own log), runs the client against it with the
// arguments the launch would have run, and closes the pipe after, killing the
// server only if it outlasts a grace period. The %-verbs are the catalog row's
// constants and the port, each shell-quoted by attachArgv; the agent binary
// and the client's arguments arrive as the script's own.
//
// The server's exit is read from a marker file its job writes, not from the
// server's pid: an exited child stays signalable until it is waited for, and
// the sandbox forbids listing processes.
const attachScript = `bin=$1; shift
dir=${TMPDIR:?}/attach
/bin/mkdir "$dir" && /usr/bin/mkfifo "$dir/lease" || exit 70
pw=$(/usr/bin/head -c 24 /dev/urandom | /usr/bin/base64 | /usr/bin/tr -d '=+/\n')
[ -n "$pw" ] || { echo 'verdict: no credential for the private server' >&2; exit 70; }
%[1]s="$pw"; export %[1]s
{
  "$bin" %[2]s %[3]s <"$dir/lease" 3>&- &
  echo $! >"$dir/pid"
  wait $!
  : >"$dir/exited"
} >"$dir/log" 2>&1 &
job=$!
exec 3>"$dir/lease"
stop() {
  exec 3>&-
  i=0
  while [ ! -e "$dir/exited" ] && [ "$i" -lt 30 ]; do /bin/sleep 0.1; i=$((i+1)); done
  [ -e "$dir/exited" ] || kill -9 "$(/bin/cat "$dir/pid")" 2>/dev/null
  wait "$job" 2>/dev/null
}
trap stop EXIT
trap 'exit 143' HUP INT TERM
n=0
until /usr/bin/grep -qxF %[4]s "$dir/log" 2>/dev/null; do
  if [ -e "$dir/exited" ]; then
    echo 'verdict: the private server exited before it listened:' >&2; /bin/cat "$dir/log" >&2; exit 70
  fi
  n=$((n+1))
  [ "$n" -le 600 ] || { echo 'verdict: the private server did not listen within 60s' >&2; exit 70; }
  /bin/sleep 0.1
done
sub=$1; shift
"$bin" "$sub" %[5]s %[6]s "$@" 3>&-
rc=$?
exit "$rc"
`

// attachPortTries bounds the search for a port free on every loopback family.
const attachPortTries = 16

// pickLoopbackPort chooses a port nothing listens on now, on 127.0.0.1 and
// where the host has one on ::1: the profile's rule names the port for both.
// A var, not a func, only for the test that proves a port taken after the
// choice fails the launch instead of moving it.
var pickLoopbackPort = func(ctx context.Context) (int, error) {
	var lc net.ListenConfig
	for range attachPortTries {
		v4, err := lc.Listen(ctx, "tcp4", "127.0.0.1:0")
		if err != nil {
			return 0, fmt.Errorf("listen on 127.0.0.1: %w", err)
		}
		port, err := listenerPort(v4)
		if err != nil {
			_ = v4.Close()
			return 0, err
		}
		v6, err := lc.Listen(ctx, "tcp6", "[::1]:"+strconv.Itoa(port))
		if v6 != nil {
			_ = v6.Close()
		}
		_ = v4.Close()
		// A host with no ::1 has nothing to collide with there; a taken port
		// there is a different port to try.
		if err == nil || !errors.Is(err, syscall.EADDRINUSE) {
			return port, nil
		}
	}
	return 0, jq.NewErr("no loopback port is free on both address families")
}

// listenerPort is the port a listener is bound to.
func listenerPort(l net.Listener) (int, error) {
	_, text, err := net.SplitHostPort(l.Addr().String())
	if err != nil {
		return 0, jq.Sealed("read the chosen port", err)
	}
	port, err := strconv.Atoi(text)
	if err != nil {
		return 0, jq.Sealed("read the chosen port", err)
	}
	return port, nil
}

// attachesServer reports whether this launch runs its row's server itself:
// macOS's profile applies, the row has a server to attach to, and the
// operator's `--` tail does not choose another one (which, with
// --allow-shell, is theirs to own, behind the same loopback denial).
func (st *state) attachesServer(box *reviewBox, def *agentcatalog.Launch) bool {
	return box.mechanism == hostsandbox.SandboxExecTool && def.Server != nil &&
		spelledFlag(def.Server.OwnedFlags, st.req.PassThrough, false) == ""
}

// attachArgv rewrites a launch's argv — the binary, the row's subcommand, the
// rest — into the wrapper script that runs the row's server on port and the
// client against it. The row's argv keeps its order: the server flag follows
// the subcommand, ahead of everything else.
func attachArgv(def *agentcatalog.Launch, argv []string, port int) []string {
	srv := def.Server
	number := strconv.Itoa(port)
	script := fmt.Sprintf(attachScript, srv.Password,
		shellWords(srv.Serve), number, shellQuote(fmt.Sprintf(srv.Ready, port)),
		shellQuote(srv.Flag), shellQuote(fmt.Sprintf(srv.URL, port)))
	out := []string{"/bin/sh", "-c", script, "verdict-attach", argv[0]}
	// The subcommand is the row's first fixed argument; with none the script
	// has nothing to put the flag after.
	return append(out, argv[1:]...)
}

// shellQuote is value as one single-quoted shell word.
func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

// shellWords is each of words shell-quoted, joined by spaces.
func shellWords(words []string) string {
	quoted := make([]string, len(words))
	for i, word := range words {
		quoted[i] = shellQuote(word)
	}
	return strings.Join(quoted, " ")
}

// serverRules is the one rule the attached server's port adds to the loopback
// denial: the launch reaches its own server and nothing else on the loopback.
func serverRules(port int) string {
	if port <= 0 {
		return ""
	}
	return `(allow network-outbound (remote ip "localhost:` + strconv.Itoa(port) + `"))`
}
