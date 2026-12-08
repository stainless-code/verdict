package fetchcore

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
)

const slicedBundle = ".verdict/state/local-mine"

// wideAdds is one hunk adding 100 wide lines between two context lines: about
// 210 KB, so two such hunks fit one chunk and three do not.
func wideAdds(oldStart, newStart int) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "@@ -%d,2 +%d,102 @@\n before\n", oldStart, newStart)
	for i := range 100 {
		fmt.Fprintf(&sb, "+%03d %s\n", i, strings.Repeat("x", 2100))
	}
	sb.WriteString(" after\n")
	return sb.String()
}

func fileHeader(name string) string {
	return "diff --git a/" + name + " b/" + name + "\n--- a/" + name + "\n+++ b/" + name + "\n"
}

func threeHunkDiff(name string) string {
	return fileHeader(name) + wideAdds(10, 10) + wideAdds(500, 600) + wideAdds(900, 1100)
}

func readManifestChunks(t *testing.T, dir string) []map[string]any {
	t.Helper()
	m, ok := chunkManifest(dir)
	if !ok {
		t.Fatalf("no readable manifest under %s", dir)
	}
	return sortedManifestChunks(m)
}

func readText(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// TestOversizedFileSlicesOnHunkBoundaries proves a single file over the cap is
// reviewed as line-range slices: every chunk stays under the cap, hunks keep
// their own headers, and the manifest and both checklists name each range.
func TestOversizedFileSlicesOnHunkBoundaries(t *testing.T) {
	t.Chdir(t.TempDir())
	resp, _, err := runLocalStagedDiff(t, threeHunkDiff("big.go"), nil, nil, true)
	if err != nil {
		t.Fatalf("chunked single-file run: %v", err)
	}
	chunks := readManifestChunks(t, slicedBundle)
	if len(chunks) != 2 {
		t.Fatalf("chunks = %d, want 2", len(chunks))
	}
	want := []any{map[string]any{
		"file": "big.go", "part": 2.0, "of": 2.0, "cap_bytes": 512000.0,
		"new_lines": map[string]any{"start": 1100.0, "end": 1201.0},
		"old_lines": map[string]any{"start": 900.0, "end": 901.0},
	}}
	if got := normalizeJSON(t, chunks[1]["slices"]); !reflect.DeepEqual(got, want) {
		t.Errorf("chunk 2 slices = %#v, want %#v", got, want)
	}
	second := readText(t, slicedBundle+"/chunks/chunk-02.diff")
	if !strings.HasPrefix(second, fileHeader("big.go")+"@@ -900,2 +1100,102 @@\n before\n+000 ") {
		t.Errorf("chunk 2 opens with %.120q", second)
	}
	assertUnderCap(t, "chunk-01", "chunk-02")
	assertSliceChecklists(t)
	assertSlicedSummary(t, resp)
}

func assertUnderCap(t *testing.T, names ...string) {
	t.Helper()
	for _, name := range names {
		if n := len(readText(t, slicedBundle+"/chunks/"+name+".diff")); n > DefaultDiffCap {
			t.Errorf("%s is %d bytes, over the cap", name, n)
		}
	}
}

func assertSliceChecklists(t *testing.T) {
	t.Helper()
	toc := readText(t, slicedBundle+"/toc.txt")
	for _, line := range []string{
		"\n## slices (a file over the cap, reviewed as line ranges: read every listed chunk)\n",
		"- chunk-01: big.go slice 1/2, new lines 10-701, old lines 10-501\n",
		"- chunk-02: big.go slice 2/2, new lines 1100-1201, old lines 900-901\n",
	} {
		if !strings.Contains(toc, line) {
			t.Errorf("toc.txt misses %q:\n%s", line, toc)
		}
	}
	perChunk := readText(t, slicedBundle+"/chunks/chunk-02.toc.txt")
	if !strings.Contains(perChunk, "slice 2/2, new lines 1100-1201, old lines 900-901\n") {
		t.Errorf("chunk checklist misses the range:\n%s", perChunk)
	}
}

func assertSlicedSummary(t *testing.T, resp *Response) {
	t.Helper()
	summary, ok := resp.Data.Chunk.(*jq.Obj)
	if !ok {
		t.Fatalf("data.chunk = %T", resp.Data.Chunk)
	}
	if got, _ := summary.Get("sliced_files"); !reflect.DeepEqual(got, []any{"big.go"}) {
		t.Errorf("data.chunk.sliced_files = %#v", got)
	}
}

func normalizeJSON(t *testing.T, v any) any {
	t.Helper()
	var doc any
	if err := json.Unmarshal([]byte(jq.PrettyOrdered(v)), &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

// TestOversizedFileRefusalOffersTheSlice proves the cap refusal names slicing
// as the next step when slicing would carry the review.
func TestOversizedFileRefusalOffersTheSlice(t *testing.T) {
	t.Chdir(t.TempDir())
	diff := threeHunkDiff("big.go")
	_, _, err := runLocalStagedDiff(t, diff, nil, nil, false)
	ref := requireRefusal(t, err, "diff-too-large")
	want := "\nnext: re-run fetch or fetch-local with --chunk to review big.go as line-range slices, or fit the diff " +
		"under the cap with --ignore <glob>"
	if !strings.Contains(ref.Message, want) {
		t.Errorf("refusal misses %q:\n%s", want, ref.Message)
	}
	if len(ref.Candidates) == 0 {
		t.Fatal("refusal carries no candidates")
	}
	first := normalizeJSON(t, ref.Candidates[0])
	wantFirst := map[string]any{
		"kind": "slice", "files": []any{"big.go"}, "estimated_bytes": float64(len(diff)),
		"suggestion": fmt.Sprintf("re-fetch with --chunk to review big.go as line-range slices (~%d bytes)", len(diff)),
	}
	if !reflect.DeepEqual(first, wantFirst) {
		t.Errorf("first candidate = %#v, want %#v", first, wantFirst)
	}
	if got := core.RefusalHint(ref); got !=
		"try: re-fetch with chunking on (--chunk, or the typed chunk default) to review the file as line-range slices" {
		t.Errorf("hint = %q", got)
	}
}

// TestOverriddenCapNeverOffersSlicing proves an explicit cap, which turns
// chunking off, is not answered with an offer that would refuse again.
func TestOverriddenCapNeverOffersSlicing(t *testing.T) {
	t.Chdir(t.TempDir())
	_, _, err := runLocalStagedDiff(t, threeHunkDiff("big.go"),
		map[string]string{"REVIEW_MAX_BYTES": "400000"}, nil, true)
	ref := requireRefusal(t, err, "diff-too-large")
	if strings.Contains(ref.Message, "slices") {
		t.Errorf("overridden cap offers slicing: %s", ref.Message)
	}
}

// TestSlicingNeverCarriesWithheldContent proves the privacy filter runs before
// slicing: an oversized excluded file yields no slice and no payload bytes.
func TestSlicingNeverCarriesWithheldContent(t *testing.T) {
	dir := t.TempDir()
	diff := threeHunkDiff("private/notes.go") + threeHunkDiff("big.go")
	if err := os.WriteFile(filepath.Join(dir, "full.diff"), []byte(diff), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := maybeWriteChunks(io.Discard, dir, DefaultDiffCap, true, nil, "", "", "", []string{"private/*"}); err != nil {
		t.Fatal(err)
	}
	written := []string{"chunks/manifest.json", "toc.txt"}
	for _, c := range readManifestChunks(t, dir) {
		name := fmt.Sprint(c["name"])
		written = append(written, "chunks/"+name+".diff", "chunks/"+name+".toc.txt")
	}
	assertNamesNowhere(t, dir, "private/notes.go", written)
}

func assertNamesNowhere(t *testing.T, dir, withheld string, files []string) {
	t.Helper()
	for _, file := range files {
		if strings.Contains(readText(t, dir+"/"+file), withheld) {
			t.Errorf("%s names the withheld file", file)
		}
	}
}

// TestUnsliceableFileKeepsTheRefusal proves a file with one line larger than
// the cap still refuses, says why, and writes no chunks.
func TestUnsliceableFileKeepsTheRefusal(t *testing.T) {
	t.Chdir(t.TempDir())
	diff := fileHeader("data.json") + "@@ -0,0 +1 @@\n+" + strings.Repeat("x", DefaultDiffCap) + "\n"
	_, _, err := runLocalStagedDiff(t, diff, nil, nil, true)
	ref := requireRefusal(t, err, "diff-too-large")
	if strings.Contains(ref.Message, "line-range slices") {
		t.Errorf("unsliceable file offers slicing: %s", ref.Message)
	}
	if _, err := os.Stat(slicedBundle + "/chunks"); !os.IsNotExist(err) {
		t.Errorf("refusal left a chunks directory: %v", err)
	}
}

// TestSliceOfferSkipsWithheldFiles proves the refusal never promises to review
// a file a personal privacy exclusion keeps out of every chunk.
func TestSliceOfferSkipsWithheldFiles(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	settings := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(settings, []byte(`{"privacy":{"exclusions":["private/**"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var human, diag bytes.Buffer
	var streamed []string
	req := localScriptReq(stagedLocalCommander(t, threeHunkDiff("private/notes.go")),
		&human, &diag, &streamed, nil, LocalFlags{Staged: true})
	req.SettingsPath = settings
	_, err := RunLocal(context.Background(), req)
	ref := requireRefusal(t, err, "diff-too-large")
	if ref.SliceOffered || strings.Contains(ref.Message, "line-range slices") {
		t.Errorf("withheld file was offered:\n%s", ref.Message)
	}
}
