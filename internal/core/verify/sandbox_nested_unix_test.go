//go:build unix

package verifycore

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSandboxGitlinksReadsEveryIndexFormat(t *testing.T) {
	for _, tc := range []struct {
		name     string
		initArgs []string
		setup    []string
	}{
		{name: "v2"},
		{name: "v4", setup: []string{"update-index", "--index-version", "4"}},
		{name: "sha256", initArgs: []string{"--object-format=sha256"}},
		{name: "skipHash", setup: []string{"config", "index.skipHash", "true"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			index := gitlinkIndex(t, tc.initArgs, tc.setup)
			got, present, reason := sandboxGitlinks(index)
			if !present || reason != "" || !slices.Equal(got, []string{"lib/sub"}) {
				t.Errorf("gitlinks = %q (present %v, reason %q), want [lib/sub]", got, present, reason)
			}
		})
	}
}

func gitlinkIndex(t *testing.T, initArgs, setup []string) string {
	t.Helper()
	repo := filepath.Join(t.TempDir(), "repo")
	gitCommittedRepo(t, repo, initArgs...)
	if setup != nil {
		runGit(t, repo, setup...)
	}
	mustSandboxFS(t, os.MkdirAll(filepath.Join(repo, "lib"), 0o755))
	for _, name := range []string{"lib/a.txt", "lib/b.txt", "libz.txt"} {
		writeGitPointer(t, filepath.Join(repo, filepath.FromSlash(name)), name)
	}
	runGit(t, repo, "add", ".")
	head := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD"))
	runGit(t, repo, "update-index", "--add", "--cacheinfo", "160000,"+head+",lib/sub")
	return filepath.Join(repo, ".git", "index")
}

func TestSandboxGitlinksRefusesASplitIndex(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "repo")
	gitCommittedRepo(t, repo)
	runGit(t, repo, "update-index", "--split-index")
	if got, present, reason := sandboxGitlinks(filepath.Join(repo, ".git", "index")); !present || reason == "" {
		t.Errorf("gitlinks = %q (present %v), want a split-index refusal", got, present)
	}
}

func TestSandboxArgvHoldsANestedRepository(t *testing.T) {
	root := gitRoot(t)
	gitCommittedRepo(t, filepath.Join(root, "libs", "sub"))
	phys := physicalPath(t, root)
	requireWholeArgv(t, root, []string{
		"--bind", root, root,
		"--ro-bind", filepath.Join(root, ".git"), filepath.Join(root, ".git"),
		"--bind", filepath.Join(phys, "libs"), filepath.Join(phys, "libs"),
		"--bind", filepath.Join(phys, "libs", "sub"), filepath.Join(phys, "libs", "sub"),
		"--ro-bind", filepath.Join(phys, "libs", "sub", ".git"), filepath.Join(phys, "libs", "sub", ".git"),
	})
}

func TestSandboxArgvHoldsANonAbsorbedSubmodule(t *testing.T) {
	root := filepath.Join(t.TempDir(), "super")
	gitCommittedRepo(t, root)
	gitCommittedRepo(t, filepath.Join(root, "sub"))
	runGit(t, root, "submodule", "add", "-q", "./sub", "sub")
	if info, err := os.Lstat(filepath.Join(root, "sub", ".git")); err != nil || !info.IsDir() {
		t.Fatalf("sub/.git = %v (%v), want the non-absorbed git directory", info, err)
	}
	phys := physicalPath(t, root)
	requireWholeArgv(t, root, []string{
		"--bind", root, root,
		"--ro-bind", filepath.Join(root, ".git"), filepath.Join(root, ".git"),
		"--bind", filepath.Join(phys, "sub"), filepath.Join(phys, "sub"),
		"--ro-bind", filepath.Join(phys, "sub", ".git"), filepath.Join(phys, "sub", ".git"),
	})
}

func TestSandboxArgvHoldsAnUnpopulatedSubmodulePath(t *testing.T) {
	root := filepath.Join(t.TempDir(), "super")
	gitCommittedRepo(t, root)
	head := strings.TrimSpace(runGit(t, root, "rev-parse", "HEAD"))
	runGit(t, root, "update-index", "--add", "--cacheinfo", "160000,"+head+",vendor/lib")
	mustSandboxFS(t, os.MkdirAll(filepath.Join(root, "vendor", "lib"), 0o755))
	phys := physicalPath(t, root)
	requireWholeArgv(t, root, []string{
		"--bind", root, root,
		"--ro-bind", filepath.Join(root, ".git"), filepath.Join(root, ".git"),
		"--bind", filepath.Join(phys, "vendor"), filepath.Join(phys, "vendor"),
		"--ro-bind", filepath.Join(phys, "vendor", "lib"), filepath.Join(phys, "vendor", "lib"),
	})
	mustSandboxFS(t, os.Remove(filepath.Join(root, "vendor", "lib")))
	requireGitRefusal(t, root, "the submodule path "+filepath.Join(phys, "vendor", "lib")+" is missing")
}

func TestSandboxFollowsANestedGitdirFile(t *testing.T) {
	root := gitRoot(t)
	mustSandboxFS(t, os.MkdirAll(filepath.Join(root, "meta-sub"), 0o755))
	mustSandboxFS(t, os.MkdirAll(filepath.Join(root, "sub"), 0o755))
	writeGitPointer(t, filepath.Join(root, "sub", ".git"), "gitdir: ../meta-sub\n")
	phys := physicalPath(t, root)
	requireWholeArgv(t, root, []string{
		"--bind", root, root,
		"--ro-bind", filepath.Join(root, ".git"), filepath.Join(root, ".git"),
		"--ro-bind", filepath.Join(root, "meta-sub"), filepath.Join(root, "meta-sub"),
		"--bind", filepath.Join(phys, "sub"), filepath.Join(phys, "sub"),
		"--ro-bind", filepath.Join(phys, "sub", ".git"), filepath.Join(phys, "sub", ".git"),
	})
	if dirs := gitDirs(t, root); !slices.Contains(dirs, filepath.Join(phys, "meta-sub")) {
		t.Errorf("macOS git dirs = %q, want %s denied", dirs, filepath.Join(phys, "meta-sub"))
	}
}

func TestSandboxRefusesASymlinkedNestedGitDir(t *testing.T) {
	root, elsewhere := gitRoot(t), t.TempDir()
	mustSandboxFS(t, os.MkdirAll(filepath.Join(root, "sub"), 0o755))
	mustSandboxFS(t, os.Symlink(elsewhere, filepath.Join(root, "sub", ".git")))
	cause := "the reviewed root's " + filepath.Join(physicalPath(t, root), "sub", ".git") + " is a symlink"
	requireGitRefusal(t, root, cause)
	requireGitDirsRefusal(t, root, cause)
}

func physicalPath(t *testing.T, path string) string {
	t.Helper()
	phys, err := filepath.EvalSymlinks(path)
	mustSandboxFS(t, err)
	return phys
}

func TestSandboxNestedWalkRefusesPastItsBound(t *testing.T) {
	root := gitRoot(t)
	for i := range 5 {
		mustSandboxFS(t, os.Mkdir(filepath.Join(root, fmt.Sprintf("d%d", i)), 0o755))
	}
	gitRootID, ref := newSandboxGitRoot(root)
	if ref != nil {
		t.Fatal(ref)
	}
	_, ref = sandboxFindNested(gitRootID, "", 3)
	if want := "sandbox unavailable: the reviewed root " + root + " holds more than 3 directories"; ref == nil ||
		!strings.HasPrefix(ref.Message, want) {
		t.Errorf("ref = %v, want prefix %q", ref, want)
	}
	if _, ref := sandboxFindNested(gitRootID, "", 7); ref != nil {
		t.Errorf("within the bound: ref = %v, want none", ref)
	}
}

func TestSandboxGitScanIsLinearInSubmodules(t *testing.T) {
	root := gitRoot(t)
	dotgit := filepath.Join(root, ".git")
	const modules = 300
	writeSubmoduleGitdirs(t, dotgit, modules)
	gitRootID, ref := newSandboxGitRoot(root)
	if ref != nil {
		t.Fatal(ref)
	}
	scan := newSandboxGitScanner(gitRootID, dotgit, nil)
	if ref := scan.run(); ref != nil {
		t.Fatal(ref)
	}
	if scan.pushes != modules || scan.depth != 2 {
		t.Fatalf("pushes = %d, deepest stack = %d; want %d and 2", scan.pushes, scan.depth, modules)
	}
	if limit := modules * 6 * 4; scan.checks > limit {
		t.Errorf("ancestry comparisons = %d, want at most %d (linear in entries)", scan.checks, limit)
	}
}

func writeSubmoduleGitdirs(t *testing.T, dotgit string, n int) {
	t.Helper()
	for i := range n {
		dir := filepath.Join(dotgit, "modules", fmt.Sprintf("m%03d", i))
		mustSandboxFS(t, os.MkdirAll(filepath.Join(dir, "refs"), 0o755))
		for _, name := range []string{"HEAD", "config", "refs/x"} {
			writeGitPointer(t, filepath.Join(dir, filepath.FromSlash(name)), "x")
		}
	}
}

func TestSandboxRefusesAHardlinkInANonFanoutObjectsDir(t *testing.T) {
	for _, dir := range []string{"abc", "AB", "zz"} {
		t.Run(dir, func(t *testing.T) {
			root := gitRoot(t)
			file := filepath.Join(root, ".git", "objects", dir, "x")
			mustSandboxFS(t, os.MkdirAll(filepath.Dir(file), 0o755))
			writeGitPointer(t, file, "x")
			mustSandboxFS(t, os.Link(file, filepath.Join(root, "alias")))
			requireGitRefusal(t, root, "the git control file "+file+" has another hard link")
		})
	}
}

func TestSandboxAcceptsARecursiveLocalClone(t *testing.T) {
	base := t.TempDir()
	leaf, mid, top, clone := filepath.Join(base, "leaf"), filepath.Join(base, "mid"), filepath.Join(base, "top"),
		filepath.Join(base, "clone")
	gitCommittedRepo(t, leaf)
	gitCommittedRepo(t, mid)
	runGit(t, mid, "submodule", "add", "-q", leaf, "leaf")
	runGit(t, mid, "commit", "-q", "-m", "leaf")
	gitCommittedRepo(t, top)
	runGit(t, top, "submodule", "add", "-q", mid, "mid")
	runGit(t, top, "commit", "-q", "-m", "mid")
	runGit(t, base, "clone", "-q", "--local", top, clone)
	runGit(t, clone, "submodule", "update", "-q", "--init", "--recursive")
	inner := filepath.Join(clone, ".git", "modules", "mid", "modules", "leaf")
	requireSubmoduleObjectsHardlinked(t, inner)
	requireGitAccepted(t, clone)

	alias := filepath.Join(clone, "cfg")
	mustSandboxFS(t, os.Link(filepath.Join(inner, "config"), alias))
	cause := "the git control file " + filepath.Join(inner, "config") + " has another hard link"
	requireGitRefusal(t, clone, cause)
	requireGitDirsRefusal(t, clone, cause)
}

func TestSandboxNestedWalkFollowsASymlinkedRoot(t *testing.T) {
	base := t.TempDir()
	app := filepath.Join(base, "checkouts", "app")
	gitCommittedRepo(t, app)
	gitCommittedRepo(t, filepath.Join(app, "libs", "sub"))
	mustSandboxFS(t, os.MkdirAll(filepath.Join(app, "meta-sub"), 0o755))
	mustSandboxFS(t, os.MkdirAll(filepath.Join(app, "pointed"), 0o755))
	writeGitPointer(t, filepath.Join(app, "pointed", ".git"), "gitdir: ../meta-sub\n")
	link := filepath.Join(base, "current")
	mustSandboxFS(t, os.Symlink(app, link))
	phys := physicalPath(t, app)

	argv, ref := bwrapArgv(link, homeInputs(t.TempDir()))
	if ref != nil {
		t.Fatalf("bwrapArgv: %v", ref)
	}
	for _, held := range []string{filepath.Join(phys, "libs", "sub", ".git"), filepath.Join(phys, "pointed", ".git")} {
		if !slices.Contains(argv, held) {
			t.Errorf("argv = %q, want %s held read-only", argv, held)
		}
	}
	if dirs := gitDirs(t, link); !slices.Contains(dirs, filepath.Join(phys, "meta-sub")) {
		t.Errorf("macOS git dirs = %q, want %s denied", dirs, filepath.Join(phys, "meta-sub"))
	}
}

func TestSandboxGitDirsReadsNoIndex(t *testing.T) {
	t.Run("split index", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "repo")
		gitCommittedRepo(t, root)
		runGit(t, root, "update-index", "--split-index")
		requireGitRefusal(t, root, "could not read the git index")
		if _, ref := sandboxGitDirs(root); ref != nil {
			t.Errorf("macOS ref = %v, want none", ref)
		}
	})
	t.Run("missing submodule path", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "repo")
		gitCommittedRepo(t, root)
		head := strings.TrimSpace(runGit(t, root, "rev-parse", "HEAD"))
		runGit(t, root, "update-index", "--add", "--cacheinfo", "160000,"+head+",vendor/lib")
		requireGitRefusal(t, root, "the submodule path")
		if _, ref := sandboxGitDirs(root); ref != nil {
			t.Errorf("macOS ref = %v, want none", ref)
		}
	})
}

func TestSandboxGitDirsScansARootWithoutGit(t *testing.T) {
	root := t.TempDir()
	mustSandboxFS(t, os.MkdirAll(filepath.Join(root, "meta"), 0o755))
	mustSandboxFS(t, os.MkdirAll(filepath.Join(root, "sub"), 0o755))
	writeGitPointer(t, filepath.Join(root, "sub", ".git"), "gitdir: ../meta\n")
	if dirs := gitDirs(t, root); !slices.Contains(dirs, filepath.Join(physicalPath(t, root), "meta")) {
		t.Errorf("macOS git dirs = %q, want %s denied", dirs, filepath.Join(physicalPath(t, root), "meta"))
	}
}
