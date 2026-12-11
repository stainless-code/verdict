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

// A port that another process holds on 127.0.0.1 when the server starts fails
// the server: an explicit port never moves to another. A holder on the wildcard
// address does not stop the server from binding 127.0.0.1 beside it (measured
// against opencode 2.5.1).

// The server's standard input is a pipe the script holds open: `--stdio` ends
// a server that finds EOF at startup, and only then. It is not a lease:
// opencode 2.5.1 keeps running after the writer closes (measured).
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

func (st *state) attachesServer(box *reviewBox, def *agentcatalog.Launch) bool {
	return box.mechanism == hostsandbox.SandboxExecTool && def.Server != nil &&
		spelledFlag(def.Server.OwnedFlags, st.req.PassThrough, false) == ""
}

func attachArgv(def *agentcatalog.Launch, argv []string, port int) []string {
	srv := def.Server
	number := strconv.Itoa(port)
	script := fmt.Sprintf(attachScript, srv.Password,
		shellWords(srv.Serve), number, shellQuote(fmt.Sprintf(srv.Ready, port)),
		shellQuote(srv.Flag), shellQuote(fmt.Sprintf(srv.URL, port)))
	out := []string{"/bin/sh", "-c", script, "verdict-attach", argv[0]}
	return append(out, argv[1:]...)
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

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
