package verifycore

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/testenv"
)

func TestSandboxGitDirsFollowsPointers(t *testing.T) {
	plain := t.TempDir()
	mustSandboxFS(t, os.Mkdir(filepath.Join(plain, ".git"), 0o755))
	if got, want := gitDirs(t, plain), []string{filepath.Join(plain, ".git")}; !slices.Equal(got, want) {
		t.Errorf("plain repo = %v, want %v", got, want)
	}

	linked := t.TempDir()
	gitdir := filepath.Join(linked, "meta", "worktrees", "wt")
	mustSandboxFS(t, os.MkdirAll(gitdir, 0o755))
	mustSandboxFS(t, os.WriteFile(filepath.Join(linked, ".git"), []byte("gitdir: meta/worktrees/wt\n"), 0o600))
	mustSandboxFS(t, os.WriteFile(filepath.Join(gitdir, "commondir"), []byte("../..\n"), 0o600))
	want := []string{
		filepath.Join(linked, ".git"), filepath.Join(linked, "meta"), filepath.Join(linked, "meta", "worktrees"), gitdir,
	}
	if got := gitDirs(t, linked); !slices.Equal(got, want) {
		t.Errorf("linked worktree = %v, want %v", got, want)
	}

	if got := gitDirs(t, t.TempDir()); got != nil {
		t.Errorf("no repository = %v, want nil", got)
	}
}

func TestSandboxArgvMakesGitControlReadOnly(t *testing.T) {
	root := t.TempDir()
	physical, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	gitdir := filepath.Join(root, "meta", "worktrees", "wt")
	mustSandboxFS(t, os.MkdirAll(gitdir, 0o755))
	mustSandboxFS(t, os.WriteFile(filepath.Join(root, ".git"), []byte("gitdir: meta/worktrees/wt\n"), 0o600))
	mustSandboxFS(t, os.WriteFile(filepath.Join(gitdir, "commondir"), []byte(physical+"\n"), 0o600))
	requireWholeArgv(t, root, []string{
		"--bind", root, root,
		"--ro-bind", filepath.Join(root, ".git"), filepath.Join(root, ".git"),
		"--ro-bind", filepath.Join(root, "meta"), filepath.Join(root, "meta"),
		"--ro-bind", physical, physical,
	})
}

func TestSandboxArgvRefusesARootWithoutGitDir(t *testing.T) {
	root := t.TempDir()
	argv, ref := bwrapArgv(root, homeInputs(t.TempDir()))
	if ref == nil || ref.Code != codeSandboxUnavailable {
		t.Fatalf("argv=%v ref=%v, want sandbox-unavailable", argv, ref)
	}
	want := "sandbox unavailable: the reviewed root " + root + " has no .git, and bwrap can make only an existing " +
		"path read-only, so the command could create git hooks or config there that run later outside the " +
		"sandbox — verify from the top of a git checkout, or run the whole review in a throwaway VM or container"
	if ref.Message != want {
		t.Errorf("message = %q, want %q", ref.Message, want)
	}
}

func TestSandboxArgvRefusesUnprotectableGitPointers(t *testing.T) {
	t.Run("missing gitdir target", func(t *testing.T) {
		root := t.TempDir()
		writeGitPointer(t, filepath.Join(root, ".git"), "gitdir: meta\n")
		requireGitRefusal(t, root, filepath.Join(root, ".git")+" names the git directory "+
			filepath.Join(root, "meta")+", which does not exist as a directory")
	})
	t.Run("missing commondir target", func(t *testing.T) {
		root := t.TempDir()
		mustSandboxFS(t, os.MkdirAll(filepath.Join(root, "meta"), 0o755))
		writeGitPointer(t, filepath.Join(root, ".git"), "gitdir: meta\n")
		writeGitPointer(t, filepath.Join(root, "meta", "commondir"), "../common\n")
		requireGitRefusal(t, root, filepath.Join(root, "meta", "commondir")+" names the git directory "+
			filepath.Join(root, "common")+", which does not exist as a directory")
	})
	t.Run("no pointer line", func(t *testing.T) {
		root := t.TempDir()
		writeGitPointer(t, filepath.Join(root, ".git"), "not a pointer\n")
		requireGitRefusal(t, root, filepath.Join(root, ".git")+" has no readable git pointer line")
	})
	t.Run("gitdir is the root", func(t *testing.T) {
		root := t.TempDir()
		writeGitPointer(t, filepath.Join(root, ".git"), "gitdir: .\n")
		requireGitRefusal(t, root, "the git location "+root+" is the reviewed root or holds it")
	})
}

func TestSandboxRefusesAGitDirThatIsOrHoldsTheRoot(t *testing.T) {
	t.Run("commondir is the root", func(t *testing.T) {
		root := t.TempDir()
		mustSandboxFS(t, os.MkdirAll(filepath.Join(root, "wt"), 0o755))
		writeGitPointer(t, filepath.Join(root, ".git"), "gitdir: wt\n")
		writeGitPointer(t, filepath.Join(root, "wt", "commondir"), "..\n")
		cause := "the git location " + root + " is the reviewed root or holds it"
		requireGitRefusal(t, root, cause)
		requireGitDirsRefusal(t, root, cause)
	})
	t.Run("root inside its git directory", func(t *testing.T) {
		gitdir := t.TempDir()
		root := filepath.Join(gitdir, "hooks")
		mustSandboxFS(t, os.Mkdir(root, 0o755))
		writeGitPointer(t, filepath.Join(root, ".git"), "gitdir: ..\n")
		cause := "the git location " + gitdir + " is the reviewed root or holds it"
		requireGitRefusal(t, root, cause)
		requireGitDirsRefusal(t, root, cause)
	})
}

func TestSandboxArgvRefusesAPointerWalkingThroughAMissingComponent(t *testing.T) {
	t.Run("gitdir a/../g", func(t *testing.T) {
		root := t.TempDir()
		mustSandboxFS(t, os.Mkdir(filepath.Join(root, "g"), 0o755))
		writeGitPointer(t, filepath.Join(root, ".git"), "gitdir: a/../g\n")
		requireGitRefusal(t, root, "the git pointer "+filepath.Join(root, ".git")+" walks through "+
			filepath.Join(root, "a")+", which does not exist inside the reviewed root")
	})
	t.Run("commondir l/../shared", func(t *testing.T) {
		root := t.TempDir()
		mustSandboxFS(t, os.MkdirAll(filepath.Join(root, ".git", "shared"), 0o755))
		writeGitPointer(t, filepath.Join(root, ".git", "commondir"), "l/../shared\n")
		requireGitRefusal(t, root, "the git pointer "+filepath.Join(root, ".git", "commondir")+" walks through "+
			filepath.Join(root, ".git", "l")+", which does not exist inside the reviewed root")
	})
}

func TestSandboxArgvPinsEveryDirectoryAPointerWalks(t *testing.T) {
	root := t.TempDir()
	mustSandboxFS(t, os.Mkdir(filepath.Join(root, "a"), 0o755))
	mustSandboxFS(t, os.Mkdir(filepath.Join(root, "g"), 0o755))
	writeGitPointer(t, filepath.Join(root, ".git"), "gitdir: a/../g\n")
	requireWholeArgv(t, root, []string{
		"--bind", root, root,
		"--ro-bind", filepath.Join(root, ".git"), filepath.Join(root, ".git"),
		"--ro-bind", filepath.Join(root, "a"), filepath.Join(root, "a"),
		"--ro-bind", filepath.Join(root, "g"), filepath.Join(root, "g"),
	})
}

func requireWholeArgv(t *testing.T, root string, binds []string) {
	t.Helper()
	home := t.TempDir()
	argv, ref := bwrapArgv(root, homeInputs(home))
	if ref != nil {
		t.Fatalf("bwrapArgv: %v", ref)
	}
	physical, err := hostsandbox.ResolvePath(home)
	mustSandboxFS(t, err)
	if got, want := testenv.OwnView(argv, physical), wantBwrapArgv(t, home, binds...); !slices.Equal(got, want) {
		t.Errorf("argv = %q\nwant %q", got, want)
	}
}

func gitDirs(t *testing.T, root string) []string {
	t.Helper()
	dirs, ref := sandboxGitDirs(root)
	if ref != nil {
		t.Fatalf("sandboxGitDirs: %v", ref)
	}
	return dirs
}

func TestSandboxGitPointerKeepsGitsWhitespace(t *testing.T) {
	root := t.TempDir()
	spaced := filepath.Join(root, "g ")
	mustSandboxFS(t, os.Mkdir(spaced, 0o755))
	writeGitPointer(t, filepath.Join(root, ".git"), "gitdir: g \r\n")
	argv, ref := bwrapArgv(root, homeInputs(t.TempDir()))
	if ref != nil {
		t.Fatalf("bwrapArgv: %v", ref)
	}
	if !slices.Contains(argv, spaced) {
		t.Errorf("argv = %q, want %q pinned", argv, spaced)
	}
	if dirs := gitDirs(t, root); !slices.Contains(dirs, spaced) {
		t.Errorf("macOS git dirs = %q, want %q", dirs, spaced)
	}
}

func TestSandboxGitPointerRefusesAnOverCapPointer(t *testing.T) {
	root := t.TempDir()
	mustSandboxFS(t, os.Mkdir(filepath.Join(root, "g"), 0o755))
	writeGitPointer(t, filepath.Join(root, ".git"), "gitdir: g\n"+strings.Repeat("x", sandboxGitPointerCap))
	requireGitRefusal(t, root, "could not read the git pointer "+filepath.Join(root, ".git"))
	if _, ref := sandboxGitDirs(root); ref == nil || !strings.Contains(ref.Message, "could not read the git pointer") {
		t.Errorf("macOS ref = %v, want the same refusal", ref)
	}
}

func requireGitRefusal(t *testing.T, root, cause string) {
	t.Helper()
	argv, ref := bwrapArgv(root, homeInputs(t.TempDir()))
	if ref == nil || ref.Code != codeSandboxUnavailable {
		t.Fatalf("argv=%v ref=%v, want sandbox-unavailable", argv, ref)
	}
	if want := "sandbox unavailable: " + cause; !strings.HasPrefix(ref.Message, want) {
		t.Errorf("message = %q, want prefix %q", ref.Message, want)
	}
}

func requireGitDirsRefusal(t *testing.T, root, cause string) {
	t.Helper()
	dirs, ref := sandboxGitDirs(root)
	if ref == nil || ref.Code != codeSandboxUnavailable {
		t.Fatalf("dirs=%v ref=%v, want sandbox-unavailable", dirs, ref)
	}
	if want := "sandbox unavailable: " + cause; !strings.HasPrefix(ref.Message, want) {
		t.Errorf("message = %q, want prefix %q", ref.Message, want)
	}
}

func writeGitPointer(t *testing.T, path, body string) {
	t.Helper()
	mustSandboxFS(t, os.WriteFile(path, []byte(body), 0o600))
}

func gitRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	mustSandboxFS(t, os.Mkdir(filepath.Join(root, ".git"), 0o755))
	return root
}

func mustSandboxFS(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
