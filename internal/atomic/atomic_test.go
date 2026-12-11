package atomic_test

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/atomic"
)

func TestWriteFileRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "store.json")
	data := []byte("{\n  \"schema_version\": \"1\"\n}\n")
	if err := atomic.WriteFile(path, data); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw, data) {
		t.Errorf("round trip = %q; want %q", raw, data)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	checkStoreMode(t, fi)
	leftovers, err := filepath.Glob(filepath.Join(dir, ".tmp-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(leftovers) != 0 {
		t.Errorf("temp leftovers = %v; want none", leftovers)
	}
}

func TestWriteErrSidecar(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".post.err")
	data := []byte("HTTP 401: bad credentials\n")
	if err := atomic.WriteErrSidecar(path, data); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw, data) {
		t.Errorf("round trip = %q; want %q", raw, data)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	checkSidecarMode(t, fi)
	leftovers, err := filepath.Glob(filepath.Join(dir, ".tmp-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(leftovers) != 0 {
		t.Errorf("temp leftovers = %v; want none", leftovers)
	}
}

func TestWriteFileOverwrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "findings.json")
	if err := atomic.WriteFile(path, []byte("old\n")); err != nil {
		t.Fatal(err)
	}
	if err := atomic.WriteFile(path, []byte("new content here\n")); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "new content here\n" {
		t.Errorf("overwrite = %q; want new content", raw)
	}
}

func TestWriteFileFailureKeepsOriginal(t *testing.T) {
	path := seedWriteFailure(t)
	if err := atomic.WriteFile(path, []byte("replacement\n")); err == nil {
		t.Fatal("want a failed write, got nil")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "original\n" {
		t.Errorf("after failed write = %q; want original bytes intact", raw)
	}
}

func TestWriteFileMissingDir(t *testing.T) {
	path := filepath.Join(t.TempDir(), "no-such-dir", "store.json")
	if err := atomic.WriteFile(path, []byte("x\n")); err == nil {
		t.Fatal("want error for a missing parent dir, got nil")
	}
}

func TestWriteFileNoTempOnFailure(t *testing.T) {
	dir := t.TempDir()
	if err := atomic.WriteFile(filepath.Join(dir, "no-such-dir", "f"), []byte("x\n")); err == nil {
		t.Fatal("want error, got nil")
	}
	assertNoTempFiles(t, dir)
}

func TestWriteFileRenameFailureLeavesNoTemp(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "keep"), []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := atomic.WriteFile(target, []byte("replacement\n")); err == nil {
		t.Fatal("want a failed rename, got nil")
	}
	assertNoTempFiles(t, dir)
	raw, err := os.ReadFile(filepath.Join(target, "keep"))
	if err != nil || string(raw) != "keep\n" {
		t.Errorf("failed rename changed the target: %q, %v", raw, err)
	}
}

func TestWriteFileModeInRoundTrip(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	if err := root.MkdirAll("scripts", 0o755); err != nil {
		t.Fatal(err)
	}
	data := []byte("#!/bin/sh\nexit 0\n")
	if err := atomic.WriteFileModeIn(root, "scripts/verdict", data, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "scripts", "verdict")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw, data) {
		t.Errorf("round trip = %q; want %q", raw, data)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	checkPayloadMode(t, fi)
	assertNoTempFiles(t, filepath.Join(dir, "scripts"))
}

func TestWriteFileModeInRefusesEscapingParent(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	outside := filepath.Join(dir, "outside")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(target, "prompts")); err != nil {
		t.Skipf("this platform cannot create symlinks here: %v", err)
	}
	root, err := os.OpenRoot(target)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	if err := atomic.WriteFileModeIn(root, "prompts/review.md", []byte("x\n"), 0o644); err == nil {
		t.Fatal("want a refused write through an escaping symlink, got nil")
	}
	entries, err := os.ReadDir(outside)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("outside dir = %v; want no files", entries)
	}
}

func TestWriteFileModeInRenameFailureLeavesNoTemp(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "target", "keep"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "target", "keep", "file"), []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	if err := atomic.WriteFileModeIn(root, "target", []byte("replacement\n"), 0o644); err == nil {
		t.Fatal("want a failed rename, got nil")
	}
	assertNoTempFiles(t, dir)
}

func assertNoTempFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".tmp-") {
			t.Errorf("temp leftover %q after failed write", e.Name())
		}
	}
}

func TestReadFileRetryReportsAPermanentFailure(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "absent.json")
	raw, err := atomic.ReadFileRetry(missing)
	if !errors.Is(err, fs.ErrNotExist) || raw != nil {
		t.Fatalf("ReadFileRetry(%s) = %q, %v; want nil, fs.ErrNotExist", missing, raw, err)
	}
}

func TestReadFileRetryReturnsTheBytes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "store.json")
	if err := os.WriteFile(path, []byte("kept\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	raw, err := atomic.ReadFileRetry(path)
	if err != nil || string(raw) != "kept\n" {
		t.Fatalf("ReadFileRetry = %q, %v; want \"kept\\n\", nil", raw, err)
	}
}
