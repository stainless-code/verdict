package run

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/jq"
)

// A row whose non-interactive run is a client of a loopback server it starts
// itself (opencode's `run`) would dial a port the kernel picked, and no
// profile rule can name that. A macOS review launch of such a row therefore
// runs the server first, on a port verdict chose, and starts the client
// against it: the profile allows that one port, over IPv4 alone, and denies the
// rest of the loopback, as for every other row. Both processes run inside the
// launch's sandbox, one launch wrapper around a small shell script, so the
// launch is still one process tree with one watchdog, one exit status and one
// stdout.
//
// A port that another process holds on 127.0.0.1 when the server starts fails
// the server: an explicit port never moves to another, so the launch ends
// without the client ever starting. A holder on the wildcard address does not
// stop the server from binding 127.0.0.1 beside it; the server then serves and
// answers the credential it was started with (measured against opencode
// 2.5.1), and no other process on the host is allowed to the agent.

// attachScript is the launch wrapper: it starts the server on the chosen port
// with a credential of its own, waits for the server to say it listens (on that
// port, in its own log), runs the client against it with the arguments the
// launch would have run, and stops the server after. The %-verbs are the
// catalog row's constants and the port, each shell-quoted by attachArgv; the
// agent binary and the client's arguments arrive as the script's own.
//
// The server's standard input is a pipe the script holds open: `--stdio` ends
// a server that finds EOF at startup, and only then. It is not a lease:
// opencode 2.5.1 keeps running after the writer closes (measured), so it ends
// the server itself. It sends SIGTERM and waits for the exit, which takes about
// 70 ms (measured), and falls back to SIGKILL after two seconds, leaving a
// `killed` marker. A crash or a timeout of the script itself is left to the
// launch's process-group kill, which reaches the server in the same group.
//
// The log is created before the server's job starts: the job opens the pipe's
// read end only after its own redirection succeeds, and a write end opened
// without a reader would block the script before its readiness clock starts.
//
// The server's exit is read from a marker file its job writes, not from the
// server's pid: an exited child stays signalable until it is waited for, and
// the sandbox forbids listing processes.
const attachScript = `bin=$1; shift
dir=${TMPDIR:?}/attach
/bin/mkdir "$dir" && /usr/bin/mkfifo "$dir/stdin" && : >"$dir/log" || exit 70
pw=$(/usr/bin/head -c 24 /dev/urandom | /usr/bin/base64 | /usr/bin/tr -d '=+/\n')
[ -n "$pw" ] || { echo 'verdict: no credential for the private server' >&2; exit 70; }
%[1]s="$pw"; export %[1]s
{
  "$bin" %[2]s %[3]s <"$dir/stdin" 3>&- &
  echo $! >"$dir/pid"
  wait $!
  : >"$dir/exited"
} >"$dir/log" 2>&1 &
job=$!
exec 3>"$dir/stdin"
stop() {
  [ -e "$dir/exited" ] || kill "$(/bin/cat "$dir/pid" 2>/dev/null)" 2>/dev/null
  i=0
  while [ ! -e "$dir/exited" ] && [ "$i" -lt 20 ]; do /bin/sleep 0.1; i=$((i+1)); done
  if [ ! -e "$dir/exited" ]; then
    : >"$dir/killed"
    kill -9 "$(/bin/cat "$dir/pid" 2>/dev/null)" 2>/dev/null
  fi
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

// pickLoopbackPort chooses a port nothing listens on 127.0.0.1 now. The
// profile allows the port over IPv4 alone, so another process holding it on
// ::1 is outside the rule and needs no probe. A var, not a func, only for the
// tests that prove a port taken after the choice fails the launch instead of
// moving it.
var pickLoopbackPort = func(ctx context.Context) (int, error) {
	var lc net.ListenConfig
	l, err := lc.Listen(ctx, "tcp4", "127.0.0.1:0")
	if err != nil {
		return 0, jq.Sealed("listen on 127.0.0.1", err)
	}
	defer func() { _ = l.Close() }()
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
// `tcp4` limits it to IPv4 (the server binds 127.0.0.1): with `ip`, Seatbelt's
// `localhost` would admit [::1]:port too (measured on macOS).
func serverRules(port int) string {
	if port <= 0 {
		return ""
	}
	return `(allow network-outbound (remote tcp4 "localhost:` + strconv.Itoa(port) + `"))`
}
