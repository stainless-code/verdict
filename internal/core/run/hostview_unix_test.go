//go:build darwin || linux

package run

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/testenv"
)

// lateCredentials are the credential files a host process writes during a
// review: in directories absent at launch, beside entries of one that is
// there, over a file and a directory the launch already hid.
var lateCredentials = []string{
	".ssh/id_new", ".aws/credentials", ".config/gcloud/credentials.db", ".netrc",
	".cargo/credentials.toml", ".local/share/opencode/opencode.db", ".git-credentials", ".gnupg/private-key",
}

// lateScript waits for the host to open the FIFO and close it, then reports
// what it can read of each credential path in CREDENTIALS.
const lateScript = "#!/bin/sh\n" +
	"/bin/cat \"$HOME/.pi/go.fifo\" >/dev/null\n" +
	"for f in $CREDENTIALS; do\n" +
	"  case \"$(/bin/cat \"$HOME/$f\" 2>/dev/null)\" in\n" +
	"    *LEAKED*) echo \"$f=readable\" ;;\n" +
	"    *) echo \"$f=hidden\" ;;\n" +
	"  esac\n" +
	"done\n" +
	"case \"$(/bin/cat \"$HOME/projects/notes\")\" in kept) echo ordinary=readable ;; esac\n" +
	"printf '%s' '" + reviewDoc + "' > .verdict/state/42/review.json\n"

// TestReviewSandboxHidesACredentialCreatedDuringTheReview proves, under the
// real mechanism, that a credential a host process creates or replaces while a
// review runs is unreadable to it, that the rest of HOME still reads, and that
// verdict made nothing in HOME to get there.
func TestReviewSandboxHidesACredentialCreatedDuringTheReview(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	home := visibleTempDir(t)
	writeUnder(t, home, "projects/notes", "kept")
	writeUnder(t, home, ".config/app/settings", "kept")
	writeUnder(t, home, ".cargo/config.toml", "kept")
	writeUnder(t, home, ".git-credentials", "at-launch")
	writeUnder(t, home, ".gnupg/old-key", "at-launch")
	log := duringReview(t, home, lateScript, func() { writeLate(t, home) },
		"CREDENTIALS="+strings.Join(lateCredentials, " "))
	assertAllHidden(t, log)
	if !strings.Contains(log, "ordinary=readable\n") {
		t.Errorf("an ordinary file of HOME stopped reading:\n%s", log)
	}
}

// writeLate writes every late credential into home, as a host tool would while
// a review runs.
func writeLate(t *testing.T, home string) {
	t.Helper()
	// Written as a credential helper writes: a new file renamed over.
	writeUnder(t, home, ".git-credentials.lock", "LEAKED")
	rename(t, filepath.Join(home, ".git-credentials.lock"), filepath.Join(home, ".git-credentials"))
	rename(t, filepath.Join(home, ".gnupg"), filepath.Join(home, ".gnupg.old"))
	for _, rel := range lateCredentials {
		if rel != ".git-credentials" {
			writeUnder(t, home, rel, "LEAKED")
		}
	}
}

// assertAllHidden fails unless the log reports every late credential hidden.
func assertAllHidden(t *testing.T, log string) {
	t.Helper()
	for _, rel := range lateCredentials {
		if !strings.Contains(log, rel+"=hidden\n") {
			t.Errorf("%s, written during the review, was readable or never tried:\n%s", rel, log)
		}
	}
}

// duringReview launches pi over script, runs write once the script waits on
// its FIFO, releases it, and returns the launch's log.
func duringReview(t *testing.T, home, script string, write func(), env ...string) string {
	t.Helper()
	fifo := filepath.Join(home, ".pi", "go.fifo")
	makeFIFO(t, fifo)
	done := make(chan string, 1)
	go func() {
		_, ref, log := sandboxedRunAs(t, "pi", confinedRoot(t), home, script, "1", env...)
		if ref != nil {
			log += "\nrefused: " + ref.Message
		}
		done <- log
	}()
	w := openFIFOWriter(t, fifo, done)
	// Closed on a failed write too; the close below is what releases the script.
	defer func() { _ = w.Close() }()
	write()
	_ = w.Close()
	var log string
	testenv.Until(t, func() bool {
		select {
		case log = <-done:
			return true
		default:
			return false
		}
	})
	return log
}

// rename moves from over to.
func rename(t *testing.T, from, to string) {
	t.Helper()
	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}
}

// TestReviewSandboxMakesNoCredentialDirectory proves a sandboxed review leaves
// HOME without the credential directories it found absent.
func TestReviewSandboxMakesNoCredentialDirectory(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	home := visibleTempDir(t)
	_, ref, log := sandboxedRunAs(t, "claude", confinedRoot(t), home,
		"#!/bin/sh\nprintf '%s' '"+reviewDoc+"' > .verdict/state/42/review.json\n", "1")
	if ref != nil {
		t.Fatalf("review refused: %v\n%s", ref, log)
	}
	for _, rel := range []string{".ssh", ".aws", ".config/gcloud", ".local/share/opencode"} {
		if _, err := os.Lstat(filepath.Join(home, filepath.FromSlash(rel))); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("~/%s exists or cannot be checked (%v), want nothing made there", rel, err)
		}
	}
}
