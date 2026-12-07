package hostsandbox

import (
	"os"
	"testing"
)

// TestAnOwnedDirectoryCanBeReplacedWhateverItsMode proves a directory this user
// owns counts as one whose entries can be replaced: the user can make it
// writable during a run.
func TestAnOwnedDirectoryCanBeReplacedWhateverItsMode(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	must(t, os.Chmod(dir, 0o500))
	t.Cleanup(func() { must(t, os.Chmod(dir, 0o700)) })
	if !replaceable(dir) {
		t.Error("an owned directory without write permission was taken as fixed")
	}
	if os.Geteuid() != 0 && replaceable("/usr") {
		t.Error("a directory root owns was taken as replaceable")
	}
}
