package run

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
)

// assertSeedPathCase launches agent with env and proves the whole refusal a
// seeding path earns: its code, its message naming the path and the remedy,
// its hint, and that nothing started. The launch opts out of the sandbox, so
// seeding is what refuses on every host.
func assertSeedPathCase(t *testing.T, agent, want string, env ...string) {
	t.Helper()
	req, cmdr := sandboxRequest(t, agent, lookNoSandbox)
	req.AllowUnsandboxedReview = true
	req.Environ = append(req.Environ, env...)
	_, ref := Run(t.Context(), req)
	if ref == nil {
		t.Fatal("the launch ran, want seed-path-unsafe")
	}
	if ref.Code != "seed-path-unsafe" {
		t.Errorf("code = %q, want seed-path-unsafe", ref.Code)
	}
	if got := ref.Message; got != want+" — nothing ran" {
		t.Errorf("message = %q\nwant      %q", got, want+" — nothing ran")
	}
	assertSeedHint(t, core.RefusalHint(ref))
	if cmdr.calls != 0 {
		t.Errorf("the agent ran %d time(s) after the refusal", cmdr.calls)
	}
}

// symlinkOrSkip links name to target, skipping where links need privileges.
func symlinkOrSkip(t *testing.T, target, name string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, name); err != nil {
		t.Fatal(err)
	}
}

// TestSeedPathRefusesALinkedLoginDatabase proves a linked opencode database,
// or a linked log beside it, refuses naming the file and a remedy that keeps
// the database with its log.
func TestSeedPathRefusesALinkedLoginDatabase(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, file, want string
		dangling         bool
	}{
		{
			name: "database", file: "opencode.db",
			want: "the login database %s is a link, not a regular file: set OPENCODE_DB to the real path of " +
				"the file it names",
		},
		{
			name: "dangling database", file: "opencode.db", dangling: true,
			want: "the login database %s is a link whose target is missing: remove the link and sign in again",
		},
		{
			name: "log", file: "opencode.db-wal",
			want: "the database log %s is a link, not a regular file: replace the link with the file it names",
		},
		{
			name: "dangling log", file: "opencode.db-wal", dangling: true,
			want: "the database log %s is a link whose target is missing: remove the link",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home, store := mustResolve(t, t.TempDir()), t.TempDir()
			data := filepath.Join(home, ".local", "share")
			plantOpencodeDB(t, data)
			target := filepath.Join(store, "real")
			if !tc.dangling {
				writeUnder(t, store, "real", "login")
			}
			link := filepath.Join(data, "opencode", tc.file)
			_ = os.Remove(link)
			symlinkOrSkip(t, target, link)
			assertSeedPathCase(t, "opencode", fmt.Sprintf(tc.want, link), "HOME="+home)
		})
	}
}

// TestSeedPathRefusesALinkedDirectory proves a directory on the way to a seed
// that is a link, or no directory at all, refuses naming it.
func TestSeedPathRefusesALinkedDirectory(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		plant      func(t *testing.T, dir string)
		name, want string
	}{
		{
			name: "link",
			plant: func(t *testing.T, dir string) {
				t.Helper()
				symlinkOrSkip(t, t.TempDir(), dir)
			},
			want: "the directory %s is a link: replace the link with the directory it names",
		},
		{
			name: "dangling link",
			plant: func(t *testing.T, dir string) {
				t.Helper()
				symlinkOrSkip(t, filepath.Join(t.TempDir(), "gone"), dir)
			},
			want: "the directory %s is a link whose target is missing: remove the link and sign in again",
		},
		{
			name: "file",
			plant: func(t *testing.T, dir string) {
				t.Helper()
				writeUnder(t, filepath.Dir(dir), filepath.Base(dir), "not a directory")
			},
			want: "%s is not a directory: replace it with a directory, or move it aside and sign in again",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home := mustResolve(t, t.TempDir())
			dir := filepath.Join(home, ".local", "share", "opencode")
			tc.plant(t, dir)
			assertSeedPathCase(t, "opencode", fmt.Sprintf(tc.want, dir), "HOME="+home)
		})
	}
}

// stateRootCase is one linked state directory below a fresh home: the link,
// the default directory the refusal names beside it, and whether CODEX_HOME
// names the link or its target is missing.
type stateRootCase struct {
	name, link, root, want string
	relocated, dangling    bool
}

// assertLinkedStateRoot plants tc's link and proves codex's refusal, with
// {link} and {root} in the wanted message naming the two paths.
func assertLinkedStateRoot(t *testing.T, tc *stateRootCase) {
	t.Helper()
	home, target := mustResolve(t, t.TempDir()), t.TempDir()
	if tc.dangling {
		target = filepath.Join(target, "gone")
	}
	link := filepath.Join(home, tc.link)
	symlinkOrSkip(t, target, link)
	env := []string{"HOME=" + home}
	if tc.relocated {
		env = append(env, "CODEX_HOME="+link)
	}
	want := strings.NewReplacer("{link}", link, "{root}", filepath.Join(home, tc.root)).Replace(tc.want)
	assertSeedPathCase(t, "codex", want, env...)
}

// TestSeedPathRefusesALinkedStateRoot proves a state directory that is a
// link — the one a relocation variable names, the default one, or a directory
// above the default — refuses naming the link and both ways out of it.
func TestSeedPathRefusesALinkedStateRoot(t *testing.T) {
	t.Parallel()
	for _, tc := range []stateRootCase{
		{
			name: "CODEX_HOME", link: "codex-link", relocated: true,
			want: "CODEX_HOME names {link}, a link, not a directory: point CODEX_HOME at the real directory, " +
				"or replace the link with the directory it names",
		},
		{
			name: "dangling CODEX_HOME", link: "codex-link", relocated: true, dangling: true,
			want: "CODEX_HOME names {link}, a link whose target is missing: point CODEX_HOME at a real directory, " +
				"or remove the link and sign in again",
		},
		{
			name: "default root", link: ".codex", root: ".codex",
			want: "the state directory {root} is reached through the link {link}: replace the link with the " +
				"directory it names, or set CODEX_HOME to the real path of {root}",
		},
		{
			name: "dangling default root", link: ".codex", root: ".codex", dangling: true,
			want: "the state directory {root} is reached through the link {link}, whose target is missing: " +
				"remove the link and sign in again, or set CODEX_HOME to a real directory",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertLinkedStateRoot(t, &tc)
		})
	}
}

// TestSeedPathRefusesALinkAboveTheStateRoot proves a link above the default
// state directory names both: the link to replace and the directory the
// variable would name.
func TestSeedPathRefusesALinkAboveTheStateRoot(t *testing.T) {
	t.Parallel()
	home, target := mustResolve(t, t.TempDir()), t.TempDir()
	link := filepath.Join(home, ".local")
	symlinkOrSkip(t, target, link)
	root := filepath.Join(link, "share")
	assertSeedPathCase(t, "opencode", "the state directory "+root+" is reached through the link "+link+
		": replace the link with the directory it names, or set XDG_DATA_HOME to the real path of "+root,
		"HOME="+home)
}

// TestSeedPathRefusesADirectorySeed proves a directory where a seed or the
// login database should be refuses naming it and the regular file it takes.
func TestSeedPathRefusesADirectorySeed(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, agent, path, want string
	}{
		{
			name: "seed", agent: "codex", path: filepath.Join(".codex", "auth.json"),
			want: "the seed %s is not a regular file: replace it with a regular file, " +
				"or move it aside and sign in again",
		},
		{
			name: "database", agent: "opencode", path: filepath.Join(".local", "share", "opencode", "opencode.db"),
			want: "the login database %s is not a regular file: replace it with a regular database file, " +
				"set OPENCODE_DB to one, or move it aside and sign in again",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home := mustResolve(t, t.TempDir())
			path := filepath.Join(home, tc.path)
			if err := os.MkdirAll(path, 0o700); err != nil {
				t.Fatal(err)
			}
			assertSeedPathCase(t, tc.agent, fmt.Sprintf(tc.want, path), "HOME="+home)
		})
	}
}
