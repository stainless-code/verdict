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
func writeWhileRunning(home, fifo string, rels []string) error {
	return whileRunning(fifo, func() error {
		for _, rel := range rels {
			if err := renameOnto(filepath.Join(home, rel)); err != nil {
				return err
			}
		}
		return nil
	})
}

// whileRunning waits for the command to open fifo, runs act, then lets the
// command go on.
func whileRunning(fifo string, act func() error) (err error) {
	gate, err := os.OpenFile(fifo, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := gate.Close(); err == nil {
			err = cerr
		}
	}()
	return act()
}

// swapSandbox is a prepared sandbox over home, whose launch a test changes the
// host under, between the plan and the run.
type swapSandbox struct {
	sb         *sandbox
	root, home string
	env        []string
}

func prepareSwapSandbox(t *testing.T, home string, env ...string) swapSandbox {
	t.Helper()
	root := t.TempDir()
	writeSandboxFile(t, filepath.Join(root, ".git", "HEAD"), "ref: refs/heads/main\n")
	env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + home}, env...)
	ctx, cancel := probeContext()
	defer cancel()
	sb, ref := prepareSandbox(ctx, coreexec.Watchdog{}, root, root,
		sandboxInputs{childEnv: env, accountHome: home}, false)
	if ref != nil {
		t.Fatalf("prepareSandbox: %v", ref)
	}
	t.Cleanup(func() { closeSandbox(t, sb) })
	return swapSandbox{sb: sb, root: root, home: home, env: env}
}

// requireNothingRan runs vcmd as verify does and proves the launch was refused
// for what changed, the command never started.
func (s swapSandbox) requireNothingRan(t *testing.T, vcmd, changed string) {
	t.Helper()
	ran := filepath.Join(s.root, "ran")
	ctx, cancel := probeContext()
	defer cancel()
	res, ref := runCommand(ctx, coreexec.Watchdog{}, "touch ran; "+vcmd, 60, s.root, s.env, s.sb)
	if ref == nil || ref.Code != codeSandboxUnavailable || !strings.Contains(ref.Message, changed) {
		t.Errorf("run = %q (exit %d), ref = %v; want a refusal naming %s", res.Stdout, res.ExitCode, ref, changed)
	}
	if _, err := os.Lstat(ran); err == nil {
		t.Error("the command ran")
	}
}

// relink moves path aside and puts a link to target in its place.
func relink(t *testing.T, path, target string) {
	t.Helper()
	if err := os.Rename(path, path+".was"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}

// TestBwrapRefusesAnEntrySwappedForALink proves an entry listed for a rebuilt
// directory and made a link to a credential before bwrap bound it starts
// nothing.
func TestBwrapRefusesAnEntrySwappedForALink(t *testing.T) {
	requireBwrap(t)
	home := homeOutsideTmp(t)
	writeSandboxFile(t, filepath.Join(home, ".ssh", "id"), "KEY")
	writeSandboxFile(t, filepath.Join(home, "notes"), "notes")
	s := prepareSwapSandbox(t, home)
	relink(t, filepath.Join(home, "notes"), filepath.Join(".ssh", "id"))
	s.requireNothingRan(t, `cat "$HOME/notes"`, filepath.Join(home, "notes"))
}

// TestBwrapRefusesAnAncestorSwappedForALink proves a directory above a
// credential path made a link before bwrap mounted over it starts nothing.
func TestBwrapRefusesAnAncestorSwappedForALink(t *testing.T) {
	requireBwrap(t)
	home, base := homeOutsideTmp(t), homeOutsideTmp(t)
	writeSandboxFile(t, filepath.Join(base, "state", "gh", "hosts.yml"), "old")
	writeSandboxFile(t, filepath.Join(base, "elsewhere", "gh", "hosts.yml"), "KEY")
	s := prepareSwapSandbox(t, home, "GH_CONFIG_DIR="+filepath.Join(base, "state", "gh"))
	relink(t, filepath.Join(base, "state"), "elsewhere")
	s.requireNothingRan(t, `cat "$GH_CONFIG_DIR/hosts.yml"`, filepath.Join(base, "state"))
}

// TestBwrapHidesACredentialWhenItsAncestorIsReplaced proves a credential path
// outside every home stays hidden when a directory above it is renamed away
// and made anew while the command runs.
func TestBwrapHidesACredentialWhenItsAncestorIsReplaced(t *testing.T) {
	requireBwrap(t)
	home, base := homeOutsideTmp(t), homeOutsideTmp(t)
	store := filepath.Join(base, "work", "state", "gh")
	writeSandboxFile(t, filepath.Join(store, "hosts.yml"), "old")
	s := prepareSwapSandbox(t, home, "GH_CONFIG_DIR="+store)
	fifo := filepath.Join(s.root, "go.fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	replaced := make(chan error, 1)
	go func() { replaced <- whileRunning(fifo, func() error { return replaceAncestor(base, store) }) }()
	ctx, cancel := probeContext()
	defer cancel()
	res, ref := runCommand(ctx, coreexec.Watchdog{},
		`cat go.fifo >/dev/null; cat "$GH_CONFIG_DIR/hosts.yml" 2>/dev/null; echo done`, 60, s.root, s.env, s.sb)
	if ref != nil {
		t.Fatalf("run: %v", ref)
	}
	releaseWriter(t, fifo)
	if err := <-replaced; err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 || res.Stdout != "done\n" {
		t.Errorf("command = %d, stderr %q, stdout %q; want only done", res.ExitCode, res.Stderr, res.Stdout)
	}
}

// replaceAncestor renames the directory above store away and writes a new
// credential where the old one was.
func replaceAncestor(base, store string) error {
	if err := os.Rename(filepath.Join(base, "work"), filepath.Join(base, "work.was")); err != nil {
		return err
	}
	return renameOnto(filepath.Join(store, "hosts.yml"))
}

// releaseWriter opens the fifo's other end until the test ends, freeing a
// writer still waiting because the command ended before it opened the fifo.
func releaseWriter(t *testing.T, fifo string) {
	t.Helper()
	if reader, err := os.OpenFile(fifo, os.O_RDONLY|syscall.O_NONBLOCK, 0); err == nil {
		t.Cleanup(func() { _ = reader.Close() })
	}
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
