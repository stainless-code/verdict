package fetchcore

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	skillfs "github.com/stainless-code/verdict"
)

var reviewPayloadPaths = []string{
	"prompts/handoff/role-method.md", "prompts/handoff/findings-contract.md",
	"prompts/handoff/capability-map.md",
}

func TestReviewProcedureFromEmbeddedPayload(t *testing.T) {
	dir := t.TempDir()
	plantProcedureDecoys(t, dir)
	t.Chdir(dir)

	var want strings.Builder
	for i, name := range reviewPayloadPaths {
		if i > 0 {
			want.WriteByte('\n')
		}
		raw, err := skillfs.Read(name)
		if err != nil {
			t.Fatalf("read embedded %s: %v", name, err)
		}
		want.Write(raw)
	}
	got, err := skillfs.ReviewProcedure()
	if err != nil {
		t.Fatalf("ReviewProcedure: %v", err)
	}
	if string(got) != want.String() {
		t.Fatalf("ReviewProcedure = %q, want the embedded assembly %q", got, want.String())
	}
}

func plantProcedureDecoys(t *testing.T, dir string) {
	t.Helper()
	paths := append([]string{"PROCEDURE.md", "prompts/system.md", "prompts/review.md", "prompts/diagrams.md"},
		reviewPayloadPaths...)
	for i, name := range paths {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		body := "disk decoy " + strings.Repeat(string(rune('a'+i)), 3) + "\n"
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
