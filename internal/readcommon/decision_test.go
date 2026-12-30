package readcommon

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/reviewstate"
)

func closedEntry(status string, history ...any) *jq.Obj {
	return jq.NewObj("status", status, "history", history)
}

func TestDecisionExplainsWhoClosedAFinding(t *testing.T) {
	t.Parallel()
	person := jq.NewObj("at", "T1", "event", "triaged", "actor", "human", "note", "checked by hand", "state", "abc", "file", "f1")
	receipt := jq.NewObj("at", "T2", "event", "addressed", "actor", "revalidator", "note", "go test ./x")
	agent := jq.NewObj("at", "T3", "event", "triaged", "actor", "agent", "note", "intended")
	again := jq.NewObj("at", "T4", "event", "reported-again", "actor", "script")
	mcp := jq.NewObj("at", "T6", "event", "triaged", "actor", "mcp", "note", "fine")
	reopened := jq.NewObj("at", "T5", "event", "reopened", "actor", "script")
	for _, tc := range []struct {
		entry                *jq.Obj
		name, explain, again string
	}{
		{name: "a person", entry: closedEntry("addressed", person), explain: "closed as addressed by a person, T1: checked by hand"},
		{name: "a call through MCP", entry: closedEntry("wont-fix", mcp), explain: "closed as wont-fix by a call through MCP, T6: fine"},
		{name: "a receipt", entry: closedEntry("addressed", receipt), explain: "closed as addressed by a verify receipt, T2: go test ./x"},
		{name: "the agent", entry: closedEntry("wont-fix", agent), explain: "closed as wont-fix by the reviewing agent, T3: intended"},
		{
			name: "reported again since", entry: closedEntry("addressed", person, again),
			explain: "closed as addressed by a person, T1: checked by hand", again: "T4",
		},
		{
			name: "closed anew after a repeat", entry: closedEntry("addressed", person, again, reopened, receipt),
			explain: "closed as addressed by a verify receipt, T2: go test ./x",
		},
		{name: "open again", entry: closedEntry("open", person, reopened)},
		{name: "no history", entry: closedEntry("addressed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			checkDecision(t, tc.entry, tc.explain, tc.again)
		})
	}
}

func TestOpenedSinceNamesWhoOpenedAFinding(t *testing.T) {
	t.Parallel()
	person := jq.NewObj("at", "T1", "event", "triaged", "actor", "human")
	receipt := jq.NewObj("at", "T2", "event", "addressed")
	raised := jq.NewObj("at", "T3", "event", "reopened", KeyRaisedTo, "critical")
	changed := jq.NewObj("at", "T4", "event", "reopened")
	for _, tc := range []struct {
		entry      *jq.Obj
		name, want string
	}{
		{name: "never closed", entry: closedEntry("open")},
		{name: "a person opened it", entry: closedEntry("open", receipt, person), want: "T1"},
		{name: "a higher severity did", entry: closedEntry("open", person, raised), want: "T3"},
		{name: "the code changed", entry: closedEntry("open", person, changed)},
		{name: "the code changed after a higher severity was settled", entry: closedEntry("open", raised, receipt, changed)},
		{name: "closed", entry: closedEntry("addressed", raised, person)},
	} {
		if got := OpenedSince(tc.entry); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestLoweredNamesTheHighestSeverityTaken(t *testing.T) {
	t.Parallel()
	lower := func(at, note string) *jq.Obj { return jq.NewObj("at", at, "event", "validation", "note", note) }
	first, second := lower("T1", "critical → important: r1"), lower("T2", "important → informational: r2")
	floor := lower("T3", "evidence said below critical floor walked; downgraded to important")
	for _, tc := range []struct {
		name, severity, from, at string
		history                  []any
	}{
		{name: "nothing", severity: "important"},
		{name: "once", severity: "important", history: []any{first}, from: "critical", at: "T1"},
		{name: "twice", severity: "informational", history: []any{first, second}, from: "critical", at: "T1"},
		{name: "the floor", severity: "important", history: []any{floor}, from: "critical", at: "T3"},
		{name: "as high again", severity: "critical", history: []any{first, floor}},
	} {
		entry := closedEntry("open", tc.history...)
		entry.Set("severity", tc.severity)
		if got, ok := LoweredOf(entry); got.From != tc.from || got.At != tc.at || ok != (tc.from != "") {
			t.Errorf("%s: got %+v %v, want from %q at %q", tc.name, got, ok, tc.from, tc.at)
		}
	}
}

func checkDecision(t *testing.T, entry *jq.Obj, explain, again string) {
	t.Helper()
	decision, closed := DecisionOf(entry)
	if closed != (explain != "") {
		t.Fatalf("closed = %v", closed)
	}
	if closed && (decision.Explain() != explain || decision.ReportedAgain != again) {
		t.Errorf("got %q again %q, want %q again %q", decision.Explain(), decision.ReportedAgain, explain, again)
	}
}

// FileVersion has to be the same for the same file, however the review came to
// it, and another one as soon as the file is another.
func TestFileVersionNamesTheFileNotTheReview(t *testing.T) {
	t.Parallel()
	repo := testRepo(t.TempDir())
	repo.git(t, "init", "-q", "-b", "main")
	writeStore(t, string(repo), "a.go", "one\n")
	writeStore(t, string(repo), "b.go", "one\n")
	first := repo.commit(t)
	writeStore(t, string(repo), "b.go", "two\n")
	second := repo.commit(t)
	writeStore(t, string(repo), "a.go", "two\n")
	third := repo.commit(t)
	repo.git(t, "rm", "-q", "a.go")
	fourth := repo.commit(t)

	at := repo.version(t, first, "")
	if !strings.HasPrefix(at, "100644 ") {
		t.Fatalf("version = %q, want a mode and a blob id", at)
	}
	for _, tc := range []struct {
		name, head, base string
		same             bool
	}{
		{name: "another file changed", head: second, same: true},
		{name: "as the base has it", base: second, same: true},
		{name: "the base changed it", base: third},
		{name: "deleted", head: fourth},
	} {
		if got := repo.version(t, tc.head, tc.base); (got == at) != tc.same || got == "" {
			t.Errorf("%s: version = %q, first %q, want the same = %v", tc.name, got, at, tc.same)
		}
	}
	if got := repo.version(t, fourth, ""); got != reviewstate.NoFile {
		t.Errorf("a deleted file reads as %q", got)
	}
}

type testRepo string

func (r testRepo) git(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
	cmd.Dir = string(r)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (r testRepo) commit(t *testing.T) string {
	t.Helper()
	r.git(t, "add", "-A")
	r.git(t, "commit", "-qm", "c", "--allow-empty")
	return r.git(t, "rev-parse", "HEAD")
}

// version is that of a.go in a review of head, or of work on top of base.
func (r testRepo) version(t *testing.T, head, base string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "local-work")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeStore(t, dir, "source.json", `{"head_sha":"`+head+`","base_sha":"`+base+`"}`)
	return FileVersion(t.Context(), nil, string(r), dir, "a.go")
}

// Without the commits only the diff is there. What it does not show may change
// with the base, so another base is another version.
func TestFileVersionWithoutTheCommits(t *testing.T) {
	t.Parallel()
	const (
		a = "diff --git a/a.go b/a.go\nindex 1..2 100644\n@@ -1 +1 @@\n-x\n+y\n"
		b = "diff --git a/b.go b/b.go\n@@ -1 +1 @@\n-x\n+y\n"
	)
	version := func(diff, base string) string {
		dir := t.TempDir()
		writeStore(t, dir, "full.diff", diff)
		writeStore(t, dir, "source.json", `{"base_sha":"`+base+`"}`)
		return FileVersion(t.Context(), nil, t.TempDir(), dir, "a.go")
	}
	shown := version(a+b, "b1")
	if shown == "" || version(b+a, "b1") != shown || version(a, "b2") != shown {
		t.Error("another file's section changes the version of a.go")
	}
	if version(strings.Replace(a, "1..2", "1..3", 1), "b1") == shown {
		t.Error("another content id reads as the same file")
	}
	if version(b, "b1") == version(b, "b2") || version(b, "b1") == "" {
		t.Error("a file outside the diff reads the same on another base")
	}
}
