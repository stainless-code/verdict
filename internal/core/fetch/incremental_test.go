package fetchcore

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	incrementalHead = "head111"
	incrementalBase = "base111"
)

func writeIncrementalPR(t *testing.T, dir, head string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "PR.json"), []byte(`{"provider":"gitlab","head_sha":"`+head+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestGitLabCompareDiff(t *testing.T) {
	t.Parallel()
	entries := []any{
		map[string]any{
			"old_path": "one.txt", "new_path": "one.txt",
			"diff": "@@ -1 +1 @@\n-a\n+b\n",
		},
		map[string]any{
			"old_path": "old.go", "new_path": "new.go", "renamed_file": true,
			"diff": "@@ -1,2 +1,2 @@\n top\n-gone\n+added\n",
		},
		map[string]any{
			"old_path": "/dev/null", "new_path": "fresh.txt", "new_file": true,
			"diff": "@@ -0,0 +1 @@\n+hello\n",
		},
		map[string]any{
			"old_path": "gone.txt", "new_path": "/dev/null", "deleted_file": true,
			"diff": "@@ -1 +0,0 @@\n-bye\n",
		},
	}
	want := "diff --git a/one.txt b/one.txt\n@@ -1 +1 @@\n-a\n+b\n\n" +
		"diff --git a/old.go b/new.go\n@@ -1,2 +1,2 @@\n top\n-gone\n+added\n\n" +
		"diff --git a/fresh.txt b/fresh.txt\n@@ -0,0 +1 @@\n+hello\n\n" +
		"diff --git a/gone.txt b/gone.txt\n@@ -1 +0,0 @@\n-bye\n"
	if got := gitlabCompareDiff(entries); got != want {
		t.Fatalf("compare diff:\n%q\nwant:\n%q", got, want)
	}
}

func TestGitLabIncrementalWritesCompare(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeIncrementalPR(t, dir, incrementalHead)
	payload := `{"diffs":[{"old_path":"notes.txt","new_path":"notes.txt",` +
		`"new_file":false,"renamed_file":false,"deleted_file":false,` +
		`"diff":"@@ -1,3 +1,3 @@\n top\n-old line\n+new line\n bottom\n"}]}`
	cmdr := &scriptCommander{t: t, out: map[string]scriptResult{
		"glab\x00api\x00projects/11/repository/compare?from=" + incrementalBase + "&to=" + incrementalHead: {stdout: payload},
	}}
	s, _ := newTestSession(cmdr)
	got, err := gitlabIncremental(context.Background(), s, dir, "11",
		&Flags{BaseSHA: incrementalBase, HasBase: true})
	if err != nil {
		t.Fatalf("gitlabIncremental: %v", err)
	}
	if got != incrementalBase {
		t.Errorf("incremental base = %q, want %q", got, incrementalBase)
	}
	assertOneCall(t, cmdr, 0, []string{
		"glab", "api",
		"projects/11/repository/compare?from=" + incrementalBase + "&to=" + incrementalHead,
	})
	want := "diff --git a/notes.txt b/notes.txt\n@@ -1,3 +1,3 @@\n top\n-old line\n+new line\n bottom\n"
	raw, rerr := os.ReadFile(filepath.Join(dir, "incremental.diff"))
	if rerr != nil {
		t.Fatal(rerr)
	}
	if string(raw) != want {
		t.Errorf("incremental.diff = %q, want %q", raw, want)
	}
	if sidecar := readOptional(filepath.Join(dir, ".compare.err")); sidecar != "" {
		t.Errorf(".compare.err = %q, want empty", sidecar)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "incremental.diff.note")); !os.IsNotExist(statErr) {
		t.Errorf("a successful compare wrote a note (err=%v)", statErr)
	}
}

func TestGitLabIncrementalFailWritesNote(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeIncrementalPR(t, dir, incrementalHead)
	cmdr := &scriptCommander{t: t, out: map[string]scriptResult{
		"glab\x00api\x00projects/11/repository/compare?from=" + incrementalBase + "&to=" + incrementalHead: {
			stderr: "glab: compare unavailable", fail: true,
		},
	}}
	s, _ := newTestSession(cmdr)
	got, err := gitlabIncremental(context.Background(), s, dir, "11",
		&Flags{BaseSHA: incrementalBase, HasBase: true})
	if err != nil {
		t.Fatalf("gitlabIncremental: %v", err)
	}
	if got != nullStr {
		t.Errorf("incremental base = %q, want null", got)
	}
	wantNote := "incrementalUnavailable: glab: compare unavailable\n"
	if note := readOptional(filepath.Join(dir, "incremental.diff.note")); note != wantNote {
		t.Errorf("note = %q, want %q", note, wantNote)
	}
	if sidecar := readOptional(filepath.Join(dir, ".compare.err")); sidecar != "glab: compare unavailable" {
		t.Errorf(".compare.err = %q, want glab's stderr", sidecar)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "incremental.diff")); !os.IsNotExist(statErr) {
		t.Errorf("a failed compare left incremental.diff (err=%v)", statErr)
	}
}

func TestGitLabIncrementalUnreadableWritesNote(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeIncrementalPR(t, dir, incrementalHead)
	cmdr := &scriptCommander{t: t, out: map[string]scriptResult{
		"glab\x00api\x00projects/11/repository/compare?from=" + incrementalBase + "&to=" + incrementalHead: {
			stdout: "not the compare document",
		},
	}}
	s, _ := newTestSession(cmdr)
	got, err := gitlabIncremental(context.Background(), s, dir, "11",
		&Flags{BaseSHA: incrementalBase, HasBase: true})
	if err != nil {
		t.Fatalf("gitlabIncremental: %v", err)
	}
	if got != nullStr {
		t.Errorf("incremental base = %q, want null", got)
	}
	wantNote := "incrementalUnavailable: GitLab compare payload unreadable\n"
	if note := readOptional(filepath.Join(dir, "incremental.diff.note")); note != wantNote {
		t.Errorf("note = %q, want %q", note, wantNote)
	}
}

func TestUnsupportedIncrementalNote(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "incremental.diff"), []byte("stale\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, _ := newTestSession(&scriptCommander{t: t})
	reason := "--base-sha/--since is not supported for provider gitcafe"
	if ref := writeIncrementalNote(s, dir, reason); ref != nil {
		t.Fatalf("writeIncrementalNote: %v", ref)
	}
	wantNote := "incrementalUnavailable: " + reason + "\n"
	if note := readOptional(filepath.Join(dir, "incremental.diff.note")); note != wantNote {
		t.Errorf("note = %q, want %q", note, wantNote)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "incremental.diff")); !os.IsNotExist(statErr) {
		t.Errorf("the note left a stale incremental.diff (err=%v)", statErr)
	}
}

func seedStaleDelta(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "incremental.diff"), []byte("stale delta\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "incremental.diff.note"), []byte("stale note\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func assertStaleCleared(t *testing.T, dir string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(dir, "incremental.diff")); !os.IsNotExist(err) {
		t.Errorf("non-delta fetch left incremental.diff (err=%v)", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "incremental.diff.note")); !os.IsNotExist(err) {
		t.Errorf("non-delta fetch left incremental.diff.note (err=%v)", err)
	}
}

func TestGitHubNonDeltaClearsStaleIncremental(t *testing.T) {
	t.Parallel()
	dir := seedStaleDelta(t)
	s, _ := newTestSession(&scriptCommander{t: t})
	got, err := githubIncremental(context.Background(), s, dir, "acme/app", &Flags{HasBase: false})
	if err != nil {
		t.Fatalf("githubIncremental: %v", err)
	}
	if got != nullStr {
		t.Errorf("incremental base = %q, want null", got)
	}
	assertStaleCleared(t, dir)
}

func TestGitLabNonDeltaClearsStaleIncremental(t *testing.T) {
	t.Parallel()
	dir := seedStaleDelta(t)
	s, _ := newTestSession(&scriptCommander{t: t})
	got, err := gitlabIncremental(context.Background(), s, dir, "11", &Flags{HasBase: false, BaseSHA: ""})
	if err != nil {
		t.Fatalf("gitlabIncremental: %v", err)
	}
	if got != nullStr {
		t.Errorf("incremental base = %q, want null", got)
	}
	assertStaleCleared(t, dir)
}

func TestProviderNoteNonDeltaClearsStaleIncremental(t *testing.T) {
	t.Parallel()
	dir := seedStaleDelta(t)
	s, _ := newTestSession(&scriptCommander{t: t})
	if ref := providerIncrementalNote(s, dir, &Flags{HasBase: false, Provider: "forgejo"}, false); ref != nil {
		t.Fatalf("providerIncrementalNote: %v", ref)
	}
	assertStaleCleared(t, dir)
}

func seedUnremovableDelta(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "incremental.diff")
	if err := os.MkdirAll(path, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "keep"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestClearStaleIncrementalRefuses(t *testing.T) {
	t.Parallel()
	dir := seedUnremovableDelta(t)
	ref := clearStaleIncremental(dir)
	if ref == nil {
		t.Fatal("clearStaleIncremental = nil, want a fetch-failed refusal")
	}
	if ref.Code != CodeFetchFailed {
		t.Errorf("code = %q, want %q", ref.Code, CodeFetchFailed)
	}
	want := "could not clear " + dir + "/incremental.diff"
	if !strings.Contains(ref.Message, want) {
		t.Errorf("message = %q, want it to name %q", ref.Message, want)
	}
	s, _ := newTestSession(&scriptCommander{t: t})
	if _, err := githubIncremental(context.Background(), s, dir, "acme/app", &Flags{HasBase: false}); err == nil {
		t.Fatal("githubIncremental = nil, want the clear refusal propagated")
	}
}
