package fetchcore

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
)

// A host that lists changed files and sends no diff for them has failed: the
// change has content nobody has seen.
func TestEmptyDiffOfListedFiles(t *testing.T) {
	for _, tc := range []struct {
		name, files, diff, refusal, excluded string
	}{
		{name: "a file to review", files: `[{"path":"app.go"}]`, refusal: "app.go"},
		{name: "a blank diff", files: `[{"path":"app.go"}]`, diff: "\n", refusal: "app.go"},
		{name: "one of two excluded", files: `[{"path":"vendor/x/a.go"},{"path":"app.go"}]`, refusal: "app.go"},
		{name: "every file excluded", files: `[{"path":"vendor/x/a.go"}]`, excluded: "vendor/x/a.go"},
		{name: "no file", files: `[]`},
		{name: "a diff", files: `[{"path":"app.go"}]`, diff: keptSection},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fc := emptyDiffCtx(t, tc.files, tc.diff)
			err := filterHostDiff(fc)
			requireEmptyDiffRefusal(t, err, tc.refusal)
			if got := excludedNames(fc); got != tc.excluded {
				t.Errorf("excluded %q, want %q", got, tc.excluded)
			}
		})
	}
}

func emptyDiffCtx(t *testing.T, files, diff string) *fetchRunCtx {
	t.Helper()
	dir := physicalTempDir(t)
	for name, body := range map[string]string{"/PR.json": `{"files":` + files + `}`, "/full.diff": diff} {
		if err := os.WriteFile(dir+name, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	warnings := []string{}
	return &fetchRunCtx{dir: dir, runner: &session{warnings: &warnings}}
}

func requireEmptyDiffRefusal(t *testing.T, err error, file string) {
	t.Helper()
	if file == "" && err == nil {
		return
	}
	var ref *core.RefusalError
	if file == "" || !errors.As(err, &ref) || ref.Code != CodeFetchFailed || !strings.Contains(ref.Message, file) {
		t.Fatalf("got %v, want %s that names %q", err, CodeFetchFailed, file)
	}
}

func excludedNames(fc *fetchRunCtx) string {
	names := []string{}
	for _, e := range loadExcludedReceipt(fc.dir).Excluded {
		names = append(names, e.Path)
	}
	return strings.Join(names, ",")
}
