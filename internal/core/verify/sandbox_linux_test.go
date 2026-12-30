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

func relink(t *testing.T, path, target string) {
	t.Helper()
	if err := os.Rename(path, path+".was"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}

func TestBwrapRefusesAnEntrySwappedForALink(t *testing.T) {
	requireBwrap(t)
	home := homeOutsideTmp(t)
	writeSandboxFile(t, filepath.Join(home, ".ssh", "id"), "KEY")
	writeSandboxFile(t, filepath.Join(home, "notes"), "notes")
	s := prepareSwapSandbox(t, home)
	relink(t, filepath.Join(home, "notes"), filepath.Join(".ssh", "id"))
	s.requireNothingRan(t, `cat "$HOME/notes"`, filepath.Join(home, "notes"))
}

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

// Linux caps one argument or environment string at 32 pages, and a page is
// 16 KiB on some arm64 hosts, so the string here is counted in pages.
func TestBwrapRefusesAnEnvironmentTooLongToStart(t *testing.T) {
	requireBwrap(t)
	home := homeOutsideTmp(t)
	root := gitRoot(t)
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "BIG=" + strings.Repeat("x", 64*os.Getpagesize())}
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

func linkOver(t *testing.T, home, key string) {
	t.Helper()
	link := filepath.Join(home, "notes.link")
	mustSandboxFS(t, os.Link(filepath.Join(home, ".ssh", key), link))
	mustSandboxFS(t, os.Rename(link, filepath.Join(home, "notes")))
}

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

func runHeldCat(t *testing.T, home, path string, change func()) (core.Result, error) {
	t.Helper()
	gate, err := hostsandbox.NewGate([]string{
		"bwrap", "--ro-bind", "/", "/", "--tmpfs", home, "--ro-bind-try", path, path,
		"--dev", "/dev", "--die-with-parent", "--", "cat", path,
	}, nil, nil, nil, hostsandbox.Rules{})
	mustSandboxFS(t, err)
	change()
	ctx, cancel := probeContext()
	defer cancel()
	res, err := coreexec.Watchdog{}.Run(ctx, &core.Command{Argv: gate.Argv, ExtraFiles: gate.Files, OutputCap: 1024})
	refused := gate.Finish()
	mustSandboxFS(t, err)
	return res, refused
}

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

func TestBwrapRefusesAnAncestorSwappedForALink(t *testing.T) {
	requireBwrap(t)
	home, base := homeOutsideTmp(t), homeOutsideTmp(t)
	writeSandboxFile(t, filepath.Join(base, "state", "gh", "hosts.yml"), "old")
	writeSandboxFile(t, filepath.Join(base, "elsewhere", "gh", "hosts.yml"), "KEY")
	s := prepareSwapSandbox(t, home, "GH_CONFIG_DIR="+filepath.Join(base, "state", "gh"))
	relink(t, filepath.Join(base, "state"), "elsewhere")
	s.requireNothingRan(t, `cat "$GH_CONFIG_DIR/hosts.yml"`, filepath.Join(base, "state"))
}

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

func replaceAncestor(base, store string) error {
	if err := os.Rename(filepath.Join(base, "work"), filepath.Join(base, "work.was")); err != nil {
		return err
	}
	return renameOnto(filepath.Join(store, "hosts.yml"))
}

func releaseWriter(t *testing.T, fifo string) {
	t.Helper()
	if reader, err := os.OpenFile(fifo, os.O_RDONLY|syscall.O_NONBLOCK, 0); err == nil {
		t.Cleanup(func() { _ = reader.Close() })
	}
}

func renameOnto(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(path+".new", []byte("late"), 0o600); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}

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
