package verifycore

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/hostsandbox"
)

// TestBwrapHidesACredentialCreatedDuringTheCommand proves the Linux sandbox,
// against the real bubblewrap, keeps out what the host writes while the command
// runs: a credential in a directory that was absent at launch, one in a
// directory that was there, and one renamed onto a file hidden at launch.
func TestBwrapHidesACredentialCreatedDuringTheCommand(t *testing.T) {
	requireBwrap(t)
	root, home := t.TempDir(), homeOutsideTmp(t)
	writeSandboxFile(t, filepath.Join(root, ".git", "HEAD"), "ref: refs/heads/main\n")
	writeSandboxFile(t, filepath.Join(home, ".netrc"), "old")
	writeSandboxFile(t, filepath.Join(home, ".ssh", "known_hosts"), "hosts")
	writeSandboxFile(t, filepath.Join(home, "visible.txt"), "visible")
	fifo := filepath.Join(root, "go.fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home}
	ctx, cancel := probeContext()
	defer cancel()
	sb, ref := prepareSandbox(ctx, coreexec.Watchdog{}, root, root,
		sandboxInputs{childEnv: env, accountHome: home}, false)
	if ref != nil {
		t.Fatalf("prepareSandbox: %v", ref)
	}
	t.Cleanup(func() { closeSandbox(t, sb) })

	late := []string{".aws/credentials", ".netrc", ".ssh/id_new", ".config/gcloud/credentials.db"}
	wrote := make(chan error, 1)
	go func() { wrote <- writeWhileRunning(home, fifo, late) }()
	res := runWrapped(t, sb, env, root, `cat go.fifo >/dev/null; cat "$HOME/visible.txt"; echo; `+
		`for f in `+strings.Join(late, " ")+`; do `+
		`if [ "$(cat "$HOME/$f" 2>/dev/null)" = late ]; then echo "$f=readable"; else echo "$f=hidden"; fi; done`)
	// Releases the writer if the command ended before it opened the fifo.
	if reader, err := os.OpenFile(fifo, os.O_RDONLY|syscall.O_NONBLOCK, 0); err == nil {
		defer func() { _ = reader.Close() }()
	}
	if err := <-wrote; err != nil {
		t.Fatal(err)
	}
	want := "visible\n.aws/credentials=hidden\n.netrc=hidden\n.ssh/id_new=hidden\n" +
		".config/gcloud/credentials.db=hidden\n"
	if res.ExitCode != 0 || res.Stdout != want {
		t.Errorf("command = %d, stderr %q, stdout:\n%s\nwant:\n%s", res.ExitCode, res.Stderr, res.Stdout, want)
	}
}

// writeWhileRunning waits for the command to open fifo, renames a new file
// onto each of rels under home, then lets the command go on.
func writeWhileRunning(home, fifo string, rels []string) (err error) {
	gate, err := os.OpenFile(fifo, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := gate.Close(); err == nil {
			err = cerr
		}
	}()
	for _, rel := range rels {
		if err := renameOnto(filepath.Join(home, rel)); err != nil {
			return err
		}
	}
	return nil
}

// renameOnto writes a new file beside path and renames it over it.
func renameOnto(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(path+".new", []byte("late"), 0o600); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}

// requireBwrap skips a host whose bubblewrap cannot make the sandbox.
func requireBwrap(t *testing.T) {
	t.Helper()
	ctx, cancel := probeContext()
	defer cancel()
	home := t.TempDir()
	root := t.TempDir()
	writeSandboxFile(t, filepath.Join(root, ".git", "HEAD"), "ref: refs/heads/main\n")
	if _, ref := prepareSandbox(ctx, coreexec.Watchdog{}, root, root,
		sandboxInputs{childEnv: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home}, accountHome: home},
		false); ref != nil {
		t.Skipf("no usable bubblewrap: %v", ref)
	}
}

// homeOutsideTmp is a new home the sandbox's own /tmp does not already hide.
func homeOutsideTmp(t *testing.T) string {
	t.Helper()
	base, err := os.UserCacheDir()
	if err != nil || os.MkdirAll(base, 0o700) != nil {
		t.Skipf("no cache directory to make a home in: %v", err)
	}
	home, err := os.MkdirTemp(base, "verdict-verify-test-") //nolint:usetesting // t.TempDir sits under /tmp
	if err != nil {
		t.Skipf("no home outside /tmp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	if hostsandbox.Within(home, sandboxHostTmpDir) {
		t.Skip("the cache directory is under /tmp, so nothing here could leak")
	}
	return home
}
