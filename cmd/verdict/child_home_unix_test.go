//go:build unix

package main

import (
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
)

// ghHomeStub reports the HOME it was started with, and whether the hosts file
// gh would read from it is the one planted in the working directory. gh joins
// an empty HOME to a relative path. -ef compares the files without reading
// either.
const ghHomeStub = `#!/bin/sh
printf 'HOME=%s\n' "${HOME-<unset>}" >>"$STUB_LOG"
if [ "${HOME:+$HOME/}.config/gh/hosts.yml" -ef .config/gh/hosts.yml ] ||
	[ "${HOME:+$HOME/}.config/gh/hosts.yml" -ef rel/.config/gh/hosts.yml ]; then
	printf 'read the planted hosts.yml\n' >>"$STUB_LOG"
fi
`

func TestAChildNeverReadsItsHomeFromTheWorkingDirectory(t *testing.T) {
	account, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	for _, home := range []string{"<unset>", "", ".", "rel"} {
		t.Run("HOME="+home, func(t *testing.T) {
			assertEveryLine(t, ghSawUnder(t, home), "HOME="+account.HomeDir+"\n")
		})
	}
}

func assertEveryLine(t *testing.T, log, want string) {
	t.Helper()
	for line := range strings.Lines(log) {
		if line != want {
			t.Errorf("gh saw %q, want %q", line, want)
		}
	}
}

// ghSawUnder runs doctor under home, in a directory that plants a gh login,
// and returns what each gh it started reported.
func ghSawUnder(t *testing.T, home string) string {
	t.Helper()
	hermeticEnv(t)
	t.Chdir(t.TempDir())
	plant(t, ".config/gh/hosts.yml", "github.com: {user: planted}\n")
	plant(t, "rel/.config/gh/hosts.yml", "github.com: {user: planted}\n")
	stubs, log := t.TempDir(), filepath.Join(t.TempDir(), "gh.log")
	if err := os.WriteFile(filepath.Join(stubs, "gh"), []byte(ghHomeStub), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STUB_LOG", log)
	t.Setenv("PATH", stubs)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", home)
	if home == "<unset>" {
		if err := os.Unsetenv("HOME"); err != nil {
			t.Fatal(err)
		}
	}
	runCapture(t, []string{"doctor"})
	raw, err := os.ReadFile(log)
	if err != nil {
		t.Fatalf("gh was never started: %v", err)
	}
	return string(raw)
}
