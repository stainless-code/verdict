package extensioncore_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/testenv"
)

// These tests ask a real sandbox for each kind of memory the cap cannot
// count. Every program holds more than its cap if it is given what it asks
// for, so one that reports "held" ran past the limit.

// probe is a program that runs python and reports the last line it printed.
func probe(script string) string {
	return `cat >/dev/null
got=$(/usr/bin/python3 -I -c '` + script + `' 2>&1 | tail -1 | tr -cd 'a-zA-Z0-9_.: /-')
printf '%s\n' '` + hello + `'
printf '{"type":"result","status":"incomplete","reason":"%s","candidates":[]}\n' "$got"`
}

// requirePython skips a host that has no interpreter to write the probes in.
func requirePython(t *testing.T, goos string) {
	t.Helper()
	if runtime.GOOS != goos {
		t.Skip("a probe of the " + goos + " sandbox")
	}
	requireSandbox(t)
	if _, err := os.Stat("/usr/bin/python3"); err != nil {
		testenv.SkipMechanismf(t, "no python3: %v", err)
	}
}

// answers runs each probe and requires what it reports. The home holds a
// directory of logins, which the sandbox hides under a mount of its own.
func answers(t *testing.T, probes []asks) {
	t.Helper()
	home := outsideTemp(t)
	plant(t, filepath.Join(home, ".ssh", "key"))
	for _, tc := range probes {
		t.Run(tc.name, func(t *testing.T) { answer(t, home, tc) })
	}
}

func answer(t *testing.T, home string, tc asks) {
	t.Helper()
	ext := fixture(t, probe(tc.script))
	ext.MemoryMiB = 128
	h := host(t, "")
	h.Env[0] = "HOME=" + home
	got, err := h.Scan(t.Context(), &ext, content())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.Reason, tc.want) {
		t.Errorf("the program reports %q, want %q", got.Reason, tc.want)
	}
}

type asks struct{ name, script, want string }

// attempt prints held when body runs to its end, and the error otherwise.
func attempt(body string) string {
	return "import ctypes, mmap, os, sys\n" +
		"libc = ctypes.CDLL(None, use_errno=True)\n" +
		"def check(result):\n" +
		"    if result == -1:\n" +
		"        raise OSError(ctypes.get_errno(), os.strerror(ctypes.get_errno()))\n" +
		"    return result\n" +
		"try:\n" + body +
		"    print(\"held\")\n" +
		"except Exception as e:\n" +
		"    print(type(e).__name__ + \": \" + str(e))\n"
}

const probeBytes = 256 << 20

// linuxProbes name each call by number where libc may not export it.
func linuxProbes() []asks {
	size := strconv.Itoa(probeBytes)
	memfd, memfdSecret, keyctl := "319", "447", "250"
	if runtime.GOARCH == "arm64" {
		memfd, keyctl = "279", "219"
	}
	write := func(path string) string {
		return "    f = os.open(\"" + path + "\", os.O_WRONLY | os.O_CREAT, 0o600)\n" +
			"    for i in range(256):\n" +
			"        os.write(f, bytes(1 << 20))\n"
	}
	return []asks{
		{name: "dev shm", script: attempt(write("/dev/shm/held")), want: "Read-only file system"},
		{name: "dev", script: attempt(write("/dev/held")), want: "Read-only file system"},
		{name: "memfd_create", want: "Function not implemented", script: attempt(
			"    f = check(libc.syscall(" + memfd + ", b\"held\", 0))\n" +
				"    for i in range(256):\n" +
				"        os.write(f, bytes(1 << 20))\n")},
		{name: "memfd_secret", want: "Function not implemented", script: attempt(
			"    check(libc.syscall(" + memfdSecret + ", 0))\n")},
		{name: "pages spliced into a pipe", want: "Operation not permitted", script: attempt(
			"    class Span(ctypes.Structure):\n" +
				"        _fields_ = [(\"at\", ctypes.c_void_p), (\"size\", ctypes.c_size_t)]\n" +
				"    page = mmap.mmap(-1, 4096, flags=mmap.MAP_PRIVATE | mmap.MAP_ANONYMOUS)\n" +
				"    span = Span(ctypes.addressof(ctypes.c_char.from_buffer(page)), 4096)\n" +
				"    r, w = os.pipe()\n" +
				"    check(libc.vmsplice(w, ctypes.byref(span), ctypes.c_size_t(1), 0))\n")},
		{name: "System V segment", want: "Operation not permitted", script: attempt(
			"    check(libc.shmget(0, ctypes.c_size_t(" + size + "), 0o1600))\n")},
		{name: "shared anonymous mapping", want: "Operation not permitted", script: attempt(
			"    mmap.mmap(-1, " + size + ", flags=mmap.MAP_SHARED | mmap.MAP_ANONYMOUS)\n")},
		{name: "shared mapping of dev zero", want: "No such device", script: attempt(
			"    f = os.open(\"/dev/zero\", os.O_RDWR)\n" +
				"    mmap.mmap(f, " + size + ", flags=mmap.MAP_SHARED)\n")},
		{name: "user namespace", want: "Operation not permitted", script: attempt(
			"    check(libc.unshare(0x10000000 | 0x00020000))\n")},
		{name: "mount", want: "Operation not permitted", script: attempt(
			"    check(libc.mount(b\"tmpfs\", b\"/tmp\", b\"tmpfs\", 0, None))\n")},
		// Not memory: a key in your session's keyring is a login no mount hides.
		// KEYCTL_GET_KEYRING_ID of the session keyring.
		{name: "session keyring", want: "Operation not permitted", script: attempt(
			"    check(libc.syscall(" + keyctl + ", 0, -3, 0))\n")},
		{name: "capabilities", want: "0000000000000000 held", script: "status = open(\"/proc/self/status\").read()\n" +
			"print(status.split(\"CapEff:\")[1].split()[0], \"held\")\n"},
		// What is left to write is on disk, in the run's own directory.
		{name: "writable memory filesystems", want: "none held", script: writableMemory},
	}
}

// writableMemory names every directory or file of a memory filesystem the
// program can write. A mount that a later one covers, or that sits where this
// user may not look, is in the table and no path reaches it.
const writableMemory = `import os, stat
held = []
for line in open("/proc/self/mountinfo"):
    fields = line.split()
    if fields[fields.index("-") + 1] not in ("tmpfs", "ramfs", "devtmpfs"):
        continue
    at = fields[4].replace("\\040", " ")
    try:
        mode, flags = os.stat(at).st_mode, os.statvfs(at).f_flag
    except (FileNotFoundError, NotADirectoryError, PermissionError):
        continue
    if not flags & os.ST_RDONLY and not stat.S_ISCHR(mode) and os.access(at, os.W_OK):
        held.append(at)
print(" ".join(held) or "none", "held")
`

func TestSharedMemoryIsRefusedOnLinux(t *testing.T) {
	requirePython(t, "linux")
	answers(t, linuxProbes())
}
