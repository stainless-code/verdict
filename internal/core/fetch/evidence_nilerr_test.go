package fetchcore

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func nilerrSession() *session {
	var warnings []string
	return &session{Human: nil, Diag: nil, warnings: &warnings}
}

func TestDiffHashesUnreadablePatchRefuses(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "full.diff"), 0o755); err != nil {
		t.Fatal(err)
	}
	raw, filtered, ref := diffHashes(dir, nil)
	if ref == nil {
		t.Fatalf("diffHashes = (%q, %q, nil), want a refusal", raw, filtered)
	}
	if ref.Code != CodeFetchFailed {
		t.Fatalf("refusal code = %q, want %q (%s)", ref.Code, CodeFetchFailed, ref.Message)
	}
	if raw != "" || filtered != "" {
		t.Fatalf("refusal carried hashes (%q, %q), want none", raw, filtered)
	}
}

func TestDiffHashesAbsentPatchReadsEmpty(t *testing.T) {
	raw, filtered, ref := diffHashes(t.TempDir(), nil)
	if ref != nil {
		t.Fatalf("diffHashes: %v (%s)", ref, ref.Message)
	}
	if raw != "" || filtered != "" {
		t.Fatalf("hashes = (%q, %q), want both empty", raw, filtered)
	}
}

func TestPromptDumpUnreadablePatchRefuses(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "full.diff"), 0o755); err != nil {
		t.Fatal(err)
	}
	runner := nilerrSession()
	ctx := &fetchRunCtx{runner: runner, dir: dir}
	var sb strings.Builder
	ref := dumpFullDiffFallback(ctx, &sb, "nonce")
	if ref == nil {
		t.Fatalf("dump wrote %q; want a refusal", sb.String())
	}
	if ref.Code != CodeFetchFailed {
		t.Fatalf("refusal code = %q, want %q (%s)", ref.Code, CodeFetchFailed, ref.Message)
	}
	if sb.Len() != 0 {
		t.Fatalf("refused dump wrote %q, want nothing fenced", sb.String())
	}
}

func TestPromptDumpAbsentPatchSkips(t *testing.T) {
	runner := nilerrSession()
	ctx := &fetchRunCtx{runner: runner, dir: t.TempDir()}
	var sb strings.Builder
	if ref := dumpFullDiffFallback(ctx, &sb, "nonce"); ref != nil {
		t.Fatalf("dump: %v (%s)", ref, ref.Message)
	}
	if sb.Len() != 0 {
		t.Fatalf("absent patch wrote %q, want nothing", sb.String())
	}
}
