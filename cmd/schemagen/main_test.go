package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/schemagen"
)

func TestCheckRefusesAStaleBaseline(t *testing.T) {
	root := freshTree(t)
	t.Chdir(root)
	assertRun(t, nil, 0, "")
	dropReceiptBinding(t, filepath.Join(root, baselineDir, "envelope.schema.json"))
	assertRun(t, nil, 1, "schemagen: internal/schemagen/testdata/baseline is stale; "+
		"run `make schemas-baseline` from the repo root")
}

func TestCheckNamesTheTargetForTheRequestedDirectory(t *testing.T) {
	root := freshTree(t)
	t.Chdir(root)
	dropReceiptBinding(t, filepath.Join(root, baselineDir, "envelope.schema.json"))
	assertRun(t, []string{"-dir", baselineDir}, 1,
		"schemagen: internal/schemagen/testdata/baseline is stale; "+
			"run `make schemas-baseline` from the repo root")

	scratch := "scratch-schemas"
	files, err := schemagen.Generate()
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if err := writeAll(scratch, files); err != nil {
		t.Fatalf("write %s: %v", scratch, err)
	}
	dropReceiptBinding(t, filepath.Join(scratch, "envelope.schema.json"))
	assertRun(t, []string{"-dir", scratch}, 1,
		"schemagen: scratch-schemas is stale; "+
			"run `go run ./cmd/schemagen -write -dir scratch-schemas`")
}

func TestCheckAcceptsTheCommittedSchemas(t *testing.T) {
	assertRun(t, nil, 0, "")
}

func freshTree(t *testing.T) string {
	t.Helper()
	files, err := schemagen.Generate()
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/stale\n"), 0o644); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}
	for _, rel := range []string{shippedDir, baselineDir} {
		if err := writeAll(filepath.Join(root, rel), files); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}
	return root
}

func dropReceiptBinding(t *testing.T, path string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read baseline: %v", err)
	}
	binding := []byte("        \"receipt\": { \"$ref\": \"#/$defs/provenanceReceipt\" },\n")
	if !bytes.Contains(raw, binding) {
		t.Fatalf("baseline envelope carries no provenanceReceipt binding:\n%s", raw)
	}
	if err := os.WriteFile(path, bytes.Replace(raw, binding, nil, 1), 0o644); err != nil {
		t.Fatalf("rewrite baseline: %v", err)
	}
}

func assertRun(t *testing.T, args []string, wantCode int, wantStderr string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(args, &stdout, &stderr)
	if code != wantCode {
		t.Errorf("exit = %d; want %d (stdout %q, stderr %q)", code, wantCode, stdout.String(), stderr.String())
	}
	if got := strings.TrimSpace(stderr.String()); got != wantStderr {
		t.Errorf("stderr = %q; want %q", got, wantStderr)
	}
}
