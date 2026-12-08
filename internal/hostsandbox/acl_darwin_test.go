package hostsandbox

import (
	"context"
	"io/fs"
	"os"
	osexec "os/exec"
	"os/user"
	"path/filepath"
	"testing"
)

// TestAccessListsThatLetOthersWrite pins what a mode does not show: an entry
// that lets someone else write what only you could.
func TestAccessListsThatLetOthersWrite(t *testing.T) {
	t.Parallel()
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		entry string
		file  bool
		want  bool
	}{
		"none":                           {},
		"the home directory's own":       {entry: "group:everyone deny delete"},
		"your own":                       {entry: "user:" + me.Username + " allow add_file,delete"},
		"root's":                         {entry: "user:root allow add_file"},
		"another reads":                  {entry: "user:nobody allow list,search,readattr,readsecurity"},
		"another adds files":             {entry: "user:nobody allow add_file", want: true},
		"another adds directories":       {entry: "user:nobody allow add_subdirectory", want: true},
		"another deletes":                {entry: "user:nobody allow delete", want: true},
		"another deletes children":       {entry: "user:nobody allow delete_child", want: true},
		"another rewrites the list":      {entry: "user:nobody allow writesecurity", want: true},
		"another takes ownership":        {entry: "user:nobody allow chown", want: true},
		"a group adds files":             {entry: "group:staff allow add_file", want: true},
		"everyone, in what is made here": {entry: "group:everyone allow add_file,only_inherit,directory_inherit", want: true},
		"another writes a file":          {entry: "user:nobody allow write", file: true, want: true},
		"another appends to a file":      {entry: "user:nobody allow append", file: true, want: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := WritableByOthers(withEntry(t, tc.entry, tc.file)); got != tc.want {
				t.Errorf("WritableByOthers with %q = %v, want %v", tc.entry, got, tc.want)
			}
		})
	}
}

// withEntry is a new file or directory of yours with entry, and what it is.
func withEntry(t *testing.T, entry string, file bool) (string, fs.FileInfo) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "x")
	if file {
		madeFile(t, path, 0o700)
	} else if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if entry != "" {
		grant(t, path, entry)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return path, info
}

// grant adds one access list entry, and removes the list again so the test's
// directory can be removed.
func grant(t *testing.T, path, entry string) {
	t.Helper()
	if out, err := osexec.CommandContext(t.Context(), "/bin/chmod", "+a", entry, path).CombinedOutput(); err != nil {
		t.Fatalf("chmod +a %q: %v: %s", entry, err, out)
	}
	// The test's own context is done by the time the cleanup runs.
	after := context.WithoutCancel(t.Context())
	t.Cleanup(func() {
		_ = osexec.CommandContext(after, "/bin/chmod", "-N", path).Run() //nolint:errcheck // the removal reports it
	})
}

// TestAnAccessListThatCannotBeReadCounts pins that the rule fails closed.
func TestAnAccessListThatCannotBeReadCounts(t *testing.T) {
	t.Parallel()
	if !aclLetsOthersWrite(filepath.Join(t.TempDir(), "gone"), 0, nil) {
		t.Error("an access list that cannot be read passed")
	}
}
