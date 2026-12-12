package readcommon

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/jq"
)

func TestCostFilesListsBundleAndChunks(t *testing.T) {
	dir := t.TempDir()
	writeCostFixture(t, dir, CostFile, `{"models":[]}`)
	writeCostFixture(t, dir, "chunks/manifest.json", `{"chunks":[{"name":"chunk-2"}]}`)
	writeCostFixture(t, dir, "chunks/chunk-1.cost.json", `{"models":[]}`)
	writeCostFixture(t, dir, "chunks/chunk-2.cost.json", `{"models":[]}`)
	writeCostFixture(t, dir, "chunks/notes.txt", "not a cost record")

	want := []string{
		filepath.Join(dir, CostFile),
		dir + "/chunks/chunk-1.cost.json",
		dir + "/chunks/chunk-2.cost.json",
	}
	got := CostFiles(dir)
	if len(got) != len(want) {
		t.Fatalf("CostFiles = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("CostFiles[%d] = %q, want %q (full: %v)", i, got[i], want[i], got)
		}
	}
}

func TestCostFilesWithoutChunks(t *testing.T) {
	for _, tt := range []struct {
		prepare func(t *testing.T, dir string)
		name    string
	}{
		{
			name:    "empty bundle",
			prepare: func(*testing.T, string) {},
		},
		{
			name: "bundle record only",
			prepare: func(t *testing.T, dir string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, CostFile), []byte(`{"models":[]}`), 0o644); err != nil {
					t.Fatalf("write %s: %v", CostFile, err)
				}
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			tt.prepare(t, dir)
			got := CostFiles(dir)
			if len(got) != 1 || got[0] != filepath.Join(dir, CostFile) {
				t.Fatalf("CostFiles = %v, want only the bundle record path", got)
			}
		})
	}
}

func writeCostFixture(t *testing.T, dir, name, body string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func objectElements(doc any) int {
	switch d := doc.(type) {
	case *jq.Obj:
		return 1
	case []any:
		n := 0
		for _, item := range d {
			if _, isObj := item.(*jq.Obj); isObj {
				n++
			}
		}
		return n
	}
	return 0
}

func TestCostRecordObjectsPinsTheRollupRule(t *testing.T) {
	cases := map[string]string{
		"record object":         `{"models":[{"input_tokens":1}]}`,
		"array of records":      `[{"models":[{"input_tokens":1}]},{"models":[{"input_tokens":2}]}]`,
		"empty array":           `[]`,
		"record without models": `{}`,
		"scalar document":       `5`,
		"string document":       `"text"`,
		"array with junk":       `[5,{"models":[{"input_tokens":1}]}]`,
		"array of arrays":       `[[1]]`,
		"null document":         `null`,
		"array of null":         `[null]`,
		"null then a record":    `[null,{"models":[{"input_tokens":1}]}]`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			classifyAndPrice(t, body)
		})
	}
}

func classifyAndPrice(t *testing.T, body string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, CostFile), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := jq.DecodeOrdered([]byte(body))
	if err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	recs, accepted := CostRecordObjects(doc)
	rollup := CostRollup(dir)
	unreadable := slices.Contains(rollup.Warns, warnCostUnreadable)
	if accepted == unreadable {
		t.Fatalf("classifier and rollup disagree on %s: accepted=%v recs=%d warns=%v", body, accepted, len(recs), rollup.Warns)
	}
	if accepted && len(recs) != objectElements(doc) {
		t.Fatalf("%s yields %d records for %d record objects", body, len(recs), objectElements(doc))
	}
}

func TestCostRollupKeepsChunkSpendWhenTopIsUnreadable(t *testing.T) {
	dir := t.TempDir()
	writeCostFixture(t, dir, CostFile, `{"models":{"a":1}}`)
	writeCostFixture(t, dir, "chunks/manifest.json", `{"chunks":[{"name":"c1"}]}`)
	writeCostFixture(t, dir, "chunks/c1.cost.json",
		`[{"models":[{"input_tokens":10,"output_tokens":5,"est_usd":0.02}]}]`)
	res := CostRollup(dir)
	text := fmt.Sprint(res.Cost)
	for _, want := range []string{"input_tokens:10", "output_tokens:5"} {
		if !strings.Contains(text, want) {
			t.Fatalf("cost = %s, want the chunk's %s", text, want)
		}
	}
	if n := countWarn(res.Warns, warnCostUnreadable); n != 1 {
		t.Fatalf("warns = %v, want %q exactly once", res.Warns, warnCostUnreadable)
	}
}

func countWarn(warns []string, want string) int {
	n := 0
	for _, w := range warns {
		if w == want {
			n++
		}
	}
	return n
}
