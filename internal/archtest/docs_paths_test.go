package archtest

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

const legacyReviewRef = ".review/"

var legacyReviewPath = regexp.MustCompile(`(^|[^[:alnum:].-])\.review($|[^[:alnum:]_-])`)

var docsPathRoots = []string{
	filepath.Join("apps", "docs", "content"),
	filepath.Join("apps", "docs", "pages"),
	"docs",
	filepath.Join("evals", "README.md"),
	"examples",
	"README.md",
}

var docsPathSkipDirs = map[string]bool{
	"__pycache__":  true,
	"node_modules": true,
	".git":         true,
}

func TestShippedDocsUseTheStateBundlePath(t *testing.T) {
	t.Parallel()
	root := moduleRoot(t)
	hits := scanForLegacyReviewRef(t, root)
	if len(hits) > 0 {
		t.Fatalf("current-state files name %q; the binary writes .verdict/state/<pr>/ "+
			"(or .verdict/state/local-<name>/). Fix every line below:\n%s",
			legacyReviewRef, strings.Join(hits, "\n"))
	}
}

func TestScanForLegacyReviewRef(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("apps/docs/content/stale.mdx", "line one\nbundle at .review/123/\n")
	write("apps/docs/content/bare.mdx", "bundle at .review\n")
	write("apps/docs/content/url.mdx", "see https://x.review/ for the host\n")
	write("apps/docs/content/fixed.mdx", "bundle at .verdict/state/123/\n")
	write("apps/docs/pages/stale.astro", "bundle at .review/456/\n")
	write("docs/stale.md", "bundle at .review/012/\n")
	write("evals/README.md", "bundle at .review/345/\n")
	write("examples/stale.yml", "review .review/789/\n")
	write("README.md", "no stale path here\n")
	if err := os.MkdirAll(filepath.Join(root, "examples", "python-client"), 0o755); err != nil {
		t.Fatal(err)
	}

	hits := scanForLegacyReviewRef(t, root)
	want := []string{
		filepath.ToSlash(filepath.Join("apps", "docs", "content", "bare.mdx")) + ":1: bundle at .review",
		filepath.ToSlash(filepath.Join("apps", "docs", "content", "stale.mdx")) + ":2: bundle at .review/123/",
		filepath.ToSlash(filepath.Join("apps", "docs", "pages", "stale.astro")) + ":1: bundle at .review/456/",
		filepath.ToSlash(filepath.Join("docs", "stale.md")) + ":1: bundle at .review/012/",
		filepath.ToSlash(filepath.Join("evals", "README.md")) + ":1: bundle at .review/345/",
		filepath.ToSlash(filepath.Join("examples", "stale.yml")) + ":1: review .review/789/",
	}
	if !slices.Equal(hits, want) {
		t.Fatalf("hits = %v; want %v", hits, want)
	}
}

func scanForLegacyReviewRef(t *testing.T, root string) []string {
	t.Helper()
	var hits []string
	for _, rel := range docsPathRoots {
		hits = append(hits, scanLegacyReviewRoot(t, root, rel)...)
	}
	slices.Sort(hits)
	return hits
}

func scanLegacyReviewRoot(t *testing.T, root, rel string) []string {
	t.Helper()
	path := filepath.Join(root, rel)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("scan root %s: %v", rel, err)
	}
	if !info.IsDir() {
		return scanLegacyReviewFile(t, root, path)
	}
	var hits []string
	walkErr := filepath.WalkDir(path, func(p string, d os.DirEntry, err error) error {
		return scanLegacyReviewEntry(t, root, p, d, err, &hits)
	})
	if walkErr != nil {
		t.Fatalf("walk %s: %v", rel, walkErr)
	}
	return hits
}

func scanLegacyReviewEntry(t *testing.T, root, path string, d os.DirEntry, err error, hits *[]string) error {
	t.Helper()
	if err != nil {
		return err
	}
	if d.IsDir() {
		if docsPathSkipDirs[d.Name()] {
			return filepath.SkipDir
		}
		return nil
	}
	*hits = append(*hits, scanLegacyReviewFile(t, root, path)...)
	return nil
}

func scanLegacyReviewFile(t *testing.T, root, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if !utf8.Valid(raw) {
		return nil
	}
	rel, err := filepath.Rel(root, path)
	if err != nil {
		t.Fatalf("rel %s: %v", path, err)
	}
	var hits []string
	for i, line := range strings.Split(string(raw), "\n") {
		if legacyReviewPath.MatchString(line) {
			hits = append(hits, filepath.ToSlash(rel)+":"+strconv.Itoa(i+1)+": "+line)
		}
	}
	return hits
}
