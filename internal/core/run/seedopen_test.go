package run

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const otherSecret = "another-agents-secret"

func hardLinkOrSkip(t *testing.T, target, name string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(name)
	if err := os.Link(target, name); err != nil {
		t.Skipf("hard links are not available here: %v", err)
	}
}

func TestSeedPathRefusesAHardLinkedSeed(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, agent, path, want string }{
		{
			name: "seed", agent: "codex", path: ".codex/auth.json",
			want: "the seed %s has another hard link, so it may be a different file under this name: " +
				"replace it with a copy of its own",
		},
		{
			name: "database", agent: "opencode", path: ".local/share/opencode/opencode.db",
			want: "the login database %s has another hard link, so it may be a different file under this name: " +
				"replace it with a copy of its own, leaving its log beside it",
		},
		{
			name: "log", agent: "opencode", path: ".local/share/opencode/opencode.db-wal",
			want: "the database log %s has another hard link, so it may be a different file under this name: " +
				"replace it with a copy of its own",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home := mustResolve(t, t.TempDir())
			plantOpencodeDB(t, filepath.Join(home, ".local", "share"))
			writeUnder(t, home, ".ssh/id_rsa", otherSecret)
			path := filepath.Join(home, filepath.FromSlash(tc.path))
			hardLinkOrSkip(t, filepath.Join(home, ".ssh", "id_rsa"), path)
			assertSeedPathCase(t, tc.agent, strings.Replace(tc.want, "%s", path, 1), "HOME="+home)
		})
	}
}

func TestSeedPathRefusesWhatItCannotSeedFrom(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		plant           func(t *testing.T, home string)
		name, want      string
		path            string
		relocatedToHome bool
	}{
		{
			name: "oversized seed", path: ".codex/auth.json",
			plant: func(t *testing.T, home string) {
				t.Helper()
				writeUnder(t, home, ".codex/auth.json", strings.Repeat("x", seedCap+1))
			},
			want: "the seed {path} is larger than a login or configuration file: put that file back in its " +
				"place, or move it aside and sign in again",
		},
		{
			name: "state directory is a file", path: ".codex",
			plant: func(t *testing.T, home string) {
				t.Helper()
				writeUnder(t, home, ".codex", "not a directory")
			},
			want: "{path} is not a directory: replace it with a directory, or move it aside and sign in again",
		},
		{
			name: "relocation names HOME", path: "", relocatedToHome: true,
			plant: func(*testing.T, string) {},
			want: "the state root {path} is the filesystem root, HOME, or an ancestor of HOME; " +
				"point the variable that relocates it below HOME or elsewhere",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home := mustResolve(t, t.TempDir())
			tc.plant(t, home)
			env := []string{"HOME=" + home}
			if tc.relocatedToHome {
				env = append(env, "CODEX_HOME="+home)
			}
			path := filepath.Join(home, filepath.FromSlash(tc.path))
			assertSeedPathCase(t, "codex", strings.ReplaceAll(tc.want, "{path}", path), env...)
		})
	}
}

type seedSwap struct{ name, agent, swap string }

func TestSeedingRefusesAPathSwappedForALink(t *testing.T) {
	restore := seedStepOpening
	defer func() { seedStepOpening = restore }()
	for _, tc := range []seedSwap{
		{name: "state directory", agent: "codex", swap: ".codex"},
		{name: "seed", agent: "codex", swap: ".codex/auth.json"},
		{name: "directory on the way", agent: "opencode", swap: ".local/share/opencode"},
		{name: "database", agent: "opencode", swap: ".local/share/opencode/opencode.db"},
		{name: "database log", agent: "opencode", swap: ".local/share/opencode/opencode.db-wal"},
	} {
		t.Run(tc.name, func(t *testing.T) { assertSwapRefused(t, tc) })
	}
}

func assertSwapRefused(t *testing.T, tc seedSwap) {
	t.Helper()
	home, other, tmp := mustResolve(t, t.TempDir()), mustResolve(t, t.TempDir()), t.TempDir()
	plantOpencodeDB(t, filepath.Join(home, ".local", "share"))
	writeUnder(t, home, ".codex/auth.json", `{"mine":true}`)
	writeUnder(t, home, ".local/share/opencode/opencode.db-wal", "")
	swapped := filepath.Join(home, filepath.FromSlash(tc.swap))
	plantOtherSide(t, other)

	target := filepath.Join(other, filepath.Base(swapped))
	staged := false
	seedStepOpening = func(path string) {
		if path != swapped || staged {
			return
		}
		staged = true
		if err := os.Rename(swapped, swapped+".was"); err != nil {
			t.Fatal(err)
		}
		symlinkOrSkip(t, target, swapped)
	}
	def, _ := lookupAgent(tc.agent)
	_, _, err := ephemeralEnv(&def, []string{"HOME=" + home}, tmp)
	if !staged {
		t.Fatalf("seeding never opened %s", swapped)
	}
	if _, ok := errors.AsType[*seedPathError](err); !ok {
		t.Errorf("a swapped %s = %v, want the seed refusal", tc.name, err)
	}
	assertNothingSeededFrom(t, tmp, otherSecret)
}

// A filesystem can give a later file the same inode number.
func TestSeedingRefusesALinkThatPassesForWhatWasSeen(t *testing.T) {
	same, step := sameAsSeen, seedStepOpening
	t.Cleanup(func() { sameAsSeen, seedStepOpening = same, step })
	sameAsSeen = func(fs.FileInfo, fs.FileInfo) bool { return true }
	for _, tc := range []struct{ swap, target string }{
		{swap: "state/auth.json", target: "other.json"},
		{swap: "state", target: "other"},
	} {
		t.Run(tc.swap, func(t *testing.T) { assertPassedOffLinkRefused(t, tc.swap, tc.target) })
	}
}

func assertPassedOffLinkRefused(t *testing.T, swap, target string) {
	t.Helper()
	home := mustResolve(t, t.TempDir())
	writeUnder(t, home, "state/auth.json", "mine")
	writeUnder(t, home, "state/other.json", otherSecret)
	writeUnder(t, home, "other/auth.json", otherSecret)
	swapped := filepath.Join(home, filepath.FromSlash(swap))
	seedStepOpening = relinkWhenOpening(t, swapped, filepath.FromSlash(target))
	root, err := os.OpenRoot(home)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	f, err := openSeed(root, filepath.Join("state", "auth.json"))
	if err == nil {
		_ = f.Close()
		t.Fatalf("%s became a link, and the seed was opened through it", swap)
	}
	if _, ok := errors.AsType[*seedPathError](err); !ok && !errors.Is(err, errSeedLinked) {
		t.Errorf("openSeed = %v, want the link refusal", err)
	}
}

func plantOtherSide(t *testing.T, other string) {
	t.Helper()
	plantOpencodeDB(t, other)
	writeUnder(t, other, "opencode.db", string(readSeeded(t, filepath.Join(other, "opencode", "opencode.db"))))
	for _, rel := range []string{".codex/auth.json", "auth.json", "opencode/auth.json", "opencode.db-wal"} {
		writeUnder(t, other, rel, otherSecret)
	}
}

func assertNothingSeededFrom(t *testing.T, tmp, canary string) {
	t.Helper()
	err := filepath.WalkDir(tmp, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := os.ReadFile(path)
		if strings.Contains(string(raw), canary) {
			t.Errorf("%s holds another agent's file", path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func renameDirOver(t *testing.T, path string, times int) {
	t.Helper()
	restore := seedStepOpening
	t.Cleanup(func() { seedStepOpening = restore })
	staged := 0
	seedStepOpening = func(at string) {
		if at != path || staged >= times {
			return
		}
		staged++
		next := fmt.Sprintf("%s.next%d", path, staged)
		writeUnder(t, next, "auth.json", `{"renamed":true}`)
		if err := os.Rename(path, fmt.Sprintf("%s.was%d", path, staged)); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(next, path); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSeedingRetriesADirectoryRenamedOver(t *testing.T) {
	for _, tc := range []struct {
		name    string
		times   int
		refused bool
	}{
		{name: "once", times: 1},
		{name: "at every attempt", times: seedOpenAttempts, refused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, tmp := mustResolve(t, t.TempDir()), t.TempDir()
			writeUnder(t, home, ".codex/auth.json", `{"mine":true}`)
			renameDirOver(t, filepath.Join(home, ".codex"), tc.times)
			def, _ := lookupAgent("codex")
			_, _, err := ephemeralEnv(&def, []string{"HOME=" + home}, tmp)
			if (err != nil) != tc.refused {
				t.Errorf("seeding = %v, want refused %v", err, tc.refused)
			}
		})
	}
}

func TestLoginDatabaseAndLogComeFromOneDirectory(t *testing.T) {
	restore := seedStepOpening
	t.Cleanup(func() { seedStepOpening = restore })
	home := mustResolve(t, t.TempDir())
	dir := filepath.Join(home, "opencode")
	writeUnder(t, dir, "opencode.db", "db")
	writeUnder(t, dir, "opencode.db-wal", "log")
	seedStepOpening = func(at string) {
		if at != filepath.Join(dir, "opencode.db") {
			return
		}
		if err := errors.Join(os.Rename(dir, dir+".was"), os.Mkdir(dir, 0o700)); err != nil {
			t.Fatal(err)
		}
	}
	files, err := openLoginDB(statePath{path: home, base: home}, filepath.Join("opencode", "opencode.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer files.Close()
	if files.wal == nil {
		t.Fatal("the log was lost with the renamed directory")
	}
}

func relinkWhenOpening(t *testing.T, swapped, target string) func(string) {
	t.Helper()
	return func(at string) {
		if at != swapped {
			return
		}
		if err := os.Rename(swapped, swapped+".was"); err != nil {
			t.Fatal(err)
		}
		symlinkOrSkip(t, target, swapped)
	}
}
