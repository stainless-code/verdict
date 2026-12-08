package extensioncore_test

import (
	"context"
	"io/fs"
	"net"
	"os"
	osexec "os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	extensioncore "github.com/stainless-code/verdict/internal/core/extension"
	"github.com/stainless-code/verdict/internal/shellquote"
	"github.com/stainless-code/verdict/internal/testenv"
)

// usesTool is a program that runs its tool and reports both of their names.
func usesTool(name string) string {
	return `request=$(cat)
tool=$(printf '%s' "$request" | sed -n 's/.*"engine":"\([^"]*\)".*/\1/p')
ran=$("$tool")
printf '%s\n' '` + hello + `'
printf '{"type":"result","status":"incomplete","reason":"ran ` + name + ` %s","candidates":[]}\n' "$ran"`
}

// withTool is a program and a tool, both of the first version, and the writes
// that put a second version of each at the listed path.
func withTool(t *testing.T) (ext config.PersonalExtension, swapProgram, swapTool func()) {
	t.Helper()
	ext = fixture(t, usesTool("old-program"))
	engine := filepath.Join(t.TempDir(), "engine")
	body := "#!/bin/sh\necho old-tool\n"
	writeExecutable(t, engine, body)
	ext.Tools = []config.PersonalExtensionTool{{Name: "engine", Path: engine, SHA256: digestOf(body)}}
	return ext,
		func() { writeExecutable(t, ext.Path, "#!/bin/sh\n"+usesTool("new-program")+"\n") },
		func() { writeExecutable(t, engine, "#!/bin/sh\necho new-tool\n") }
}

// swapping runs swap once the run's copies are made, before its first process.
type swapping struct{ swap func() }

func (s *swapping) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	if s.swap != nil {
		s.swap()
		s.swap = nil
	}
	return coreexec.Watchdog{}.Run(ctx, cmd)
}

// TestSwappedBytesDoNotRun pins that what runs is what was verified, whatever
// is at the listed paths by then.
func TestSwappedBytesDoNotRun(t *testing.T) {
	requireSandbox(t)
	ext, program, tool := withTool(t)
	h := host(t, "")
	h.Commander = &swapping{swap: func() { program(); tool() }}
	got, err := h.Scan(t.Context(), &ext, content())
	if err != nil {
		t.Fatal(err)
	}
	if got.Reason != "ran old-program old-tool" {
		t.Errorf("reason = %q, want the verified program and tool", got.Reason)
	}
}

// TestBytesSwappedBeforeTheCopyAreRefused pins the same for a file replaced
// between the first look at it and the run's copy.
func TestBytesSwappedBeforeTheCopyAreRefused(t *testing.T) {
	requireSandbox(t)
	for what, pick := range map[string]int{"the program at": 0, "the tool engine at": 1} {
		t.Run(what, func(t *testing.T) {
			ext, program, tool := withTool(t)
			swap := []func(){program, tool}[pick]
			late := content()
			fill := late.Fill
			late.Fill = func(ctx context.Context, view string) ([]string, error) {
				swap()
				return fill(ctx, view)
			}
			refusedUnrun(t, host(t, ""), &ext, late, "extension-digest-mismatch", what)
		})
	}
}

// refusedUnrun scans, and requires the refusal with nothing started.
func refusedUnrun(t *testing.T, h *extensioncore.Host, ext *config.PersonalExtension, seen extensioncore.Content,
	code, text string,
) {
	t.Helper()
	ran := &recorder{}
	h.Commander = ran
	_, err := h.Scan(t.Context(), ext, seen)
	wantRefusal(t, err, code, text)
	if ran.runs != 0 {
		t.Errorf("%d processes were started", ran.runs)
	}
}

// TestRunDirectoryMustBeYours pins where a run's copies may be made.
func TestRunDirectoryMustBeYours(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("no extension sandbox on " + runtime.GOOS)
	}
	ext := fixture(t, "exit 0")
	checkout := outsideTemp(t)
	for name, tc := range map[string]struct {
		text string
		env  []string
	}{
		"below a shared directory": {
			env: []string{"XDG_CACHE_HOME=" + filepath.Join(shared(t), "cache")}, text: "another user can write",
		},
		"inside the checkout": {
			env: []string{"XDG_CACHE_HOME=" + filepath.Join(checkout, "cache")}, text: "inside the reviewed checkout",
		},
		"nowhere": {env: []string{"XDG_CACHE_HOME=", "HOME="}, text: "no cache directory"},
	} {
		t.Run(name, func(t *testing.T) {
			h := host(t, checkout)
			h.Env = append(h.Env, tc.env...)
			refusedUnrun(t, h, &ext, content(), "extension-sandbox-unavailable", tc.text)
		})
	}
}

// shared is a new directory every user can write to.
func shared(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	chmod(t, dir, 0o777|fs.ModeSticky)
	return dir
}

func chmod(t *testing.T, path string, mode fs.FileMode) {
	t.Helper()
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

// plantLogins puts a file at every login path the catalog declares under home,
// and returns the files.
func plantLogins(t *testing.T, home string) []string {
	t.Helper()
	var declared []string
	for _, row := range agentcatalog.All() {
		if row.Logins != nil {
			declared = append(declared, row.Logins.Files...)
		}
	}
	// A path another one is below is a directory: the longer one goes first.
	slices.SortFunc(declared, func(a, b string) int { return len(b) - len(a) })
	var planted []string
	for _, file := range slices.Compact(declared) {
		path := filepath.Join(home, filepath.FromSlash(file))
		if info, err := os.Stat(path); err == nil && info.IsDir() {
			path = filepath.Join(path, "canary")
		}
		plant(t, path)
		planted = append(planted, path)
	}
	return planted
}

// reading is the program that reports the number of every file it could read.
func reading(paths []string) string {
	var tries strings.Builder
	for i, path := range paths {
		tries.WriteString("cat " + shellquote.Arg(path) + " >/dev/null 2>&1 && got=\"$got " + strconv.Itoa(i) + "\"\n")
	}
	return "cat >/dev/null\ngot=\n" + tries.String() + "printf '%s\\n' '" + hello + "'\n" +
		`printf '{"type":"result","status":"incomplete","reason":"read:%s","candidates":[]}\n' "$got"`
}

// TestNoLoginIsReadable plants a login at every place the catalog declares,
// beside one the environment moved and the copies a token refresh leaves, and
// expects a program to read none of them.
func TestNoLoginIsReadable(t *testing.T) {
	requireSandbox(t)
	home, moved := outsideTemp(t), outsideTemp(t)
	logins := plantLogins(t, home)
	if len(logins) < 20 {
		t.Fatalf("the catalog declares %d login files; the test reads it wrong", len(logins))
	}
	others := []string{
		filepath.Join(home, ".codex", "auth.json.tmp-refresh"),
		filepath.Join(home, ".aws", "credentials"),
		filepath.Join(moved, "auth.json"),
		filepath.Join(moved, "auth.json.tmp-refresh"),
	}
	control := filepath.Join(home, "readable")
	plant(t, append(slices.Clone(others), control)...)
	paths := append(append(slices.Clone(logins), others...), control)
	ext := fixture(t, reading(paths))
	h := host(t, "")
	h.Env[0] = "HOME=" + home
	h.Env = append(h.Env, "CODEX_HOME="+moved)
	got, err := h.Scan(t.Context(), &ext, content())
	if err != nil {
		t.Fatal(err)
	}
	var read []string
	for number := range strings.FieldsSeq(strings.TrimPrefix(got.Reason, "read:")) {
		i, err := strconv.Atoi(number)
		if err != nil {
			t.Fatalf("reason = %q", got.Reason)
		}
		read = append(read, paths[i])
	}
	if !slices.Equal(read, []string{control}) {
		t.Errorf("the program read %q, want only the file that is no login, %q", read, control)
	}
}

// TestNothingOutlivesARun pins that a process with a session of its own and no
// parent ends with the run. macOS has no process namespace, so there the run
// is refused as well.
func TestNothingOutlivesARun(t *testing.T) {
	requireSandbox(t)
	if _, err := osexec.LookPath("perl"); err != nil {
		t.Skip("no perl")
	}
	seconds := "600." + strconv.Itoa(os.Getpid())
	ext := fixture(t, `cat >/dev/null
perl -MPOSIX=setsid -e 'fork and exit; setsid; fork and exit; exec "sleep", $ARGV[0]' `+seconds+` </dev/null >/dev/null 2>&1
printf '%s\n' '`+hello+`' '{"type":"result","status":"complete","candidates":[]}'`)
	_, err := host(t, "").Scan(t.Context(), &ext, content())
	if runtime.GOOS == "darwin" {
		wantRefusal(t, err, "extension-failed", "left processes running behind it")
	} else if err != nil {
		t.Fatal(err)
	}
	testenv.Until(t, func() bool { return !commandRuns(t, "sleep "+seconds) })
}

// commandRuns reports whether some process of the host runs exactly command.
func commandRuns(t *testing.T, command string) bool {
	t.Helper()
	out, err := osexec.CommandContext(t.Context(), "ps", "-axo", "command=").Output()
	if err != nil {
		t.Skipf("no ps: %v", err)
	}
	return slices.Contains(strings.Split(strings.TrimSpace(string(out)), "\n"), command)
}

const dial = `import socket,sys; socket.socket(socket.AF_UNIX).connect(sys.argv[1])`

// dialable is a unix socket that answers a connection from outside any sandbox.
func dialable(t *testing.T) string {
	t.Helper()
	socket := filepath.Join(outsideTemp(t), "s")
	var listen net.ListenConfig
	listener, err := listen.Listen(t.Context(), "unix", socket)
	if err != nil {
		t.Skipf("no unix socket here: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go acceptAndClose(listener)
	out, err := osexec.CommandContext(t.Context(), "/usr/bin/python3", "-I", "-c", dial, socket).CombinedOutput()
	if err != nil {
		t.Skipf("python3 cannot reach the socket outside the sandbox either: %v: %s", err, out)
	}
	return socket
}

func acceptAndClose(listener net.Listener) {
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		_ = conn.Close()
	}
}

// TestNoHostSocketIsReachable pins that a daemon's unix socket answers no
// program, wherever it sits.
func TestNoHostSocketIsReachable(t *testing.T) {
	requireSandbox(t)
	if _, err := os.Stat("/usr/bin/python3"); err != nil {
		t.Skip("no python3")
	}
	socket := dialable(t)
	ext := fixture(t, `cat >/dev/null
got=refused
/usr/bin/python3 -I -c '`+dial+`' `+shellquote.Arg(socket)+` >/dev/null 2>&1 && got=connected
printf '%s\n' '`+hello+`'
printf '{"type":"result","status":"incomplete","reason":"%s","candidates":[]}\n' "$got"`)
	got, err := host(t, "").Scan(t.Context(), &ext, content())
	if err != nil {
		t.Fatal(err)
	}
	if got.Reason != "refused" {
		t.Errorf("reason = %q, want the connection refused", got.Reason)
	}
}
