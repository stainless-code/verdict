package release

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var fuzzMembers = []string{"verdict", "LICENSE", "README.md"}

type fuzzEntry struct {
	name string
	link string
	body []byte
	kind byte
}

func entriesFrom(nameA, nameB, link string, kindA, kindB byte, bodyA, bodyB []byte) []fuzzEntry {
	return []fuzzEntry{
		{name: nameA, link: link, body: bodyA, kind: kindA % 4},
		{name: nameB, link: link, body: bodyB, kind: kindB % 4},
	}
}

func tarHeader(e fuzzEntry) *tar.Header {
	hdr := &tar.Header{Name: e.name, Mode: 0o755, Size: int64(len(e.body)), Typeflag: tar.TypeReg}
	switch e.kind {
	case 1:
		hdr.Typeflag, hdr.Linkname, hdr.Size = tar.TypeSymlink, e.link, 0
	case 2:
		hdr.Typeflag, hdr.Size = tar.TypeDir, 0
	case 3:
		hdr.Typeflag, hdr.Linkname, hdr.Size = tar.TypeLink, e.link, 0
	}
	return hdr
}

func tarGz(t *testing.T, entries []fuzzEntry) []byte {
	t.Helper()
	var raw bytes.Buffer
	gz := gzip.NewWriter(&raw)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		hdr := tarHeader(e)
		if tw.WriteHeader(hdr) != nil {
			return nil
		}
		if _, err := tw.Write(e.body[:hdr.Size]); err != nil {
			t.Fatal(err)
		}
	}
	if tw.Close() != nil || gz.Close() != nil {
		return nil
	}
	return raw.Bytes()
}

func zipMode(kind byte) fs.FileMode {
	switch kind {
	case 1:
		return 0o755 | fs.ModeSymlink
	case 2:
		return 0o755 | fs.ModeDir
	}
	return 0o755
}

func zipOf(t *testing.T, entries []fuzzEntry) []byte {
	t.Helper()
	var raw bytes.Buffer
	zw := zip.NewWriter(&raw)
	for _, e := range entries {
		if !addZipEntry(t, zw, e) {
			return nil
		}
	}
	if zw.Close() != nil {
		return nil
	}
	return raw.Bytes()
}

func addZipEntry(t *testing.T, zw *zip.Writer, e fuzzEntry) bool {
	t.Helper()
	hdr := &zip.FileHeader{Name: e.name, Method: zip.Store}
	hdr.SetMode(zipMode(e.kind))
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		return false
	}
	if e.kind == 2 || strings.HasSuffix(e.name, "/") {
		return true
	}
	if _, err := w.Write(e.body); err != nil {
		t.Fatal(err)
	}
	return true
}

func allowlisted(name string) bool {
	return slices.Contains(fuzzMembers, name)
}

func wantExtraction(entries []fuzzEntry) (ok bool, body []byte) {
	found := false
	for _, e := range entries {
		if !allowlisted(e.name) || e.kind != 0 {
			return false, nil
		}
		if e.name == "verdict" {
			found, body = true, e.body
		}
	}
	return found, body
}

func sandboxPaths(archive string) map[string]bool {
	return map[string]bool{
		".": true, filepath.Base(archive): true, "outside": true, filepath.Join("outside", "keep"): true,
		"stage": true, filepath.Join("stage", "verdict"): true,
	}
}

func assertSandboxed(t *testing.T, root, archive string) {
	t.Helper()
	allowed := sandboxPaths(archive)
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		checkSandboxEntry(t, root, p, d, allowed)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(root, "outside", "keep")); err != nil || string(got) != "keep" {
		t.Fatalf("sentinel outside the stage dir changed: %q, %v", got, err)
	}
}

func checkSandboxEntry(t *testing.T, root, p string, d fs.DirEntry, allowed map[string]bool) {
	t.Helper()
	rel, err := filepath.Rel(root, p)
	if err != nil || !allowed[rel] {
		t.Errorf("extraction created %s", rel)
	}
	if rel == filepath.Join("stage", "verdict") && !d.Type().IsRegular() {
		t.Errorf("stage/verdict is %v, not a regular file", d.Type())
	}
}

func newSandbox(t *testing.T, name string, archive []byte) (root, stage, path string) {
	t.Helper()
	root = t.TempDir()
	stage = filepath.Join(root, "stage")
	path = filepath.Join(root, name)
	for _, dir := range []string{filepath.Join(root, "outside"), stage} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for file, content := range map[string][]byte{filepath.Join(root, "outside", "keep"): []byte("keep"), path: archive} {
		if err := os.WriteFile(file, content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root, stage, path
}

func runExtraction(t *testing.T, name string, archive []byte, entries []fuzzEntry) {
	t.Helper()
	root, stage, path := newSandbox(t, name, archive)
	got, err := extractBinary(path, stage, "verdict", fuzzMembers)
	assertSandboxed(t, root, path)
	wantOK, wantBody := wantExtraction(entries)
	if (err == nil) != wantOK {
		t.Fatalf("extractBinary err=%v, want success=%v for %+v", err, wantOK, entries)
	}
	if err != nil {
		return
	}
	if want := filepath.Join(stage, "verdict"); got != want {
		t.Fatalf("staged path %q, want %q", got, want)
	}
	if b, err := os.ReadFile(got); err != nil || !bytes.Equal(b, wantBody) {
		t.Fatalf("staged bytes %q (%v), want %q", b, err, wantBody)
	}
}

func seedArchives(f *testing.F) {
	f.Helper()
	for _, s := range []struct {
		a, b, link string
		ka, kb     byte
	}{
		{"verdict", "LICENSE", "", 0, 0},
		{"verdict", "README.md", "", 0, 0},
		{"../verdict", "verdict", "", 0, 0},
		{"/etc/cron.d/x", "verdict", "", 0, 0},
		{"verdict", "evil", "", 0, 0},
		{"verdict", "LICENSE", "../outside/keep", 0, 1},
		{"verdict", "verdict", "", 0, 0},
		{"verdict", "verdict", "../outside/keep", 1, 0},
		{"stage/../verdict", "verdict", "", 0, 0},
		{"verdict", "LICENSE", "verdict", 0, 3},
		{"verdict/", "verdict", "", 2, 0},
		{"./verdict", "verdict", "", 0, 0},
	} {
		f.Add(s.a, s.b, s.link, s.ka, s.kb, []byte("bin-a"), []byte("bin-b"))
	}
}

func FuzzExtractTarGz(f *testing.F) {
	seedArchives(f)
	f.Fuzz(func(t *testing.T, nameA, nameB, link string, kindA, kindB byte, bodyA, bodyB []byte) {
		entries := entriesFrom(nameA, nameB, link, kindA, kindB, bodyA, bodyB)
		raw := tarGz(t, entries)
		if raw == nil {
			return
		}
		runExtraction(t, "a.tar.gz", raw, entries)
	})
}

func FuzzExtractZip(f *testing.F) {
	seedArchives(f)
	f.Fuzz(func(t *testing.T, nameA, nameB, link string, kindA, kindB byte, bodyA, bodyB []byte) {
		entries := entriesFrom(nameA, nameB, link, kindA, kindB, bodyA, bodyB)
		for i := range entries {
			if entries[i].kind == 3 {
				entries[i].kind = 0
			}
		}
		raw := zipOf(t, entries)
		if raw == nil {
			return
		}
		runExtraction(t, "a.zip", raw, entries)
	})
}
