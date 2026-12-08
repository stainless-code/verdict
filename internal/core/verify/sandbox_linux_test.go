package verifycore

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/testenv"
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

// TestBwrapRefusesAKeyPutAtAnEntrysName proves a hidden file never shows under
// the name of an entry the view bound back: linked or moved there after the
// sandbox was planned, and one written since as well as one it found.
func TestBwrapRefusesAKeyPutAtAnEntrysName(t *testing.T) {
	requireBwrap(t)
	for name, put := range map[string]func(t *testing.T, home string){
		"linked": func(t *testing.T, home string) {
			t.Helper()
			linkOver(t, home, "id")
		},
		"moved": func(t *testing.T, home string) {
			t.Helper()
			mustSandboxFS(t, os.Rename(filepath.Join(home, ".ssh", "id"), filepath.Join(home, "notes")))
		},
		"written since, then linked": func(t *testing.T, home string) {
			t.Helper()
			writeSandboxFile(t, filepath.Join(home, ".ssh", "later"), "KEY")
			linkOver(t, home, "later")
		},
	} {
		t.Run(name, func(t *testing.T) {
			home := homeOutsideTmp(t)
			writeSandboxFile(t, filepath.Join(home, ".ssh", "id"), "KEY")
			writeSandboxFile(t, filepath.Join(home, "notes"), "notes")
			s := prepareSwapSandbox(t, home)
			put(t, home)
			s.requireNothingRan(t, `cat "$HOME/notes"`, filepath.Join(home, "notes"))
		})
	}
}

// TestBwrapRefusesACredentialsParentPutAtAnEntrysName proves the same of a
// directory on the way to a credential path: moved over a directory the view
// bound back, it would show the credential below that name.
func TestBwrapRefusesACredentialsParentPutAtAnEntrysName(t *testing.T) {
	requireBwrap(t)
	home := homeOutsideTmp(t)
	writeSandboxFile(t, filepath.Join(home, ".config", "gh", "hosts.yml"), "KEY")
	entry := filepath.Join(home, "projects")
	mustSandboxFS(t, os.Mkdir(entry, 0o700))
	s := prepareSwapSandbox(t, home)
	mustSandboxFS(t, os.Remove(entry))
	mustSandboxFS(t, os.Rename(filepath.Join(home, ".config"), entry))
	s.requireNothingRan(t, `cat "$HOME/projects/gh/hosts.yml"`, entry)
}

// TestBwrapRefusesAnEnvironmentTooLongToStart proves a launch the kernel will
// not start is a refusal naming why, whichever runner spawns it.
func TestBwrapRefusesAnEnvironmentTooLongToStart(t *testing.T) {
	requireBwrap(t)
	home := homeOutsideTmp(t)
	root := gitRoot(t)
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "BIG=" + strings.Repeat("x", 1<<18)}
	for name, commander := range map[string]core.Commander{"watchdog": coreexec.Watchdog{}, "runner": coreexec.Runner{}} {
		sb, ref := prepareSandbox(t.Context(), commander, root, root,
			sandboxInputs{childEnv: env, accountHome: home}, false)
		if sb != nil {
			mustSandboxFS(t, sb.close())
		}
		if ref == nil || ref.Code != codeSandboxUnavailable || !strings.Contains(ref.Message, "shrink the environment") {
			t.Errorf("%s: ref = %v, want sandbox-unavailable naming the length", name, ref)
		}
	}
}

// linkOver renames a second name of the ssh file key over the notes entry.
func linkOver(t *testing.T, home, key string) {
	t.Helper()
	link := filepath.Join(home, "notes.link")
	mustSandboxFS(t, os.Link(filepath.Join(home, ".ssh", key), link))
	mustSandboxFS(t, os.Rename(link, filepath.Join(home, "notes")))
}

// TestBwrapShowsAFileSavedOverAnEntry proves an ordinary save, a new file
// renamed over an entry while the sandbox is planned, refuses nothing.
func TestBwrapShowsAFileSavedOverAnEntry(t *testing.T) {
	requireBwrap(t)
	home := homeOutsideTmp(t)
	notes := filepath.Join(home, "notes")
	writeSandboxFile(t, notes, "notes")
	s := prepareSwapSandbox(t, home)
	mustSandboxFS(t, renameOnto(notes))
	ctx, cancel := probeContext()
	defer cancel()
	res, ref := runCommand(ctx, coreexec.Watchdog{}, `cat "$HOME/notes"`, 60, s.root, s.env, s.sb)
	if ref != nil || res.Stdout != "late" {
		t.Errorf("run = %q (exit %d), ref = %v; want the saved file", res.Stdout, res.ExitCode, ref)
	}
}

// TestBwrapShowsAFileSavedOverAHeldEntry proves the same of a save after the
// gate took hold of the entry: the mount shows a file the gate never held,
// which the path names.
func TestBwrapShowsAFileSavedOverAHeldEntry(t *testing.T) {
	requireBwrap(t)
	home := homeOutsideTmp(t)
	notes := filepath.Join(home, "notes")
	writeSandboxFile(t, notes, "notes")
	res, refused := runHeldCat(t, home, notes, func() { mustSandboxFS(t, renameOnto(notes)) })
	if refused != nil || res.Stdout != "late" {
		t.Errorf("command printed %q, gate = %v; want the saved file", res.Stdout, refused)
	}
}

// runHeldCat prints path, bound back into home, through a gate armed before
// change runs.
func runHeldCat(t *testing.T, home, path string, change func()) (core.Result, error) {
	t.Helper()
	gate, err := hostsandbox.NewGate([]string{
		"bwrap", "--ro-bind", "/", "/", "--tmpfs", home, "--ro-bind-try", path, path,
		"--dev", "/dev", "--die-with-parent", "--", "cat", path,
	}, nil, nil, nil)
	mustSandboxFS(t, err)
	change()
	ctx, cancel := probeContext()
	defer cancel()
	res, err := coreexec.Watchdog{}.Run(ctx, &core.Command{Argv: gate.Argv, ExtraFiles: gate.Files, OutputCap: 1024})
	refused := gate.Finish()
	mustSandboxFS(t, err)
	return res, refused
}

// TestBwrapRefusesALinkToAFileMadeAfterTheListing proves the gate tells the
// file it listed from one made since. ext4 gives a new file the inode number a
// removed one had, so a credential written after the listing could pass for the
// entry it was then linked in place of.
func TestBwrapRefusesALinkToAFileMadeAfterTheListing(t *testing.T) {
	requireBwrap(t)
	home := homeOutsideTmp(t)
	notes := filepath.Join(home, "notes")
	writeSandboxFile(t, notes, "notes")
	res, refused := runHeldCat(t, home, notes, func() {
		mustSandboxFS(t, os.Remove(notes))
		writeSandboxFile(t, filepath.Join(home, "key"), "KEY")
		mustSandboxFS(t, os.Symlink("key", notes))
	})
	if refused == nil || !strings.Contains(refused.Error(), notes) || res.Stdout != "" {
		t.Errorf("command printed %q, gate = %v; want a refusal naming %s and nothing run", res.Stdout, refused, notes)
	}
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
		testenv.SkipMechanismf(t, "no usable bubblewrap: %v", ref)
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
