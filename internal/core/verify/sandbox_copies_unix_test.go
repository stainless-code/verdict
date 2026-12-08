//go:build darwin || linux

package verifycore

import (
	"os"
	"path/filepath"
	"testing"

	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/testenv"
)

// TestSandboxHidesCopiesBesideACredential reads, through the real mechanism,
// what a refresh or a backup leaves beside a credential: a file, a directory,
// and a link with the copy kept elsewhere.
func TestSandboxHidesCopiesBesideACredential(t *testing.T) {
	root := t.TempDir()
	writeSandboxFile(t, filepath.Join(root, ".git", "HEAD"), "ref: refs/heads/main\n")
	// Outside the checkout: on Linux one holding a credential path is refused.
	home := homeOutsideTmp(t)
	for _, rel := range []string{".netrc", ".netrc.backup", ".ssh.old/id_rsa", "notes/kept"} {
		writeSandboxFile(t, filepath.Join(home, filepath.FromSlash(rel)), "secret")
	}
	writeSandboxFile(t, filepath.Join(home, "visible"), "visible")
	if err := os.Symlink(filepath.Join(home, "notes", "kept"), filepath.Join(home, ".vault-token.bak")); err != nil {
		t.Fatal(err)
	}
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home}
	ctx, cancel := probeContext()
	defer cancel()
	sb, ref := prepareSandbox(ctx, coreexec.Watchdog{}, root, root, sandboxInputs{childEnv: env, accountHome: home}, false)
	if ref != nil {
		testenv.SkipMechanismf(t, "no usable sandbox: %v", ref)
	}
	defer closeSandbox(t, sb)
	const read = `cd "$HOME" && cat .netrc .netrc.backup .ssh.old/id_rsa .vault-token.bak notes/kept visible 2>/dev/null; true`
	res, ref := runCommand(ctx, coreexec.Watchdog{}, read, 60, root, env, sb)
	if ref != nil || res.Stdout != "visible" {
		t.Errorf("the command read %q (exit %d, %v), want only the file named after no credential", res.Stdout, res.ExitCode, ref)
	}
}
