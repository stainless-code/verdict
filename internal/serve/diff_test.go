package serve

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core/query"
)

func diffFixtureFiles() map[string]string {
	files := fixtureFiles()
	files[".verdict/state/1234/full.diff"] = "diff --git a/a.txt b/a.txt\n" +
		"index 1..2 100644\n" +
		"--- a/a.txt\n" +
		"+++ b/a.txt\n" +
		"@@ -1,2 +1,3 @@\n" +
		" hello\n" +
		"-old\n" +
		"+new\n" +
		"+extra\n" +
		"@@ -40,2 +40,3 @@\n" +
		" mid\n" +
		"-old2\n" +
		"+new2\n" +
		"+extra2\n"
	files[".verdict/state/1234/findings.json"] = "[" +
		`{"sig":"` + sigCrit + `","path":"a.txt","line":1,"side":"RIGHT","severity":"important","category":"alpha","body":"fix this","status":"open"},` +
		`{"sig":"` + sigImp + `","path":"a.txt","line":1,"side":"RIGHT","severity":"important","category":"zeta","body":"fix that","status":"open"}]`
	return files
}

func TestDiffRoute(t *testing.T) { //nolint:gocognit,revive,cyclop // route parity needs envelope/lane/finding branching
	t.Parallel()
	root := writeFixture(t, diffFixtureFiles())
	ts := testServer(t, testLayer(root, nil))
	rootID := query.RootID(mustAbs(t, root))
	base := "/v1/roots/" + rootID + "/bundles/1234/diff"

	got := call(t, ts, http.MethodGet, base, "", bearer())
	if got.status != http.StatusOK {
		t.Fatalf("GET diff status = %d, want 200 (%s)", got.status, got.body)
	}
	body := decode(t, got.body)
	if body["verb"] != "serve" {
		t.Errorf("verb = %v, want serve", body["verb"])
	}
	data := asMap(t, body["data"])
	if data["sources"] == nil {
		t.Error("data missing sources[]")
	}
	if data["partial"] != false {
		t.Errorf("partial = %v, want false (or true when degraded)", data["partial"])
	}
	if data["errors"] == nil {
		t.Error("missing errors[]")
	}
	lanes := asList(t, data["lanes"])
	if len(lanes) == 0 {
		t.Fatal("no lanes")
	}
	foundLens := false
	for _, lv := range lanes {
		lane := asMap(t, lv)
		if lane["findings"] == nil {
			t.Errorf("lane %v missing findings", lane["lane"])
		}
		if lane["by_lens"] != nil {
			foundLens = true
		}
	}
	anyFindings := false
	for _, lv := range lanes {
		lane := asMap(t, lv)
		if n, ok := lane["findings"].(json.Number); ok && n.String() != "0" {
			anyFindings = true
		}
	}
	if !anyFindings && !foundLens {
		t.Errorf("lanes = %v, want non-zero findings/by_lens", lanes)
	}
	files := asList(t, data["files"])
	if len(files) == 0 {
		t.Fatal("no files")
	}
	f0 := asMap(t, files[0])
	hunks := asList(t, f0["hunks"])
	if len(hunks) == 0 {
		t.Fatal("no hunks")
	}
	h0 := asMap(t, hunks[0])
	lines := asList(t, h0["lines"])
	if len(lines) == 0 {
		t.Fatal("no lines")
	}
	anchored := false
	for _, lv := range lines {
		row := asMap(t, lv)
		if row["findings"] != nil {
			fs := asList(t, row["findings"])
			for _, fv := range fs {
				f := asMap(t, fv)
				if f["path"] == "a.txt" && f["side"] == "RIGHT" {
					if ln, ok := f["line"].(json.Number); ok && ln.String() == "1" {
						anchored = true
					}
				}
			}
		}
	}
	if !anchored {
		t.Errorf("no anchored finding on a.txt:1 RIGHT in lines %v", lines)
	}
	if len(hunks) < 2 {
		t.Fatalf("hunks = %d, want 2", len(hunks))
	}
	h1 := asMap(t, hunks[1])
	if gap, ok := h1["gap_before"].(json.Number); !ok || gap.String() != "37" {
		t.Errorf("hunks[1].gap_before = %v, want 37", h1["gap_before"])
	}
	raw := string(got.body)
	lensAt := strings.Index(raw, `"by_lens"`)
	if lensAt < 0 {
		t.Fatal("body missing by_lens")
	}
	rest := raw[lensAt:]
	alphaAt := strings.Index(rest, `"alpha"`)
	zetaAt := strings.Index(rest, `"zeta"`)
	if alphaAt < 0 || zetaAt < 0 || alphaAt > zetaAt {
		t.Errorf("by_lens key order not sorted: alpha at %d, zeta at %d", alphaAt, zetaAt)
	}

	badOrigin := map[string]string{
		"Authorization": "Bearer " + testToken,
		"Origin":        "https://evil.example",
	}
	assertCell(t, ts, http.MethodPost, base, bearer(), http.StatusMethodNotAllowed)
	assertCell(t, ts, http.MethodGet, base, nil, http.StatusUnauthorized)
	assertCell(t, ts, http.MethodGet, base, badOrigin, http.StatusForbidden)
	assertCell(t, ts, http.MethodGet, "/v1/roots/"+rootID+"/bundles/9999/diff", bearer(), http.StatusNotFound)
}

func TestDiffRouteWorksWithoutInteractive(t *testing.T) {
	t.Parallel()
	root := writeFixture(t, diffFixtureFiles())
	ts := testServer(t, testLayer(root, nil))
	rootID := query.RootID(mustAbs(t, root))
	got := call(t, ts, http.MethodGet, "/v1/roots/"+rootID+"/bundles/1234/diff", "", bearer())
	if got.status != http.StatusOK {
		t.Fatalf("status = %d, want 200 without --interactive", got.status)
	}
}
