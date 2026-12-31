//go:build unix

package run

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	excludedLock = `{"excluded":[{"path":"go.sum","rule_id":"default:generated","pattern":"go.sum","reason":"default","bytes":9}]}`
	excludedKey  = `{"excluded":[{"path":"deploy/.env","rule_id":"default:secret","pattern":".env","reason":"secret-builtin","bytes":9}]}`
	unseenFile   = `{"head_sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","untracked":{"total":1,"paths":["new.go"]}}`
)

// A review of nothing costs as much as a small one, so no agent starts.
func TestRunStopsBeforeTheAgentWhenNothingIsThereToReview(t *testing.T) {
	for name, tc := range map[string]struct {
		files map[string]string
		want  []string
	}{
		"nothing changed": {nil, []string{"the diff of this review is empty", "try: ", "--staged", "--range"}},
		"only files git does not know": {
			map[string]string{"source.json": unseenFile},
			[]string{"the diff of this review is empty", "1 untracked file was not reviewed: new.go", "git add"},
		},
		"only an excluded file": {
			map[string]string{"excluded.json": excludedLock},
			[]string{"every changed file is excluded from review: go.sum (default:generated)", "--ignore '!go.sum'"},
		},
		"only a secret file": {
			map[string]string{"excluded.json": excludedKey},
			[]string{"every changed file is excluded from review: deploy/.env (default:secret)", "A file that can hold a secret is never reviewed"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			assertDiag(t, refusedAsEmpty(t, tc.files), tc.want...)
		})
	}
}

// refusedAsEmpty runs a review of an empty diff and returns what it printed.
func refusedAsEmpty(t *testing.T, files map[string]string) string {
	t.Helper()
	f := newFixture(t)
	argv := f.plant(t, "review")
	f.empty(t, files)
	code, out, diag := runVerb(t, f, "--agent", "claude", "--json")
	if code != 1 || !strings.Contains(out, "nothing-to-review") {
		t.Errorf("exit = %d, want 1 with nothing-to-review:\n%s", code, out+diag)
	}
	if _, err := os.Stat(argv); err == nil {
		t.Error("the agent was started")
	}
	return out + diag
}

// --print starts nothing, and a pull request is judged where it is fetched.
func TestRunGoesOnWhereNothingIsSpentOrItIsNoLocalReview(t *testing.T) {
	f := newFixture(t)
	f.plant(t, "review")
	f.empty(t, nil)
	if code, _, diag := runVerb(t, f, "--agent", "claude", "--print"); code != 0 {
		t.Errorf("--print: exit = %d, want 0:\n%s", code, diag)
	}
	pull := filepath.Join(f.root, ".verdict", "state", "7")
	if err := os.Rename(f.dir, pull); err != nil {
		t.Fatal(err)
	}
	f.slug, f.dir = "7", pull
	if _, _, diag := runVerb(t, f, "--agent", "claude"); strings.Contains(diag, "nothing-to-review") {
		t.Errorf("a pull request was refused as empty:\n%s", diag)
	}
}

func (f *fixture) empty(t *testing.T, files map[string]string) {
	t.Helper()
	writeFile(t, filepath.Join(f.dir, "full.diff"), "")
	for name, body := range files {
		writeFile(t, filepath.Join(f.dir, name), body)
	}
}

func assertDiag(t *testing.T, diag string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(diag, want) {
			t.Errorf("the message lacks %q:\n%s", want, diag)
		}
	}
}
