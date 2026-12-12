package archtest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/promptkeys"
)

func TestPromptNamesReviewKeys(t *testing.T) {
	t.Parallel()
	prompt := string(readProcedureFile(t, "prompts/review.md"))
	for _, row := range promptkeys.Review {
		if !strings.Contains(prompt, row.Text) {
			t.Errorf("prompts/review.md never writes %s for key %q", row.Text, row.Key)
		}
		if !schemaHas(t, row.Path...) {
			t.Errorf("review.schema.json has no property %q at %s", row.Key, strings.Join(row.Path, "."))
		}
	}
}

func TestPromptRigorValuesMatchSchema(t *testing.T) {
	t.Parallel()
	want := promptkeys.RigorValues
	published := "`" + strings.Join(want, "|") + "`"
	if prompt := string(readProcedureFile(t, "prompts/review.md")); !strings.Contains(prompt, published) {
		t.Errorf("prompts/review.md does not publish the rigor values as %s", published)
	}
	enum, ok := schemaBranch(t, "$defs", "finding", "properties", "rigor")["enum"].([]any)
	if !ok {
		t.Fatal("review.schema.json rigor enum is not an array")
	}
	var got []string
	for _, v := range enum {
		if s, ok := v.(string); ok {
			got = append(got, s)
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("review.schema.json rigor enum = %v; want %v", got, want)
	}
}

func readProcedureFile(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(moduleRoot(t), "procedure", filepath.FromSlash(name)))
	if err != nil {
		t.Fatalf("read procedure/%s: %v", name, err)
	}
	return raw
}

func readSchemaFile(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(moduleRoot(t), "schemas", filepath.FromSlash(name)))
	if err != nil {
		t.Fatalf("read schemas/%s: %v", name, err)
	}
	return raw
}

func schemaBranch(t *testing.T, path ...string) map[string]any {
	t.Helper()
	var doc any
	if err := json.Unmarshal(readSchemaFile(t, "review.schema.json"), &doc); err != nil {
		t.Fatalf("decode review.schema.json: %v", err)
	}
	node, ok := doc.(map[string]any)
	for _, step := range path {
		if !ok {
			t.Fatalf("review.schema.json has no object at %s", strings.Join(path, "."))
		}
		node, ok = node[step].(map[string]any)
	}
	if !ok {
		t.Fatalf("review.schema.json has no object at %s", strings.Join(path, "."))
	}
	return node
}

func schemaHas(t *testing.T, path ...string) bool {
	t.Helper()
	var doc any
	if err := json.Unmarshal(readSchemaFile(t, "review.schema.json"), &doc); err != nil {
		t.Fatalf("decode review.schema.json: %v", err)
	}
	node := doc
	for _, step := range path {
		obj, ok := node.(map[string]any)
		if !ok {
			return false
		}
		if node, ok = obj[step]; !ok {
			return false
		}
	}
	return true
}
