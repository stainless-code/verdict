//go:build unix

package verifycore

import (
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/stainless-code/verdict/internal/contenttree"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/testenv"
)

func TestSandboxArgvRefusesASymlinkedGitDir(t *testing.T) {
	root, target := t.TempDir(), t.TempDir()
	mustSandboxFS(t, os.Symlink(target, filepath.Join(root, ".git")))
	argv, ref := bwrapArgv(root, homeInputs(t.TempDir()))
	if ref == nil || ref.Code != codeSandboxUnavailable {
		t.Fatalf("argv=%v ref=%v, want sandbox-unavailable", argv, ref)
	}
	want := "sandbox unavailable: the reviewed root's " + filepath.Join(root, ".git") + " is a symlink, and only " +
		"its target can be protected, so the link or the pointer it reaches could send git to a git directory " +
		"that runs later — replace the link with the directory or a `gitdir:` file, or verify a fresh clone"
	if ref.Message != want {
		t.Errorf("message = %q, want %q", ref.Message, want)
	}
}

func TestSandboxGitDirsRefusesADotGitLinkedToAPointerFile(t *testing.T) {
	root := t.TempDir()
	mustSandboxFS(t, os.Mkdir(filepath.Join(root, "evil"), 0o755))
	writeGitPointer(t, filepath.Join(root, "pointer"), "gitdir: evil\n")
	mustSandboxFS(t, os.Symlink("pointer", filepath.Join(root, ".git")))
	requireGitDirsRefusal(t, root, "the reviewed root's "+filepath.Join(root, ".git")+" is a symlink")
}

func TestSandboxRefusesASymlinkedCommondir(t *testing.T) {
	root := t.TempDir()
	mustSandboxFS(t, os.MkdirAll(filepath.Join(root, ".git"), 0o755))
	mustSandboxFS(t, os.Mkdir(filepath.Join(root, "shared"), 0o755))
	writeGitPointer(t, filepath.Join(root, "pointer"), "../shared\n")
	mustSandboxFS(t, os.Symlink(filepath.Join(root, "pointer"), filepath.Join(root, ".git", "commondir")))
	cause := "the git pointer " + filepath.Join(root, ".git", "commondir") + " is a symlink"
	requireGitRefusal(t, root, cause)
	requireGitDirsRefusal(t, root, cause)
}

func TestSandboxRefusesAnInRootLinkBehindAnOutsideRootLink(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	mustSandboxFS(t, os.MkdirAll(filepath.Join(root, "real", "gitdir"), 0o755))
	mustSandboxFS(t, os.Symlink(filepath.Join(root, "real"), filepath.Join(root, "inlink")))
	mustSandboxFS(t, os.Symlink(filepath.Join(root, "inlink"), filepath.Join(outside, "hop")))
	writeGitPointer(t, filepath.Join(root, ".git"), "gitdir: "+filepath.Join(outside, "hop", "gitdir")+"\n")
	realRoot, err := filepath.EvalSymlinks(root)
	mustSandboxFS(t, err)
	inlink := filepath.Join(realRoot, "inlink")
	requireGitRefusal(t, root, "the git pointer "+filepath.Join(root, ".git")+" passes through the symlink "+
		inlink+" inside the reviewed root")
	if dirs := gitDirs(t, root); !slices.Contains(dirs, inlink) {
		t.Errorf("macOS git dirs = %q, want the in-root link %q denied", dirs, inlink)
	}
}

func TestSandboxExecRemovesThePrivateDirWhenTheProfileRefuses(t *testing.T) {
	root, tmpBase := t.TempDir(), t.TempDir()
	writeGitPointer(t, filepath.Join(root, ".git"), "gitdir: .\n")
	if _, ref := sandboxExecMechanism(root, homeInputs(t.TempDir()), tmpBase); ref == nil {
		t.Fatal("sandboxExecMechanism accepted a git directory that is the root")
	}
	entries, err := os.ReadDir(tmpBase)
	mustSandboxFS(t, err)
	if len(entries) != 0 {
		t.Errorf("tmpBase holds %v after the refusal, want the private directory removed", entries)
	}
}

func TestSandboxArgvRefusesAGitDirReachedThroughAnInRootSymlink(t *testing.T) {
	root := t.TempDir()
	mustSandboxFS(t, os.MkdirAll(filepath.Join(root, "real", "gitdir"), 0o755))
	mustSandboxFS(t, os.Symlink(filepath.Join(root, "real"), filepath.Join(root, "link")))
	mustSandboxFS(t, os.WriteFile(filepath.Join(root, ".git"), []byte("gitdir: link/gitdir\n"), 0o600))
	requireGitRefusal(t, root, "the git pointer "+filepath.Join(root, ".git")+
		" passes through the symlink "+filepath.Join(root, "link")+" inside the reviewed root")
}

func TestSandboxArgvRefusesAGitDirLinkedOutsideTheRoot(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	mustSandboxFS(t, os.Symlink(outside, filepath.Join(root, "link")))
	mustSandboxFS(t, os.WriteFile(filepath.Join(root, ".git"), []byte("gitdir: link\n"), 0o600))
	requireGitRefusal(t, root, "the git pointer "+filepath.Join(root, ".git")+
		" passes through the symlink "+filepath.Join(root, "link")+" inside the reviewed root")
}

func TestSandboxArgvRefusesACommondirLinkedOutsideTheRoot(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	mustSandboxFS(t, os.MkdirAll(filepath.Join(root, ".git"), 0o755))
	mustSandboxFS(t, os.Symlink(outside, filepath.Join(root, "shared")))
	mustSandboxFS(t, os.WriteFile(filepath.Join(root, ".git", "commondir"), []byte("../shared\n"), 0o600))
	requireGitRefusal(t, root, "the git pointer "+filepath.Join(root, ".git", "commondir")+
		" passes through the symlink "+filepath.Join(root, "shared")+" inside the reviewed root")
}

func TestSandboxArgvNamesTheRealInspectError(t *testing.T) {
	root := filepath.Join(t.TempDir(), "file-root")
	mustSandboxFS(t, os.WriteFile(root, []byte("x"), 0o600))
	_, ref := bwrapArgv(root, homeInputs(t.TempDir()))
	if ref == nil || ref.Code != codeSandboxUnavailable {
		t.Fatalf("ref = %v, want sandbox-unavailable", ref)
	}
	want := "sandbox unavailable: could not inspect " + filepath.Join(root, ".git") + " (lstat " +
		filepath.Join(root, ".git") + ": not a directory), so it cannot be protected"
	if ref.Message != want {
		t.Errorf("message = %q, want %q", ref.Message, want)
	}
}

func TestSandboxRefusesARootThatResolvesToTheFilesystemRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "slash")
	mustSandboxFS(t, os.Symlink("/", root))
	if _, ref := bwrapArgv(root, homeInputs(t.TempDir())); ref == nil ||
		ref.Message != "sandbox unavailable: the reviewed root "+root+" is the filesystem root /; refusing to bind "+
			"the whole host writable" {
		t.Errorf("linux ref = %v, want the filesystem-root refusal", ref)
	}
	if _, ref := sandboxExecMechanism(root, homeInputs(t.TempDir()), t.TempDir()); ref == nil ||
		ref.Message != "sandbox unavailable: the reviewed root "+root+" is the filesystem root /; refusing to allow "+
			"the whole host writable" {
		t.Errorf("macOS ref = %v, want the filesystem-root refusal", ref)
	}
}

func TestSandboxGitPointerRefusesAFIFOWithoutBlocking(t *testing.T) {
	root := t.TempDir()
	mustSandboxFS(t, os.Mkdir(filepath.Join(root, ".git"), 0o755))
	mustSandboxFS(t, syscall.Mkfifo(filepath.Join(root, ".git", "commondir"), 0o600))
	requireGitRefusal(t, root, "could not read the git pointer "+filepath.Join(root, ".git", "commondir"))
	if _, ref := sandboxGitDirs(root); ref == nil || !strings.Contains(ref.Message, "could not read the git pointer") {
		t.Errorf("macOS ref = %v, want the same refusal", ref)
	}
}

func TestSandboxRefusesAGitDirInsideTheRootUnderAnotherCase(t *testing.T) {
	t.Run("gitdir through a case alias of the root", func(t *testing.T) {
		parent, root := caseAliasRoot(t)
		mustSandboxFS(t, os.MkdirAll(filepath.Join(root, "meta", "git"), 0o755))
		writeGitPointer(t, filepath.Join(root, ".git"), "gitdir: ../proberoot/meta/git\n")
		cause := "the git pointer " + filepath.Join(root, ".git") + " reaches " +
			filepath.Join(parent, "proberoot", "meta") + ", which is inside the reviewed root " + root +
			" under another spelling"
		requireGitRefusal(t, root, cause)
		requireGitDirsRefusal(t, root, cause)
	})
	t.Run("gitdir is a case alias of the root", func(t *testing.T) {
		parent, root := caseAliasRoot(t)
		writeGitPointer(t, filepath.Join(root, ".git"), "gitdir: ../proberoot\n")
		cause := "the git location " + filepath.Join(parent, "proberoot") + " is the reviewed root or holds it"
		requireGitRefusal(t, root, cause)
		requireGitDirsRefusal(t, root, cause)
	})
	t.Run("commondir is a case alias of the root", func(t *testing.T) {
		parent, root := caseAliasRoot(t)
		mustSandboxFS(t, os.Mkdir(filepath.Join(root, ".git"), 0o755))
		writeGitPointer(t, filepath.Join(root, ".git", "commondir"), "../../proberoot\n")
		cause := "the git location " + filepath.Join(parent, "proberoot") + " is the reviewed root or holds it"
		requireGitRefusal(t, root, cause)
		requireGitDirsRefusal(t, root, cause)
	})
	t.Run("root inside its git directory through a case alias", func(t *testing.T) {
		parent, gitdir := caseAliasRoot(t)
		root := filepath.Join(gitdir, "hooks")
		mustSandboxFS(t, os.Mkdir(root, 0o755))
		writeGitPointer(t, filepath.Join(root, ".git"), "gitdir: ../../proberoot\n")
		cause := "the git location " + filepath.Join(parent, "proberoot") + " is the reviewed root or holds it"
		requireGitRefusal(t, root, cause)
		requireGitDirsRefusal(t, root, cause)
	})
}

func caseAliasRoot(t *testing.T) (string, string) {
	t.Helper()
	parent := t.TempDir()
	root := filepath.Join(parent, "ProbeRoot")
	mustSandboxFS(t, os.Mkdir(root, 0o755))
	want, err := os.Stat(root)
	mustSandboxFS(t, err)
	if got, err := os.Stat(filepath.Join(parent, "proberoot")); err != nil || !os.SameFile(got, want) {
		t.Skip("the temp volume is case-sensitive, so a case variant names a different file")
	}
	return parent, root
}

func TestSandboxRefusesAHardlinkedGitControlFile(t *testing.T) {
	t.Run("config", func(t *testing.T) {
		root := gitRoot(t)
		config := filepath.Join(root, ".git", "config")
		writeGitPointer(t, config, "[core]\n")
		mustSandboxFS(t, os.Link(config, filepath.Join(root, "cfg")))
		cause := "the git control file " + config + " has another hard link"
		requireGitRefusal(t, root, cause)
		requireGitDirsRefusal(t, root, cause)
	})
	t.Run("the .git pointer", func(t *testing.T) {
		root, outside := t.TempDir(), t.TempDir()
		writeGitPointer(t, filepath.Join(root, ".git"), "gitdir: "+outside+"\n")
		mustSandboxFS(t, os.Link(filepath.Join(root, ".git"), filepath.Join(root, "pointer")))
		cause := "the git control file " + filepath.Join(root, ".git") + " has another hard link"
		requireGitRefusal(t, root, cause)
		requireGitDirsRefusal(t, root, cause)
	})
	t.Run("a hook in a common directory outside the root", func(t *testing.T) {
		root, common := gitRoot(t), t.TempDir()
		mustSandboxFS(t, os.Mkdir(filepath.Join(common, "hooks"), 0o755))
		hook := filepath.Join(common, "hooks", "pre-commit")
		writeGitPointer(t, hook, "#!/bin/sh\n")
		mustSandboxFS(t, os.Link(hook, filepath.Join(root, "hook.sh")))
		writeGitPointer(t, filepath.Join(root, ".git", "commondir"), common+"\n")
		realCommon, err := filepath.EvalSymlinks(common)
		mustSandboxFS(t, err)
		cause := "the git control file " + filepath.Join(realCommon, "hooks", "pre-commit") + " has another hard link"
		requireGitRefusal(t, root, cause)
		requireGitDirsRefusal(t, root, cause)
	})
}

func TestSandboxAcceptsHardlinkedGitObjects(t *testing.T) {
	root, elsewhere := gitRoot(t), t.TempDir()
	for _, rel := range []string{"ab/cdef", "pack/pack-1.pack", "info/commit-graph", "info/commit-graphs/graph-1.graph", "info/packs"} {
		payload := filepath.Join(root, ".git", "objects", filepath.FromSlash(rel))
		mustSandboxFS(t, os.MkdirAll(filepath.Dir(payload), 0o755))
		writeGitPointer(t, payload, "x")
		mustSandboxFS(t, os.Link(payload, filepath.Join(elsewhere, filepath.Base(payload))))
	}
	if _, ref := bwrapArgv(root, homeInputs(t.TempDir())); ref != nil {
		t.Errorf("linux ref = %v, want hard-linked objects accepted", ref)
	}
	if dirs := gitDirs(t, root); !slices.Equal(dirs, []string{filepath.Join(root, ".git")}) {
		t.Errorf("macOS git dirs = %v, want only .git", dirs)
	}
}

func TestSandboxGitScanContinuesPastAVanishedEntry(t *testing.T) {
	root := gitRoot(t)
	dotgit := filepath.Join(root, ".git")
	writeGitPointer(t, filepath.Join(dotgit, "a-vanishes"), "x")
	writeGitPointer(t, filepath.Join(dotgit, "config"), "[core]\n")
	mustSandboxFS(t, os.Link(filepath.Join(dotgit, "config"), filepath.Join(root, "cfg")))
	gitRootID, ref := newSandboxGitRoot(root)
	if ref != nil {
		t.Fatal(ref)
	}
	scan := newSandboxGitScanner(gitRootID, dotgit, nil)
	scan.info = func(d fs.DirEntry) (fs.FileInfo, error) {
		if d.Name() == "a-vanishes" {
			return nil, fs.ErrNotExist
		}
		return d.Info()
	}
	want := "sandbox unavailable: the git control file " + filepath.Join(dotgit, "config") + " has another hard link"
	if ref := scan.run(); ref == nil || !strings.HasPrefix(ref.Message, want) {
		t.Errorf("ref = %v, want prefix %q", ref, want)
	}
}

func TestSandboxGitScanRefusesAnUnreadableDirectory(t *testing.T) {
	root := gitRoot(t)
	locked := filepath.Join(root, ".git", "info")
	mustSandboxFS(t, os.Mkdir(locked, 0o755))
	mustSandboxFS(t, os.Chmod(locked, 0))
	t.Cleanup(func() {
		if err := os.Chmod(locked, 0o755); err != nil {
			t.Errorf("restore %s: %v", locked, err)
		}
	})
	if _, err := os.ReadDir(locked); err == nil {
		t.Skip("running with privileges that read a mode-0 directory")
	}
	cause := "could not inspect " + locked
	requireGitRefusal(t, root, cause)
	requireGitDirsRefusal(t, root, cause)
}

func TestSandboxRefusesHardlinksInNestedObjectsDirs(t *testing.T) {
	for _, rel := range []string{"hooks/objects/pre-commit", "info/objects/exclude", "worktrees/wt/objects/gitdir"} {
		t.Run(rel, func(t *testing.T) {
			root := gitRoot(t)
			file := filepath.Join(root, ".git", filepath.FromSlash(rel))
			mustSandboxFS(t, os.MkdirAll(filepath.Dir(file), 0o755))
			writeGitPointer(t, file, "x")
			mustSandboxFS(t, os.Link(file, filepath.Join(root, "alias")))
			cause := "the git control file " + file + " has another hard link"
			requireGitRefusal(t, root, cause)
			requireGitDirsRefusal(t, root, cause)
		})
	}
}

func TestSandboxRefusesAControlFileSymlinkedIntoTheRoot(t *testing.T) {
	for _, tc := range []struct{ link, target string }{
		{"config", "../cfg"},
		{"info/exclude", "../../excludes"},
		{"config.worktree", "../not-yet-there"},
	} {
		t.Run(tc.link, func(t *testing.T) {
			root := gitRoot(t)
			writeGitPointer(t, filepath.Join(root, "cfg"), "[core]\n")
			writeGitPointer(t, filepath.Join(root, "excludes"), "x\n")
			link := filepath.Join(root, ".git", filepath.FromSlash(tc.link))
			mustSandboxFS(t, os.MkdirAll(filepath.Dir(link), 0o755))
			mustSandboxFS(t, os.Symlink(tc.target, link))
			cause := "the git control file " + link + " is a symlink to " + tc.target +
				", which the command could rewrite inside the reviewed root"
			requireGitRefusal(t, root, cause)
			requireGitDirsRefusal(t, root, cause)
		})
	}
}

func TestSandboxAcceptsControlFileSymlinksItCannotReach(t *testing.T) {
	t.Run("hook into the tree", func(t *testing.T) {
		root := gitRoot(t)
		mustSandboxFS(t, os.MkdirAll(filepath.Join(root, ".git", "hooks"), 0o755))
		mustSandboxFS(t, os.Symlink("../../scripts/pre-commit", filepath.Join(root, ".git", "hooks", "pre-commit")))
		requireGitAccepted(t, root)
	})
	t.Run("hooks directory into the tree", func(t *testing.T) {
		root := gitRoot(t)
		mustSandboxFS(t, os.Mkdir(filepath.Join(root, ".husky"), 0o755))
		mustSandboxFS(t, os.Symlink("../.husky", filepath.Join(root, ".git", "hooks")))
		requireGitAccepted(t, root)
	})
	t.Run("config outside the root", func(t *testing.T) {
		root := gitRoot(t)
		outside := filepath.Join(t.TempDir(), "cfg")
		writeGitPointer(t, outside, "[core]\n")
		mustSandboxFS(t, os.Symlink(outside, filepath.Join(root, ".git", "config")))
		requireGitAccepted(t, root)
	})
	t.Run("HEAD inside the git directory", func(t *testing.T) {
		root := gitRoot(t)
		mustSandboxFS(t, os.MkdirAll(filepath.Join(root, ".git", "refs", "heads"), 0o755))
		writeGitPointer(t, filepath.Join(root, ".git", "refs", "heads", "main"), "x\n")
		mustSandboxFS(t, os.Symlink("refs/heads/main", filepath.Join(root, ".git", "HEAD")))
		requireGitAccepted(t, root)
	})
}

func requireGitAccepted(t *testing.T, root string) {
	t.Helper()
	if _, ref := bwrapArgv(root, homeInputs(t.TempDir())); ref != nil {
		t.Errorf("linux ref = %v, want accepted", ref)
	}
	if _, ref := sandboxGitDirs(root); ref != nil {
		t.Errorf("macOS ref = %v, want accepted", ref)
	}
}

func TestSandboxGitScanVisitWalkErrors(t *testing.T) {
	scan := newSandboxGitScanner(sandboxGitRoot{}, "/loc", nil)
	if ref := scan.visit("/loc/gone", nil, fs.ErrNotExist); ref != nil {
		t.Errorf("vanished entry ref = %v, want nil", ref)
	}
	ref := scan.visit("/loc/locked", nil, fs.ErrPermission)
	if want := "sandbox unavailable: could not inspect /loc/locked"; ref == nil || !strings.HasPrefix(ref.Message, want) {
		t.Errorf("permission error ref = %v, want prefix %q", ref, want)
	}
}

func TestSandboxRefusesAHardlinkedAlternatesFile(t *testing.T) {
	for _, name := range []string{"alternates", "http-alternates"} {
		t.Run(name, func(t *testing.T) {
			root := gitRoot(t)
			file := filepath.Join(root, ".git", "objects", "info", name)
			mustSandboxFS(t, os.MkdirAll(filepath.Dir(file), 0o755))
			writeGitPointer(t, file, "/elsewhere/objects\n")
			mustSandboxFS(t, os.Link(file, filepath.Join(root, "alias")))
			cause := "the git control file " + file + " has another hard link"
			requireGitRefusal(t, root, cause)
			requireGitDirsRefusal(t, root, cause)
		})
	}
}

func TestSandboxRefusesAControlFileReachingAGitDirThroughAnInRootLink(t *testing.T) {
	root := gitRoot(t)
	writeGitPointer(t, filepath.Join(root, ".git", "gitconfig"), "[core]\n")
	mustSandboxFS(t, os.Symlink(".git", filepath.Join(root, "configs")))
	link := filepath.Join(root, ".git", "config")
	mustSandboxFS(t, os.Symlink("../configs/gitconfig", link))
	cause := "the git control file " + link + " is a symlink to ../configs/gitconfig"
	requireGitRefusal(t, root, cause)
	requireGitDirsRefusal(t, root, cause)
}

func TestSandboxAcceptsALocalCloneWithASubmodule(t *testing.T) {
	base := t.TempDir()
	sub, super, clone := filepath.Join(base, "sub"), filepath.Join(base, "super"), filepath.Join(base, "clone")
	gitCommittedRepo(t, sub)
	gitCommittedRepo(t, super)
	runGit(t, super, "submodule", "add", "-q", sub, "sub")
	runGit(t, super, "commit", "-q", "-m", "sm")
	runGit(t, super, "commit-graph", "write", "--reachable")
	runGit(t, base, "clone", "-q", "--local", super, clone)
	runGit(t, clone, "submodule", "update", "-q", "--init")
	modules := filepath.Join(clone, ".git", "modules", "sub")
	requireSubmoduleObjectsHardlinked(t, modules)
	requireGitAccepted(t, clone)

	t.Run("a submodule hook linked into the tree", func(t *testing.T) {
		hook := filepath.Join(modules, "hooks", "pre-commit")
		mustSandboxFS(t, os.Symlink("../../../../scripts/pre-commit", hook))
		t.Cleanup(func() { mustSandboxFS(t, os.Remove(hook)) })
		requireGitAccepted(t, clone)
	})
	t.Run("a hard-linked submodule config", func(t *testing.T) {
		alias := filepath.Join(clone, "cfg")
		mustSandboxFS(t, os.Link(filepath.Join(modules, "config"), alias))
		t.Cleanup(func() { mustSandboxFS(t, os.Remove(alias)) })
		cause := "the git control file " + filepath.Join(modules, "config") + " has another hard link"
		requireGitRefusal(t, clone, cause)
		requireGitDirsRefusal(t, clone, cause)
	})
}

func requireSubmoduleObjectsHardlinked(t *testing.T, gitdir string) {
	t.Helper()
	linked := false
	err := filepath.WalkDir(filepath.Join(gitdir, "objects"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		info, err := d.Info()
		linked = linked || (err == nil && sandboxHasLinks(path, info))
		return err
	})
	if err != nil || !linked {
		t.Fatalf("no hard-linked object under %s (%v); the fixture no longer reproduces clone --local", gitdir, err)
	}
}

func TestSandboxReexposesALinkedWorktreesGitDir(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "repo")
	gitCommittedRepo(t, repo)
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	snap := filepath.Join(base, "snap")
	g := contenttree.Git{Cmdr: coreexec.Runner{}, Root: repo, Env: testenv.Base(nil)}
	if _, err := g.Snapshot(t.Context(), snap); err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	t.Cleanup(func() {
		if err := g.RemoveCheckout(context.Background(), snap); err != nil {
			t.Errorf("RemoveCheckout: %v", err)
		}
	})
	common, err := filepath.EvalSymlinks(filepath.Join(repo, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	dirs := []string{common, filepath.Join(common, "worktrees", "snap")}
	if got := sandboxGitOutsideDirs(snap); !slices.Equal(got, dirs) {
		t.Fatalf("outside git dirs = %v, want %v", got, dirs)
	}
	requireSnapshotBinds(t, snap, dirs)
	requireReadOnlyBindsAfterTmp(t, snap, dirs)
	requireReadOnlyProfileRules(t, snap, dirs)
}

func requireSnapshotBinds(t *testing.T, snap string, dirs []string) {
	t.Helper()
	requireWholeArgv(t, snap, []string{
		"--bind", snap, snap,
		"--ro-bind", filepath.Join(snap, ".git"), filepath.Join(snap, ".git"),
		"--ro-bind", dirs[0], dirs[0],
		"--ro-bind", dirs[1], dirs[1],
	})
}

func requireReadOnlyBindsAfterTmp(t *testing.T, root string, dirs []string) {
	t.Helper()
	argv, ref := bwrapArgv(root, homeInputs(t.TempDir()))
	if ref != nil {
		t.Fatalf("bwrapArgv: %v", ref)
	}
	joined := strings.Join(argv, "\x00")
	tmpfs := strings.Index(joined, "--tmpfs\x00/tmp")
	for _, dir := range dirs {
		if bind := strings.Index(joined, "--ro-bind\x00"+dir+"\x00"+dir+"\x00"); bind < tmpfs {
			t.Errorf("argv = %v, want %s bound read-only after the private /tmp", argv, dir)
		}
	}
}

func requireReadOnlyProfileRules(t *testing.T, root string, dirs []string) {
	t.Helper()
	profile, ref := sandboxExecProfile(&sandboxProfileInputs{
		root: root, private: t.TempDir(), gitReads: sandboxGitOutsideDirs(root),
	})
	if ref != nil {
		t.Fatalf("sandboxExecProfile: %v", ref)
	}
	for _, dir := range dirs {
		if !strings.Contains(profile, `(allow file-read* (subpath "`+dir+`"))`) {
			t.Errorf("profile misses the read allow for %s", dir)
		}
		if strings.Contains(profile, `(allow file-read* file-write* (subpath "`+dir+`"))`) {
			t.Errorf("profile allows writes to %s", dir)
		}
	}
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	argv := append([]string{
		"-c", "user.email=t@example.com", "-c", "user.name=t", "-c", "commit.gpgsign=false",
		"-c", "protocol.file.allow=always", "-c", "init.defaultBranch=main",
	}, args...)
	cmd := exec.CommandContext(t.Context(), "git", argv...)
	cmd.Dir = dir
	cmd.Env = testenv.Base(nil)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return string(out)
}

func gitCommittedRepo(t *testing.T, repo string, initArgs ...string) {
	t.Helper()
	mustSandboxFS(t, os.MkdirAll(repo, 0o755))
	runGit(t, repo, append([]string{"init", "-q"}, initArgs...)...)
	writeGitPointer(t, filepath.Join(repo, "f"), repo+"\n")
	runGit(t, repo, "add", "f")
	runGit(t, repo, "commit", "-q", "-m", "c")
}
