package archtest

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/gitcmd"
	"github.com/stainless-code/verdict/internal/testenv"
)

const releaseCommitStep = "Check whether the release belongs to this commit"

// TestReleaseChecksFollowTheTaggedCommit runs the step that decides whether
// the signature check and the attestation run. A second run of the release
// commit needs both; any other commit must attest nothing.
func TestReleaseChecksFollowTheTaggedCommit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the release job runs on Linux; a Windows bash may be WSL's, with other paths")
	}
	bash, node := releaseTool(t, "bash"), releaseTool(t, "node")
	script := stepRunScript(t, readRepoFile(t, moduleRoot(t), ".github/workflows/release.yml"), releaseCommitStep)
	root := t.TempDir()
	setVersion(t, root, "1.2.3")
	releaseGit(t, root, "tag", "v1.2.2")
	untagged := releaseGit(t, root, "rev-parse", "HEAD")
	check := func(name, sha, want string) {
		t.Helper()
		if got := runReleaseStep(t, bash, node, script, root, sha); got != "current="+want {
			t.Errorf("%s: wrote %q, want current=%s", name, got, want)
		}
	}
	check("a version with no tag", untagged, "false")
	releaseGit(t, root, "tag", "-a", "-m", "v1.2.3", "v1.2.3")
	check("the tagged commit, first or second run", untagged, "true")
	setVersion(t, root, "1.2.3")
	check("a later push at the same version", releaseGit(t, root, "rev-parse", "HEAD"), "false")
	setVersion(t, root, "1.3.0")
	check("a Version-PR run, which bumps the version in the checkout", untagged, "false")
}

func releaseTool(t *testing.T, name string) string {
	t.Helper()
	bin, err := exec.LookPath(name)
	if err != nil {
		t.Skipf("%s not on PATH", name)
	}
	return bin
}

// setVersion commits a package.json at version, on a new commit every time.
func setVersion(t *testing.T, root, version string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, "package.json"), []byte(`{"version": "`+version+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	testenv.Checkout(t, root)
}

func releaseGit(t *testing.T, root string, args ...string) string {
	t.Helper()
	argv := gitcmd.Argv(root, args...)
	return releaseOutput(t, root, nil, argv[0], argv[1:]...)
}

// runReleaseStep returns what the step wrote to its GITHUB_OUTPUT.
func runReleaseStep(t *testing.T, bash, node, script, root, sha string) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "output")
	path := filepath.Dir(node) + string(os.PathListSeparator) + os.Getenv("PATH")
	releaseOutput(t, root, []string{"GITHUB_SHA=" + sha, "GITHUB_OUTPUT=" + filepath.ToSlash(out), "PATH=" + path}, bash, "-c", script)
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(raw))
}

func releaseOutput(t *testing.T, dir string, env []string, name string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), name, args...)
	cmd.Dir = dir
	cmd.Env = append(gitcmd.Env(testenv.Base(nil)), env...)
	cmd.WaitDelay = 10 * time.Second
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %q: %v\n%s", name, args, err, out)
	}
	return strings.TrimSpace(string(out))
}
