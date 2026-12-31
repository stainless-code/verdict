package readcommon_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stainless-code/verdict/internal/readcommon"
)

func TestNothingReviewedNote(t *testing.T) {
	const (
		allExcluded = "nothing was reviewed: every changed file is excluded from review"
		empty       = "nothing was reviewed: the change is empty"
		receipt     = `{"excluded":[{"path":"vendor/x/a.go","rule_id":"default:generated"}]}`
		vendored    = "diff --git a/vendor/x/a.go b/vendor/x/a.go\n"
	)
	for _, tc := range []struct {
		files      map[string]string
		name, want string
	}{
		{name: "an empty change", files: map[string]string{"full.diff": ""}, want: empty},
		{name: "a pull request without files", files: map[string]string{"full.diff": "", "PR.json": `{"files":[]}`}, want: empty},
		{name: "only excluded files", files: map[string]string{
			"full.diff": "", "full.raw.diff": vendored, "excluded.json": receipt, "PR.json": `{"files":[{"path":"vendor/x/a.go"}]}`,
		}, want: allExcluded},
		{name: "a listed file that no diff came for", files: map[string]string{
			"full.diff": "", "full.raw.diff": vendored, "excluded.json": receipt,
			"PR.json": `{"files":[{"path":"vendor/x/a.go"},{"path":"app.go"}]}`,
		}},
		{name: "a bundle of an older version", files: map[string]string{
			"full.diff": "", "full.raw.diff": "", "PR.json": `{"files":[{"path":"app.go"}]}`,
		}},
		{name: "no list of files", files: map[string]string{"full.diff": "", "PR.json": `{}`}},
		{name: "a raw diff nothing accounts for", files: map[string]string{"full.diff": "", "full.raw.diff": vendored}, want: readcommon.NothingUntold},
		{name: "a receipt that cannot be read", files: map[string]string{"full.diff": "", "excluded.json": "{"}, want: readcommon.NothingUntold},
		{name: "an unread receipt beside a diff", files: map[string]string{"full.diff": vendored, "excluded.json": "{"}},
		{name: "a diff", files: map[string]string{"full.diff": vendored}},
		{name: "no diff", files: map[string]string{}},
		{name: "context", files: map[string]string{"full.diff": "", "context.txt": "a spec"}},
		{name: "evidence of an extension", files: map[string]string{"full.diff": "", "extension-evidence.json": "{}"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := readcommon.NothingReviewedNote(bundleOf(t, tc.files)); got != tc.want {
				t.Errorf("note %q, want %q", got, tc.want)
			}
		})
	}
}

func bundleOf(t *testing.T, files map[string]string) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir()) // excluded.json is not read through a link
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}
