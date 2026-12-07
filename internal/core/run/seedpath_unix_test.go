//go:build darwin || linux

package run

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// TestSeedPathRefusesASpecialFile proves a FIFO or a socket where a seed, the
// login database, or its log should be refuses naming it, without waiting on
// it and without the open's own error.
func TestSeedPathRefusesASpecialFile(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, agent, path, want string }{
		{
			name: "seed", agent: "codex", path: ".codex/auth.json",
			want: "the seed %s is not a regular file: replace it with a regular file, " +
				"or move it aside and sign in again",
		},
		{
			name: "database", agent: "opencode", path: ".local/share/opencode/opencode.db",
			want: "the login database %s is not a regular file: replace it with a regular database file, " +
				"set OPENCODE_DB to one, or move it aside and sign in again",
		},
		{
			name: "log", agent: "opencode", path: ".local/share/opencode/opencode.db-wal",
			want: "the database log %s is not a regular file: replace it with a regular file, or move it aside",
		},
	} {
		for kind, plant := range map[string]func(*testing.T, string){"FIFO": plantFIFO, "socket": plantSocket} {
			t.Run(kind+" "+tc.name, func(t *testing.T) {
				t.Parallel()
				assertSpecialFileRefused(t, plant, tc.agent, tc.path, tc.want)
			})
		}
	}
}

// assertSpecialFileRefused plants a special file at rel below a home holding
// opencode's data and proves agent's refusal, want naming its path.
func assertSpecialFileRefused(t *testing.T, plant func(*testing.T, string), agent, rel, want string) {
	t.Helper()
	home := mustResolve(t, t.TempDir())
	plantOpencodeDB(t, filepath.Join(home, ".local", "share"))
	path := filepath.Join(home, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(path)
	plant(t, path)
	assertSeedPathCase(t, agent, fmt.Sprintf(want, path), "HOME="+home)
}

// plantFIFO makes a FIFO at path.
func plantFIFO(t *testing.T, path string) {
	t.Helper()
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
}

// plantSocket puts a unix socket at path: bound under a short name, which a
// socket needs, then moved into place.
func plantSocket(t *testing.T, path string) {
	t.Helper()
	sock, _ := listenUnix(t)
	if err := os.Rename(sock, path); err != nil {
		t.Fatal(err)
	}
}

// TestSeedPathRefusesAStateDirectoryThatIsAFIFO proves a FIFO where the state
// directory should be refuses without waiting for a writer.
func TestSeedPathRefusesAStateDirectoryThatIsAFIFO(t *testing.T) {
	t.Parallel()
	home := mustResolve(t, t.TempDir())
	path := filepath.Join(home, ".codex")
	plantFIFO(t, path)
	assertSeedPathCase(t, "codex", path+" is not a directory: replace it with a directory, "+
		"or move it aside and sign in again", "HOME="+home)
}

// TestSeedPathRefusesAnUnreadableSeed proves a login the launch may not read
// refuses naming it, never the agent binary.
func TestSeedPathRefusesAnUnreadableSeed(t *testing.T) {
	t.Parallel()
	home := mustResolve(t, t.TempDir())
	writeUnder(t, home, ".codex/auth.json", "{}")
	path := filepath.Join(home, ".codex", "auth.json")
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	if f, err := os.Open(path); err == nil {
		_ = f.Close()
		t.Skip("this user reads a mode-0 file (root); the refusal cannot be staged")
	}
	assertSeedPathCase(t, "codex", "the seed "+path+" cannot be read (open without following symlinks: "+
		"openat auth.json: permission denied): make it readable, or move it aside and sign in again", "HOME="+home)
}
