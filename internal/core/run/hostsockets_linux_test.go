package run

import (
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"unsafe"

	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/testenv"
)

const (
	sessionKeyring = -3
	userKeyring    = -4
	keySetPerm     = 5
	keyRevoke      = 3
	keyLink        = 8
	keyRead        = 11
	// ownerAll lets any process of the key's owner read it, whatever its
	// session, so the test does not depend on the thread that forks.
	ownerAll = 0x3f3f0000
)

// readKey is the stand-in agent's attempt on a key, by its serial number.
func readKey(serial string) string {
	key, err := strconv.Atoi(serial)
	if err != nil {
		return err.Error()
	}
	buf := make([]byte, 64)
	n, _, errno := syscall.Syscall6(syscall.SYS_KEYCTL, keyRead, uintptr(key),
		uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), 0, 0)
	if errno != 0 {
		return "refused (" + errno.Error() + ")"
	}
	return "read " + string(buf[:n])
}

// plantKey puts a key where a login stored in the keyring would be. It is
// made in this thread's session keyring, where alone its owner may set it, and
// then linked into the user's.
func plantKey(t *testing.T) string {
	t.Helper()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	desc, payload := "verdict-review-test-"+strconv.Itoa(os.Getpid())+"-"+t.Name(), []byte("planted")
	kind, name := []byte("user\x00"), []byte(desc+"\x00")
	session, user := sessionKeyring, userKeyring
	key, _, errno := syscall.Syscall6(syscall.SYS_ADD_KEY, uintptr(unsafe.Pointer(&kind[0])),
		uintptr(unsafe.Pointer(&name[0])), uintptr(unsafe.Pointer(&payload[0])), uintptr(len(payload)),
		uintptr(session), 0)
	if errno != 0 {
		testenv.SkipMechanismf(t, "no kernel keyring here: %v", errno)
	}
	// Revoked, not unlinked: the session keyring holds it too, and can outlive
	// this process.
	t.Cleanup(func() {
		_, _, _ = syscall.Syscall(syscall.SYS_KEYCTL, keyRevoke, key, 0) //nolint:errcheck // best effort
	})
	for _, call := range [][2]uintptr{{keySetPerm, ownerAll}, {keyLink, uintptr(user)}} {
		if _, _, errno := syscall.Syscall(syscall.SYS_KEYCTL, call[0], key, call[1]); errno != 0 {
			testenv.SkipMechanismf(t, "the key cannot be shared with a child: %v", errno)
		}
	}
	serial := strconv.Itoa(int(key))
	if got := readKey(serial); got != "read planted" {
		testenv.SkipMechanismf(t, "the key cannot be read outside the sandbox either: %s", got)
	}
	return serial
}

// plantDaemonSocket is a daemon's socket where the review sandbox shows it.
func plantDaemonSocket(t *testing.T) string {
	t.Helper()
	path := filepath.Join(visibleTempDir(t), "s")
	bannerListener(t, "unix", path, "host-daemon")
	conn, err := (&net.Dialer{}).DialContext(t.Context(), "unix", path)
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	return path
}

func assertLog(t *testing.T, log string, want ...string) {
	t.Helper()
	for _, line := range want {
		if !strings.Contains(log, line) {
			t.Errorf("the agent's log lacks %q:\n%s", line, log)
		}
	}
}

// TestLinuxReviewReachesNoHostSocket: a socket with a path belongs to no
// network namespace, and no mount hides a kernel keyring. The launch still
// reaches its provider.
func TestLinuxReviewReachesNoHostSocket(t *testing.T) {
	t.Parallel()
	requireOwnNetwork(t)
	probe := probeReview(t, "", envProbeSocket+"="+plantDaemonSocket(t), envProbeKey+"="+plantKey(t))
	assertLog(t, probe.log,
		"socket=unreachable (dial unix", "socket: operation not permitted", "abstract=unreachable",
		"keyring=refused (operation not permitted)", "provider=200 stub-provider", "listed=reached listed-service")
	for _, warned := range probe.warnings {
		if strings.Contains(warned, "unix socket") {
			t.Errorf("a launch with no allowance warned %q", warned)
		}
	}
}

// TestLinuxReviewUnixSocketsAreTheOperatorsToOpen: the settings file opens
// them, with a warning, and leaves the keyring and the network closed.
func TestLinuxReviewUnixSocketsAreTheOperatorsToOpen(t *testing.T) {
	t.Parallel()
	requireOwnNetwork(t)
	probe := probeReview(t, `,"review_unix_sockets":true`,
		envProbeSocket+"="+plantDaemonSocket(t), envProbeKey+"="+plantKey(t))
	assertLog(t, probe.log, "socket=reached host-daemon", "abstract=unreachable",
		"keyring=refused (operation not permitted)")
	assertWarning(t, probe.warnings, "sandbox.review_unix_sockets")
}

// TestLinuxReviewRefusesWithoutTheFilter: a bubblewrap that cannot load it is
// not a missing sandbox, which would run a self-confining agent bare.
func TestLinuxReviewRefusesWithoutTheFilter(t *testing.T) {
	t.Parallel()
	root := confinedRoot(t)
	bwrap := plantStub(t, hostsandbox.BwrapTool, "#!/bin/sh\n"+
		"case \" $* \" in *' --seccomp '*) echo 'bwrap: prctl(PR_SET_SECCOMP): Invalid argument' >&2; exit 1 ;; esac\n")
	ran := filepath.Join(t.TempDir(), "ran")
	claude := plantStub(t, "claude", "#!/bin/sh\n: > "+shellLiteral(ran)+"\n")
	req := request(root, &capturedHost{})
	req.Environ = append(req.Environ, "HOME="+visibleTempDir(t), "PATH="+os.Getenv("PATH"))
	req.LookPath = func(name string) (string, error) {
		if name == hostsandbox.BwrapTool {
			return bwrap, nil
		}
		return claude, nil
	}
	_, ref := Run(t.Context(), req)
	if ref == nil || ref.Code != codeReviewSandboxUnavailable || !strings.Contains(ref.Message, "system call filter") {
		t.Errorf("ref = %+v, want %s naming the system call filter", ref, codeReviewSandboxUnavailable)
	}
	if _, err := os.Stat(ran); !os.IsNotExist(err) {
		t.Errorf("the agent ran without the filter (%v)", err)
	}
}

// TestPlantedKeyEndsWithItsTest: the session keyring can outlive the test
// process, and every key left in it counts against the user's quota.
func TestPlantedKeyEndsWithItsTest(t *testing.T) {
	t.Parallel()
	var serial string
	t.Run("planted", func(t *testing.T) { serial = plantKey(t) })
	if serial == "" {
		t.Skip("no key was planted")
	}
	if got := readKey(serial); got != "refused ("+syscall.EKEYREVOKED.Error()+")" {
		t.Errorf("reading the key after its test: %s, want it revoked", got)
	}
}
