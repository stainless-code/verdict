package schemagen

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/pack"
	"github.com/stainless-code/verdict/internal/schemacheck"
)

func generatedSchema(t *testing.T, name string) any {
	t.Helper()
	files, err := Generate()
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	for _, file := range files {
		if file.Name != name {
			continue
		}
		schema, err := schemacheck.Decode(file.Data)
		if err != nil {
			t.Fatalf("decode generated %s: %v", name, err)
		}
		return schema
	}
	t.Fatalf("%s not generated", name)
	return nil
}

func TestIntegerFieldsTakeLiteralSpellingsOnly(t *testing.T) {
	t.Run("config index.files", func(t *testing.T) {
		assertSpelledInteger(t, generatedSchema(t, "config.schema.json"),
			`{"schema_version":"1","index":{"files":%s}}`,
			func(doc string) *core.RefusalError { _, ref := config.Parse([]byte(doc)); return ref })
	})
	t.Run("pack max_files", func(t *testing.T) {
		assertSpelledInteger(t, generatedSchema(t, "pack.schema.json"),
			`{"schema_version":"1","name":"acme/pack","version":"0.1.0","lenses":[{"id":"perf","max_files":%s}]}`,
			loadPackRefusal)
	})
}

func assertSpelledInteger(t *testing.T, schema any, format string, parse func(string) *core.RefusalError) {
	t.Helper()
	for _, tc := range []struct {
		spelling string
		accepted bool
	}{
		{spelling: "8", accepted: true},
		{spelling: "8.0"},
		{spelling: "1e1"},
	} {
		doc := fmt.Sprintf(format, tc.spelling)
		value, err := schemacheck.Decode([]byte(doc))
		if err != nil {
			t.Fatalf("candidate is not JSON: %v", err)
		}
		schemaAccepts := len(schemacheck.Validate(schema, schema, value)) == 0
		if schemaAccepts != tc.accepted {
			t.Errorf("schema accepts %s = %t; want %t", doc, schemaAccepts, tc.accepted)
		}
		parserAccepts := parse(doc) == nil
		if parserAccepts != tc.accepted {
			t.Errorf("parser accepts %s = %t; want %t", doc, parserAccepts, tc.accepted)
		}
	}
}

func loadPackRefusal(doc string) *core.RefusalError {
	dir, err := os.MkdirTemp("", "pack-int-")
	if err != nil {
		return &core.RefusalError{Code: "temp", Message: err.Error()}
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if err := os.MkdirAll(filepath.Join(dir, "lenses"), 0o755); err != nil {
		return &core.RefusalError{Code: "temp", Message: err.Error()}
	}
	if err := os.WriteFile(filepath.Join(dir, "pack.json"), []byte(doc), 0o644); err != nil {
		return &core.RefusalError{Code: "temp", Message: err.Error()}
	}
	if err := os.WriteFile(filepath.Join(dir, "lenses", "perf.md"), []byte("body\n"), 0o644); err != nil {
		return &core.RefusalError{Code: "temp", Message: err.Error()}
	}
	_, ref := pack.LoadDir(dir)
	return ref
}
