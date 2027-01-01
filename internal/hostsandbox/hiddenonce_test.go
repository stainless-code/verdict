//go:build darwin || linux

package hostsandbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// TestALaterPlanHidesWhatAnEarlierOneHid changes files between two plans of one
// launch. Each change is a command and its names; key.pem has the second name
// key.too from the start. The second plan hides what is still there.
func TestALaterPlanHidesWhatAnEarlierOneHid(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		open    string
		changes []string
	}{
		"nothing changed":                   {},
		"deleted and written back":          {changes: []string{"rm .env", "write .env"}},
		"saved over":                        {changes: []string{"write new", "mv new .env"}},
		"deleted":                           {changes: []string{"rm .env"}, open: ".env"},
		"renamed":                           {changes: []string{"mv .env env.saved"}, open: ".env"},
		"renamed, and a new one written":    {changes: []string{"mv .env env.saved", "write .env"}, open: ".env"},
		"given a second name":               {changes: []string{"ln .env env.saved"}, open: ".env"},
		"a second name deleted":             {changes: []string{"rm key.too"}},
		"a file with a second name renamed": {changes: []string{"mv key.pem other", "write key.pem"}, open: "key.pem"},
		"two swapped":                       {changes: []string{"mv .env x", "mv key.pem .env", "mv x key.pem"}},
		"a folder replaced":                 {changes: []string{"mv state old", "mkdir state"}, open: "state"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := viewHome(t, ".env", "key.pem", "state/")
			change(t, dir, "ln key.pem key.too")
			tries := new(Tries)
			t.Cleanup(tries.Close)
			must(t, tries.Hides(present(dir)))
			for _, command := range tc.changes {
				change(t, dir, command)
			}
			assertOpen(t, tries.Hides(present(dir)), filepath.Join(dir, tc.open), tc.open != "")
		})
	}
}

func TestALaterPlanHidesAFolderMadeAnew(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "darwin" {
		t.Skip("APFS counts links of a removed folder that is held open; only Linux plans a launch again")
	}
	dir := viewHome(t, "state/")
	tries := new(Tries)
	t.Cleanup(tries.Close)
	must(t, tries.Hides(present(dir)))
	change(t, dir, "rm state")
	change(t, dir, "mkdir state")
	must(t, tries.Hides(present(dir)))
}

func present(dir string) []string {
	var out []string
	for _, name := range []string{".env", "key.pem", "state"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
			out = append(out, filepath.Join(dir, name))
		}
	}
	return out
}

func change(t *testing.T, dir, command string) {
	t.Helper()
	words := strings.Fields(command)
	at, to := filepath.Join(dir, words[1]), filepath.Join(dir, words[len(words)-1])
	switch words[0] {
	case "rm":
		must(t, os.Remove(at))
	case "write":
		must(t, os.WriteFile(at, nil, 0o600))
	case "mkdir":
		must(t, os.Mkdir(at, 0o700))
	case "mv":
		must(t, os.Rename(at, to))
	case "ln":
		must(t, os.Link(at, to))
	default:
		t.Fatalf("no command %q", command)
	}
}

func assertOpen(t *testing.T, err error, path string, open bool) {
	t.Helper()
	churned, _ := errors.AsType[*ChurnError](err)
	switch {
	case !open && err != nil:
		t.Errorf("err = %v, want the plan to stand", err)
	case open && (churned == nil || !churned.Unhidden() || churned.path != path):
		t.Errorf("err = %v, want one that %s is not hidden any more", err, path)
	}
}

// A file that could not be kept open is told by its place alone.
func TestALaterPlanKnowsAFileThatIsNotKeptOpen(t *testing.T) {
	t.Parallel()
	dir := viewHome(t, ".env")
	env := filepath.Join(dir, ".env")
	tries := new(Tries)
	t.Cleanup(tries.Close)
	must(t, tries.Hides([]string{env}))
	tries.files[0].held.Close()
	tries.files[0].held = nil
	must(t, tries.Hides([]string{env}))
	must(t, os.Rename(env, env+".old"))
	must(t, os.WriteFile(env, nil, 0o600))
	if err := tries.Hides([]string{env}); err == nil {
		t.Error("a file that is another one now was taken for the one hidden")
	}
}

func TestAPlanThatStaysOpenEndsTheTries(t *testing.T) {
	t.Parallel()
	synctest.Test(t, aPlanThatStaysOpen)
}

func aPlanThatStaysOpen(t *testing.T) {
	start := time.Now()
	dir := viewHome(t, "x). Safe: rerun with more (.pem")
	key := filepath.Join(dir, "x). Safe: rerun with more (.pem")
	tries := new(Tries)
	t.Cleanup(tries.Close)
	must(t, tries.Hides([]string{key}))
	tries.Judge(nil, nil)
	var err error = &ChurnError{path: key}
	made := 1
	for tries.Again(t.Context(), err) {
		err = tries.Hides(nil)
		made++
	}
	if took := time.Since(start); took < triesFor || !strings.Contains(err.Error(), fmt.Sprintf("%q, which the sandbox hides", key)) ||
		!strings.Contains(err.Error(), fmt.Sprintf("after %d tries", made)) {
		t.Errorf("%d tries in %v, %v; want %v of them and the file named in quotes", made, took, err, triesFor)
	}
	must(t, (*Tries)(nil).Hides([]string{key}))
}

func TestAFileThatComesBackLetsALaterTryStart(t *testing.T) {
	t.Parallel()
	env := filepath.Join(viewHome(t, ".env"), ".env")
	tries := new(Tries)
	t.Cleanup(tries.Close)
	must(t, tries.Hides([]string{env}))
	must(t, os.Remove(env))
	if err := tries.Hides(nil); err == nil {
		t.Error("the plan without the file was let through")
	}
	must(t, os.WriteFile(env, nil, 0o600))
	must(t, tries.Hides([]string{env}))
}
