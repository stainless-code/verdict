//go:build darwin || linux

package hostsandbox

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func plantFiles(t *testing.T, dir string, names ...string) []string {
	t.Helper()
	var out []string
	for _, name := range names {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		out = append(out, path)
	}
	return out
}

func numbered(format string, n int) []string {
	var out []string
	for i := range n {
		out = append(out, fmt.Sprintf(format, i))
	}
	return out
}

func resolvedDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestWithholdRebuildsTheFoldersOfAFile(t *testing.T) {
	t.Parallel()
	dir := resolvedDir(t)
	files := plantFiles(t, dir, ".env", "sub/.env")
	plantFiles(t, dir, "a.go")
	sub := filepath.Join(dir, "sub")
	out := new(View).Withhold(files)
	want := []string{
		Tmpfs, dir, roBindTryOption, filepath.Join(dir, "a.go"), filepath.Join(dir, "a.go"), roBindTryOption, sub, sub,
		Tmpfs, sub,
	}
	if !slices.Equal(out.Argv, want) || !slices.Equal(out.Rebuilt, []string{dir, sub}) || out.Left != nil {
		t.Errorf("Withhold = %+v, want %q", out, want)
	}
}

func TestWithholdCoversWhereItCannotRebuild(t *testing.T) {
	t.Parallel()
	dir := resolvedDir(t)
	large := plantFiles(t, filepath.Join(dir, "large"), ".env")
	plantFiles(t, filepath.Join(dir, "large"), numbered("f%d", maxWithheldEntries)...)
	linked := plantFiles(t, filepath.Join(dir, "linked"), ".env", "one")
	if err := os.Link(linked[1], filepath.Join(dir, "linked", "two")); err != nil {
		t.Fatal(err)
	}
	stores := plantFiles(t, filepath.Join(dir, "stores"), ".env", "sub/login")
	view, err := NewView(stores[1:], nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{large[0], linked[0], stores[0]} {
		if out := view.Withhold([]string{file}); !slices.Equal(out.Argv, []string{ROBind, os.DevNull, file}) || out.Rebuilt != nil {
			t.Errorf("Withhold(%s) = %q, want one cover", file, out.Argv[:min(len(out.Argv), 6)])
		}
	}
}

func TestWithholdNamesWhatFindsNoRoom(t *testing.T) {
	t.Parallel()
	dir := resolvedDir(t)
	plantFiles(t, dir, numbered("f%d", maxWithheldEntries+1)...)
	files := plantFiles(t, dir, numbered("%d.pem", maxWithheldFiles+2)...)
	out := new(View).Withhold(append(files, filepath.Join(dir, "gone.pem")))
	if len(out.Argv) != mountOperands*maxWithheldFiles || !slices.Equal(out.Left, files[maxWithheldFiles:]) {
		t.Errorf("%d arguments, left %q, want %d covers and the last two left", len(out.Argv), out.Left, maxWithheldFiles)
	}
}
