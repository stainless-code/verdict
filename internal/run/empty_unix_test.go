//go:build unix

package run

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	excludedLock = `{"excluded":[{"path":"go.sum","rule_id":"default:generated","pattern":"go.sum","reason":"default","bytes":9}]}`
	excludedKey  = `{"excluded":[{"path":"deploy/.env","rule_id":"default:secret","pattern":".env","reason":"secret-builtin","bytes":9}]}`
	unseenFile   = `{"head_sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","untracked":{"total":1,"paths":["new.go"]}}`
	rawLock      = "diff --git a/go.sum b/go.sum\n"
)

// A review of nothing costs as much as a small one, so no agent starts. What
// is written instead must not pass for a change that was read.
func TestRunWritesTheReviewOfNothingItself(t *testing.T) {
	for name, tc := range map[string]struct {
		files   map[string]string
		summary string
		slug    string
		warns   []string
	}{
		"nothing changed": {summary: "Nothing was reviewed: the change is empty.", warns: []string{"the diff is empty"}},
		"a pull request":  {slug: "7", summary: "Nothing was reviewed: the change is empty.", warns: []string{"the diff is empty"}},
		"only files git does not know": {
			files: map[string]string{"source.json": unseenFile}, summary: "Nothing was reviewed: the change is empty.",
			warns: []string{"1 untracked file was not reviewed: new.go", "git add"},
		},
		"only an excluded file": {
			files:   map[string]string{"excluded.json": excludedLock, "full.raw.diff": rawLock},
			summary: "Nothing was reviewed: every changed file is excluded from review: `go.sum` (default:generated).",
			warns:   []string{"go.sum (default:generated)", "--ignore '!go.sum'"},
		},
		"only a secret file": {
			files:   map[string]string{"excluded.json": excludedKey, "full.raw.diff": rawLock},
			summary: "Nothing was reviewed: every changed file is excluded from review: `deploy/.env` (default:secret).",
			warns:   []string{"A file that can hold a secret is never reviewed"},
		},
		"a finding that was settled": {
			files:   map[string]string{"findings.json": `[{"sig":"a","status":"addressed"}]`},
			summary: "Nothing was reviewed: the change is empty.",
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir, diag := reviewedAsNothing(t, tc.slug, tc.files)
			assertDiag(t, diag, append(tc.warns, "nothing was reviewed: ")...)
			if got := summaryOf(t, dir); got != tc.summary {
				t.Errorf("summary = %q, want %q", got, tc.summary)
			}
		})
	}
}

// reviewedAsNothing runs the review of an empty change that an agent had a
// launch record in, and holds that none was started or is named any longer.
func reviewedAsNothing(t *testing.T, slug string, files map[string]string) (dir, diag string) {
	t.Helper()
	f := newFixture(t)
	argv := f.plant(t, "review")
	f.empty(t, slug, files)
	launcher := filepath.Join(f.dir, "launcher.json")
	writeFile(t, launcher, `{"agent":"claude"}`)
	code, out, diag := runVerb(t, f, "--agent", "claude")
	if code != 0 {
		t.Fatalf("exit = %d, want 0:\n%s%s", code, out, diag)
	}
	for _, path := range []string{argv, launcher} {
		if _, err := os.Stat(path); err == nil {
			t.Errorf("%s is there: an agent was started, or is named as the author", path)
		}
	}
	return f.dir, diag
}

// TestRunStartsTheAgentWhereSomethingIsLeft leaves the diff empty, and one
// thing beside it that only an agent can judge, or that verdict cannot explain.
func TestRunStartsTheAgentWhereSomethingIsLeft(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"a line to read":                   {"full.diff": fixtureDiff},
		"a spec or context":                {"context.txt": "the issue"},
		"evidence of an extension":         {"extension-evidence.json": "{}"},
		"a finding that is open":           {"findings.json": `[{"sig":"a","status":"open"}]`},
		"a finding without a status":       {"findings.json": `[{"sig":"a"}]`},
		"findings that cannot be read":     {"findings.json": `[{"sig":`},
		"a raw diff nobody accounts for":   {"full.raw.diff": rawLock},
		"a raw diff and a damaged receipt": {"full.raw.diff": rawLock, "excluded.json": `{"excluded":`},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			argv := f.plant(t, "review")
			f.empty(t, "", files)
			_, out, diag := runVerb(t, f, "--agent", "claude")
			if _, err := os.Stat(argv); err != nil || strings.Contains(diag, "nothing was reviewed") {
				t.Errorf("no agent was started:\n%s%s", out, diag)
			}
		})
	}
}

func TestPrintRendersTheCommandForAnEmptyChange(t *testing.T) {
	f := newFixture(t)
	f.plant(t, "review")
	f.empty(t, "", nil)
	if code, out, diag := runVerb(t, f, "--agent", "claude", "--print"); code != 0 || !strings.Contains(out, "review.json") {
		t.Errorf("exit = %d, want 0 and the command:\n%s%s", code, out, diag)
	}
}

// empty makes the bundle one of an empty change, named slug when it is given,
// with files beside it.
func (f *fixture) empty(t *testing.T, slug string, files map[string]string) {
	t.Helper()
	if slug != "" {
		moved := filepath.Join(filepath.Dir(f.dir), slug)
		if err := os.Rename(f.dir, moved); err != nil {
			t.Fatal(err)
		}
		f.slug, f.dir = slug, moved
	}
	writeFile(t, filepath.Join(f.dir, "full.diff"), "")
	for name, body := range files {
		writeFile(t, filepath.Join(f.dir, name), body)
	}
}

func summaryOf(t *testing.T, dir string) string {
	t.Helper()
	var review struct {
		Summary  string `json:"summary"`
		Findings []any  `json:"findings"`
	}
	if err := json.Unmarshal(readFile(t, filepath.Join(dir, "review.json")), &review); err != nil {
		t.Fatal(err)
	}
	if review.Findings == nil || len(review.Findings) != 0 {
		t.Errorf("findings = %v, want an empty list", review.Findings)
	}
	return review.Summary
}

func assertDiag(t *testing.T, diag string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(diag, want) {
			t.Errorf("the message lacks %q:\n%s", want, diag)
		}
	}
}
