//go:build unix

package extensioncore

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/hostsandbox"
)

// TestAPlanRefusesACredentialLinkSinceReplaced pins what a held Linux launch
// asks before it starts: a login kept as a link must still be that link, since
// only where it led was mounted over.
func TestAPlanRefusesACredentialLinkSinceReplaced(t *testing.T) {
	b, link := linkedLoginBox(t)
	plan, err := b.bwrap()
	if err != nil {
		t.Fatal(err)
	}
	if err := plan.unmoved(); err != nil {
		t.Fatalf("nothing moved: %v", err)
	}
	if err := errors.Join(os.Remove(link), os.WriteFile(link, []byte("new login"), 0o600)); err != nil {
		t.Fatal(err)
	}
	if err := plan.unmoved(); err == nil || !strings.Contains(err.Error(), link+" was relinked") {
		t.Errorf("unmoved = %v, want the replaced link refused", err)
	}
}

// linkedLoginBox is a launch whose HOME keeps a login as a link, and the link.
func linkedLoginBox(t *testing.T) (b box, link string) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, target := filepath.Join(dir, "home"), filepath.Join(dir, "elsewhere")
	b = box{view: filepath.Join(dir, "view"), bin: filepath.Join(dir, "bin"), tmp: filepath.Join(dir, "tmp")}
	link = filepath.Join(home, ".netrc")
	if err := errors.Join(os.Mkdir(home, 0o700), os.Mkdir(b.view, 0o700), os.Mkdir(b.bin, 0o700), os.Mkdir(b.tmp, 0o700),
		os.WriteFile(target, nil, 0o600), os.Symlink(target, link)); err != nil {
		t.Fatal(err)
	}
	env := []string{"HOME=" + home}
	b.reviewed, b.inputs = b.view, hostsandbox.Inputs{ChildEnv: env, HostEnv: env}
	return b, link
}
