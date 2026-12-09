package fetchcore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/config"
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

// runWithWithheldWideFile runs RunLocal over a sliceable over-cap file beside a
// privacy-excluded one no slice could carry. listed is the changed-file list:
// naming both files drives the per-group gate, naming neither drives the
// whole-diff one.
func runWithWithheldWideFile(t *testing.T, listed string, chunk bool) (*Response, string, error) {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	settings := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(settings, []byte(`{"privacy":{"exclusions":["private/**"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	diff := threeHunkDiff("big.go") + fileHeader("private/blob.json") +
		"@@ -0,0 +1 @@\n+" + strings.Repeat("x", DefaultDiffCap) + "\n"
	cmdr := stagedLocalCommander(t, diff)
	cmdr.out["git\x00diff\x00--no-renames\x00--name-only"+stagedRange] = scriptResult{stdout: listed}
	var human, diag bytes.Buffer
	var streamed []string
	req := localScriptReq(cmdr, &human, &diag, &streamed, nil, LocalFlags{Staged: true, ChunkFlag: chunk})
	req.SettingsPath = settings
	resp, err := RunLocal(context.Background(), req)
	return resp, diag.String(), err
}

// TestWithheldFileNeverDecidesTheSliceGate proves the cap gate judges the files
// the chunk writer will plan: a withheld one cannot veto chunking or suppress
// the offer for the rest.
func TestWithheldFileNeverDecidesTheSliceGate(t *testing.T) {
	for _, tc := range []struct{ name, listed string }{
		{name: "per-group", listed: "big.go\nprivate/blob.json\n"},
		{name: "whole-diff", listed: "a.txt\n"},
	} {
		t.Run(tc.name+"/chunking arms", func(t *testing.T) { assertChunkingArms(t, tc.listed) })
		t.Run(tc.name+"/offer names the kept file", func(t *testing.T) { assertKeptFileOffered(t, tc.listed) })
	}
}

func assertChunkingArms(t *testing.T, listed string) {
	t.Helper()
	resp, diag, err := runWithWithheldWideFile(t, listed, true)
	if err != nil {
		t.Fatalf("chunked run refused: %v\n%s", err, diag)
	}
	assertSlicedSummary(t, resp)
	assertNamesNowhere(t, slicedBundle, "private/blob.json",
		[]string{"chunks/manifest.json", "chunks/chunk-01.diff", "chunks/chunk-02.diff"})
}

func assertKeptFileOffered(t *testing.T, listed string) {
	t.Helper()
	_, _, err := runWithWithheldWideFile(t, listed, false)
	ref := requireRefusal(t, err, "diff-too-large")
	next := "\nnext: re-run fetch or fetch-local with --chunk to review big.go as line-range slices, or "
	if !strings.Contains(ref.Message, next) {
		t.Fatalf("refusal misses %q:\n%s", next, ref.Message)
	}
	size := len(threeHunkDiff("big.go"))
	want := map[string]any{
		"kind": "slice", "files": []any{"big.go"}, "estimated_bytes": float64(size),
		"suggestion": fmt.Sprintf("re-fetch with --chunk to review big.go as line-range slices (~%d bytes)", size),
	}
	if first := normalizeJSON(t, ref.Candidates[0]); !reflect.DeepEqual(first, want) {
		t.Errorf("first candidate = %#v, want %#v", first, want)
	}
}

// TestOverCapRefusalNeverNamesAWithheldFile proves every part of the refusal
// reads the diff the privacy exclusions already filtered: the message, the
// printed candidates, and the candidates the envelope carries never name a file
// that is withheld, wherever it ranks by size.
func TestOverCapRefusalNeverNamesAWithheldFile(t *testing.T) {
	for _, tc := range []struct{ name, listed string }{
		{name: "per-group", listed: "big.go\nprivate/blob.json\n"},
		{name: "whole-diff", listed: "a.txt\n"},
	} {
		t.Run(tc.name, func(t *testing.T) { requireNoWithheldName(t, tc.listed) })
	}
}

func requireNoWithheldName(t *testing.T, listed string) {
	t.Helper()
	_, diag, err := runWithWithheldWideFile(t, listed, false)
	ref := requireRefusal(t, err, "diff-too-large")
	candidates := jq.PrettyOrdered(ref.Candidates)
	for part, text := range map[string]string{"message": ref.Message, "printed candidates": diag, "envelope candidates": candidates} {
		if strings.Contains(text, "blob.json") {
			t.Errorf("%s names the withheld file:\n%s", part, text)
		}
	}
	if !strings.Contains(candidates, "big.go") {
		t.Errorf("candidates lost the kept file:\n%s", candidates)
	}
}

// runWithOnlyWithheldWideFile runs RunLocal over one over-cap file a privacy
// exclusion withholds and nothing else. listed is the changed-file list: naming
// the file drives the per-group gate, naming another drives the whole-diff one.
func runWithOnlyWithheldWideFile(t *testing.T, listed string) (string, error) {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	settings := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(settings, []byte(`{"privacy":{"exclusions":["private/**"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	diff := fileHeader("private/blob.json") + "@@ -0,0 +1 @@\n+" + strings.Repeat("x", DefaultDiffCap) + "\n"
	cmdr := stagedLocalCommander(t, diff)
	cmdr.out["git\x00diff\x00--no-renames\x00--name-only"+stagedRange] = scriptResult{stdout: listed}
	var human, diag bytes.Buffer
	var streamed []string
	req := localScriptReq(cmdr, &human, &diag, &streamed, nil, LocalFlags{Staged: true})
	req.SettingsPath = settings
	_, err := RunLocal(context.Background(), req)
	return diag.String(), err
}

// TestOverCapRefusalWhenOnlyWithheldFilesAreOver proves a refusal whose excess
// is all in withheld files says so, offers nothing, and never tells the
// operator to ignore a file that is already excluded.
func TestOverCapRefusalWhenOnlyWithheldFilesAreOver(t *testing.T) {
	for _, tc := range []struct{ name, listed string }{
		{name: "per-group", listed: "private/blob.json\n"},
		{name: "whole-diff", listed: "a.txt\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			diag, err := runWithOnlyWithheldWideFile(t, tc.listed)
			ref := requireRefusal(t, err, "diff-too-large")
			requireNoneOf(t, ref.Message+"\n"+diag, "--ignore <glob>", "next: fit the diff", "blob.json")
			requireAllOf(t, ref.Message, "only because of files your privacy exclusions withhold", "\nnext: split the range")
			if len(ref.Candidates) != 0 || ref.SliceOffered {
				t.Errorf("candidates = %v, slice offered = %v, want nothing offered", ref.Candidates, ref.SliceOffered)
			}
		})
	}
}

// requireNoneOf fails for each of bad that text carries.
func requireNoneOf(t *testing.T, text string, bad ...string) {
	t.Helper()
	for _, b := range bad {
		if strings.Contains(text, b) {
			t.Errorf("the text carries %q:\n%s", b, text)
		}
	}
}

// requireAllOf fails for each of want that text lacks.
func requireAllOf(t *testing.T, text string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Errorf("the text lacks %q:\n%s", w, text)
		}
	}
}

// TestRangeSplitCountsOnlyKeptBytes proves the half-split estimate leaves out
// the bytes of a withheld file.
func TestRangeSplitCountsOnlyKeptBytes(t *testing.T) {
	kept := len(threeHunkDiff("big.go"))
	for _, tc := range []struct{ name, listed string }{
		{name: "per-group", listed: "big.go\nprivate/blob.json\n"},
		{name: "whole-diff", listed: "a.txt\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := runWithWithheldWideFile(t, tc.listed, false)
			ref := requireRefusal(t, err, "diff-too-large")
			last := normalizeJSON(t, ref.Candidates[len(ref.Candidates)-1])
			want := map[string]any{
				"kind": "range", "files": []any{}, "estimated_bytes": float64((kept + 1) / 2),
				"suggestion": fmt.Sprintf("split the range in half (~%d bytes each): fetch-local --range/--base, fetch --base-sha/--since", (kept+1)/2),
			}
			if !reflect.DeepEqual(last, want) {
				t.Errorf("range candidate = %#v, want %#v", last, want)
			}
		})
	}
}

// TestSliceWriteFailureNamesItsChunk proves a sliced plan that cannot be
// written blames the chunk holding the unplaceable member.
func TestSliceWriteFailureNamesItsChunk(t *testing.T) {
	t.Parallel()
	plan := []chunkEntry{
		{name: "chunk-01", members: []fileSlice{{path: "big.go", part: &linePart{text: "part", index: 1, of: 1}}}},
		{name: "chunk-02", members: []fileSlice{{path: "gone.go"}}},
	}
	err := sliceChunks(fileHeader("big.go"), t.TempDir(), plan)
	cwe, ok := errors.AsType[*chunkWriteError](err)
	if !ok || cwe.name != "chunk-02" {
		t.Errorf("err = %v, want chunk-02 named", err)
	}
}

// TestSectionAtTheCapStaysWhole proves an unterminated section of exactly the
// cap is measured by its own bytes, as the slicer and record measure it.
func TestSectionAtTheCapStaysWhole(t *testing.T) {
	t.Parallel()
	diff := fileHeader("f") + "@@ -0,0 +1,2 @@\n+a\n+b"
	table := chunkFileTableText(diff)
	capBytes := int64(len(diff))
	if paths, blocked := oversized(table, nil, capBytes); len(paths) != 0 || blocked != "" {
		t.Errorf("oversized = %v, %q; want neither", paths, blocked)
	}
	if got := sliceOversized(table, nil, capBytes); len(got) != 1 || got[0].part != nil {
		t.Errorf("section at the cap was sliced: %+v", got)
	}
}

// TestSliceCandidateNamesAtMostTenFiles proves the envelope's slice candidate
// stays bounded and says how many files it leaves out.
func TestSliceCandidateNamesAtMostTenFiles(t *testing.T) {
	t.Parallel()
	var table []fileSlice
	var paths []string
	for i := range 12 {
		name := fmt.Sprintf("f%02d", i)
		table = append(table, fileSlice{path: name, size: 100})
		paths = append(paths, name)
	}
	ref := &core.RefusalError{Code: "diff-too-large", Message: "over\n" + diffFitNext}
	offerSlices(ref, table, paths)
	want := map[string]any{
		"kind": "slice", "estimated_bytes": 1200.0,
		"files": []any{"f00", "f01", "f02", "f03", "f04", "f05", "f06", "f07", "f08", "f09"},
		"suggestion": "re-fetch with --chunk to review f00, f01, f02, f03, f04, f05, f06, f07, f08, f09 and 2 more " +
			"as line-range slices (~1200 bytes)",
	}
	if got := normalizeJSON(t, ref.Candidates[0]); !reflect.DeepEqual(got, want) {
		t.Errorf("candidate = %#v, want %#v", got, want)
	}
}

// TestSliceOfferChecksEveryGroup proves the first over-cap group offers
// chunking only when the re-run would clear the groups behind it too.
func TestSliceOfferChecksEveryGroup(t *testing.T) {
	t.Parallel()
	effort := "deep"
	resolved, ref := config.Resolve(&config.Inputs{
		Repo: &core.Config{SchemaVersion: "1", Scopes: []core.ConfigScope{{
			Name: "deep", Include: []string{"b/**"}, Defaults: &core.ConfigDefaults{Effort: &effort},
		}}},
		Files: []config.FileInput{{Path: "a/big.go"}, {Path: "b/data.go"}},
	})
	if ref != nil {
		t.Fatal(ref)
	}
	wideLine := fileHeader("b/data.go") + "@@ -0,0 +1 @@\n+" + strings.Repeat("x", DefaultDiffCap) + "\n"
	for _, tc := range []struct {
		name, later string
		offered     bool
	}{
		{name: "later group cannot be sliced", later: wideLine},
		{name: "later group can be sliced", later: threeHunkDiff("b/data.go"), offered: true},
	} {
		path := writeTemp(t, "full.diff", threeHunkDiff("a/big.go")+tc.later)
		_, err := checkDiffSize(&session{Human: io.Discard, Diag: io.Discard}, resolved, path,
			fetchCap{maxBytes: DefaultDiffCap}, false)
		got := requireRefusal(t, err, "diff-too-large")
		if got.SliceOffered != tc.offered {
			t.Errorf("%s: offered = %v, want %v:\n%s", tc.name, got.SliceOffered, tc.offered, got.Message)
		}
	}
}

// TestJoinedProviderPatchSlices proves the blank separator a joined provider
// patch leaves after a file does not make that file unsliceable.
func TestJoinedProviderPatchSlices(t *testing.T) {
	t.Parallel()
	big := wideAdds(10, 10) + wideAdds(500, 600) + wideAdds(900, 1100)
	diff := cafeFullDiff([]any{
		map[string]any{"path": "big.go", "patch": big},
		map[string]any{"path": "b.txt", "patch": "@@ -1 +1 @@\n-c\n+d\n"},
	})
	table := chunkFileTableText(diff)
	paths, blocked := oversized(table, nil, DefaultDiffCap)
	if !reflect.DeepEqual(paths, []string{"big.go"}) || blocked != "" {
		t.Fatalf("oversized = %v, %q; want big.go sliceable", paths, blocked)
	}
	parts := sliceOversized(table, nil, DefaultDiffCap)
	last := parts[len(parts)-2].part
	if last == nil || !strings.HasSuffix(last.text, "\n after\n\n") {
		t.Errorf("the last slice drops the separator")
	}
}
