package recordcore_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/controls"
	"github.com/stainless-code/verdict/internal/core"
	postcore "github.com/stainless-code/verdict/internal/core/post"
	recordcore "github.com/stainless-code/verdict/internal/core/record"
	reportcore "github.com/stainless-code/verdict/internal/core/report"
	"github.com/stainless-code/verdict/internal/hunks"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/testkit"
)

const coverageSlug = "local-cov"

const coverageHead = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

const coverageTree = "8888888888888888888888888888888888888888"

const coverageLinePrefix = "> ⚠️ coverage:"

const codeCoverageIncomplete = "coverage-incomplete"

const coverageDiff = "diff --git a/notes.txt b/notes.txt\nindex 1111111..2222222 100644\n" +
	"--- a/notes.txt\n+++ b/notes.txt\n@@ -1,3 +1,3 @@\n top\n-old line\n+new line\n bottom\n"

const generatedDiff = "diff --git a/dist/app.min.js b/dist/app.min.js\nindex 3333333..4444444 100644\n" +
	"--- a/dist/app.min.js\n+++ b/dist/app.min.js\n@@ -1,3 +1,3 @@\n top\n-old line\n+new line\n bottom\n"

func coverageReview(path, extra string) string {
	receipts := `"receipts":[{"hunk":"` + path + `\tNEW\t1\t3","quote":"new line"}],`
	return `{"schema_version":"1","body":"> [!IMPORTANT]\n> Gate fixture body with enough length to pass.","approved":false,` +
		extra + receipts + `"comments":[{"path":"` + path + `","line":2,"side":"RIGHT",` +
		`"body":"Cited finding here with enough substance.","rigor":"walked","severity":"important"}]}`
}

func partialCoverage() string {
	return coverageReview("notes.txt", `"coverage":[{"file":"notes.txt","ranges":"1-2"}],`)
}

func coverageBundle(t *testing.T, diff, review string) {
	t.Helper()
	t.Chdir(t.TempDir())
	dir := ".verdict/state/" + coverageSlug
	testkit.WriteFile(t, dir+"/source.json", `{"head_sha":"`+coverageHead+
		`","base_sha":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","head_ref":"work"}`)
	testkit.WriteFile(t, dir+"/full.diff", diff)
	testkit.WriteFile(t, dir+"/hunks.tsv", hunks.Format(hunks.Parse(diff)))
	testkit.WriteFile(t, dir+"/review.json", review)
	seedControls(t, dir)
}

func mergeCoverage(t *testing.T, require bool) (string, []string, error) {
	t.Helper()
	dir := ".verdict/state/" + coverageSlug
	review, raw, err := recordcore.LoadReview(dir, dir+"/review.json")
	if err != nil {
		t.Fatalf("load review: %v", err)
	}
	snap, ref := controls.Gate(dir, readcommon.BundleBase(dir, nil))
	if ref != nil {
		t.Fatalf("controls gate: %v", ref)
	}
	c := &testkit.Collector{}
	res, merr := recordcore.Merge(t.Context(), testRuntime(c), &recordcore.MergeParams{
		Dir:             dir,
		Prov:            "local",
		HeadFull:        coverageHead,
		Review:          review,
		ReviewRaw:       raw,
		Root:            ".",
		RepoRoot:        ".",
		FindingsFile:    dir + "/findings.json",
		Effective:       core.Defaults(),
		Repo:            "acme/app",
		Pr:              coverageSlug,
		Cmd:             "record",
		Controls:        snap,
		InputChecked:    true,
		RequireCoverage: require,
	})
	return res.Body, c.Warnings, merr
}

func runCoverage(t *testing.T, require, dryRun bool) *core.RefusalError {
	t.Helper()
	c := &testkit.Collector{}
	req := recordRequest(t, c, coverageSlug)
	req.Flags.RequireCoverage = require
	req.DryRun = dryRun
	_, ref := recordcore.Run(context.Background(), req)
	return ref
}

func coverageRefusal(t *testing.T, err error) *core.RefusalError {
	t.Helper()
	var ref *core.RefusalError
	if !errors.As(err, &ref) {
		t.Fatalf("merge error = %v, want a typed refusal", err)
	}
	if ref.Code != codeCoverageIncomplete {
		t.Fatalf("refusal code = %q, want %q (message %q)", ref.Code, codeCoverageIncomplete, ref.Message)
	}
	return ref
}

func coverageWarnings(warns []string) []string {
	var out []string
	for _, w := range warns {
		if strings.HasPrefix(w, "coverage:") {
			out = append(out, w)
		}
	}
	return out
}

func coverageBodyLines(body string) []string {
	var out []string
	for line := range strings.SplitSeq(body, "\n") {
		if strings.HasPrefix(line, coverageLinePrefix) {
			out = append(out, line)
		}
	}
	return out
}

func decodeObject(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("decode %s: %v\n%s", path, err, raw)
	}
	return doc
}

func TestMergeCoverageGateRefusesAbsentAttestation(t *testing.T) {
	coverageBundle(t, coverageDiff, coverageReview("notes.txt", ""))
	_, warns, err := mergeCoverage(t, true)
	ref := coverageRefusal(t, err)
	if !strings.Contains(ref.Message, "no coverage[] attestation") {
		t.Errorf("message = %q, want it to name the missing attestation", ref.Message)
	}
	if got := coverageWarnings(warns); len(got) != 0 {
		t.Errorf("refused merge warned %v; a refusal carries no summary write", got)
	}
}

func TestMergeCoverageGateRefusesAnEmptyChunkAttestation(t *testing.T) {
	coverageBundle(t, coverageDiff, coverageReview("notes.txt", `"chunks":false,`))
	testkit.WriteFile(t, ".verdict/state/"+coverageSlug+"/chunks/manifest.json", `{"chunks":[{"name":"chunk-01"}]}`)
	_, _, err := mergeCoverage(t, true)
	ref := coverageRefusal(t, err)
	if !strings.Contains(ref.Message, "no chunks[] attestation") {
		t.Errorf("message = %q, want it to name the missing chunk attestation", ref.Message)
	}
}

func TestMergeCoverageGateRefusesPartialAttestation(t *testing.T) {
	coverageBundle(t, coverageDiff, coverageReview("notes.txt",
		`"coverage":[{"file":"notes.txt","ranges":"1-2"},{"file":"notes.txt","ranges":"2"}],`))
	_, _, err := mergeCoverage(t, true)
	ref := coverageRefusal(t, err)
	want := "coverage-incomplete: 66% of full hunk spans, both sides and context attested (2/3); unattested: notes.txt:3"
	if ref.Message != want {
		t.Errorf("message = %q, want %q", ref.Message, want)
	}
}

func TestCoverageRefusalKeepsThePriorStore(t *testing.T) {
	for _, tc := range []struct {
		name   string
		dryRun bool
	}{
		{"record", false},
		{"dry-run", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertRefusalKeepsPriorStore(t, tc.dryRun)
		})
	}
}

func TestMergeCoverageGateAcceptsComplete(t *testing.T) {
	coverageBundle(t, coverageDiff, coverageReview("notes.txt", `"coverage":[{"file":"notes.txt","ranges":"all"}],`))
	body, warns, err := mergeCoverage(t, true)
	if err != nil {
		t.Fatalf("merge refused a complete attestation: %v", err)
	}
	if got := coverageWarnings(warns); len(got) != 0 {
		t.Errorf("complete merge warned %v, want none", got)
	}
	if got := coverageBodyLines(body); len(got) != 0 {
		t.Errorf("complete merge added %v, want no body line", got)
	}
}

func TestMergeCoveragePartialWarnsOnceAndAddsOneLine(t *testing.T) {
	coverageBundle(t, coverageDiff, partialCoverage())
	body, warns, err := mergeCoverage(t, false)
	if err != nil {
		t.Fatalf("default posture refused a partial attestation: %v", err)
	}
	wantWarn := "coverage: 66% of full hunk spans, both sides and context attested (2/3; 1 file(s) with gaps)"
	if got := coverageWarnings(warns); len(got) != 1 || got[0] != wantWarn {
		t.Errorf("coverage warnings = %v, want exactly [%q]", got, wantWarn)
	}
	lines := coverageBodyLines(body)
	wantLine := "> ⚠️ coverage: 66% of changed lines attested (unattested: notes.txt:3)"
	if len(lines) != 1 || lines[0] != wantLine {
		t.Errorf("coverage body lines = %v, want exactly [%q]", lines, wantLine)
	}
	lineAt := strings.Index(body, wantLine)
	footerAt := strings.Index(body, "<!-- verdict-footer -->")
	if lineAt < 0 || footerAt < 0 || lineAt > footerAt {
		t.Errorf("coverage line at %d, footer at %d: the line must precede the footer", lineAt, footerAt)
	}
}

func TestMergeCoverageAbsentChangesNothing(t *testing.T) {
	coverageBundle(t, coverageDiff, coverageReview("notes.txt", ""))
	body, warns, err := mergeCoverage(t, false)
	if err != nil {
		t.Fatalf("legacy review refused: %v", err)
	}
	if strings.Contains(body, "coverage:") {
		t.Errorf("legacy body carries a coverage line:\n%s", body)
	}
	if got := coverageWarnings(warns); len(got) != 0 {
		t.Errorf("legacy merge warned %v, want none", got)
	}
}

func TestCoverageReceiptStoredOnlyWhenAttested(t *testing.T) {
	cases := []struct {
		coverage map[string]any
		name     string
		diff     string
		review   string
		wantKey  bool
	}{
		{
			name:    "legacy-absent",
			diff:    coverageDiff,
			review:  coverageReview("notes.txt", ""),
			wantKey: false,
		},
		{
			name:    "partial-present",
			diff:    coverageDiff,
			review:  partialCoverage(),
			wantKey: true,
			coverage: map[string]any{
				"percent": 66.0, "attested": 2.0, "total": 3.0, "files": 1.0, "exempt": 0.0, "gaps": 1.0,
			},
		},
		{
			name:    "generated-only-null",
			diff:    generatedDiff,
			review:  coverageReview("dist/app.min.js", `"coverage":[{"file":"dist/app.min.js","ranges":"all"}],`),
			wantKey: true,
			coverage: map[string]any{
				"percent": nil, "attested": 0.0, "total": 0.0, "files": 0.0, "exempt": 1.0, "gaps": 0.0,
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			coverageBundle(t, tc.diff, tc.review)
			if ref := runCoverage(t, false, false); ref != nil {
				t.Fatalf("record refused: %v", ref)
			}
			record := decodeObject(t, ".verdict/state/"+coverageSlug+"/record.json")
			assertStoredCoverage(t, record, tc.wantKey, tc.coverage)
		})
	}
}

func postCoverageBundle(t *testing.T, review string) {
	t.Helper()
	t.Chdir(t.TempDir())
	dir := ".verdict/state/7"
	testkit.WriteFile(t, dir+"/PR.json", `{"state":"OPEN","headRefOid":"`+coverageHead+
		`","baseRefOid":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","author":{"login":"someone-else"},"url":"https://github.com/acme/app/pull/7"}`)
	testkit.WriteFile(t, dir+"/full.diff", coverageDiff)
	testkit.WriteFile(t, dir+"/review.json", review)
	seedControls(t, dir)
}

type postCommanderStub struct {
	t *testing.T
}

func (c *postCommanderStub) Run(_ context.Context, cmd *core.Command) (core.Result, error) {
	c.t.Helper()
	argv := strings.Join(cmd.Argv, " ")
	switch {
	case strings.Contains(argv, "--paginate") && (strings.Contains(argv, "/reviews") || strings.Contains(argv, "/comments")):
		return core.Result{Stdout: "[]"}, nil
	case strings.Contains(argv, "/reviews"):
		return core.Result{Stdout: `{"id":101,"state":"commented","html_url":"https://example.invalid/r/101",` +
			`"submitted_at":"2026-01-01T00:00:00Z"}`}, nil
	case strings.Contains(argv, "graphql"):
		return core.Result{Stdout: `{"data":{"repository":{"pullRequest":{"reviewThreads":{"pageInfo":{"hasNextPage":false},"nodes":[]}}}}}`}, nil
	case strings.Contains(argv, ".head.sha"):
		return core.Result{Stdout: coverageHead + "\n"}, nil
	case strings.Contains(argv, "user"):
		return core.Result{Stdout: "someone-else\n"}, nil
	default:
		c.t.Errorf("unexpected argv: %q", cmd.Argv)
		return core.Result{ExitCode: 1}, errors.New("unexpected argv")
	}
}

func postRequest(t *testing.T, flags postcore.Flags) *postcore.Request {
	t.Helper()
	root := ""
	return &postcore.Request{
		Runtime: &core.Runtime{
			Env:       map[string]string{},
			Now:       testkit.FixedNow,
			Progress:  &testkit.Collector{},
			Commander: &postCommanderStub{t: t},
		},
		Repo:      "acme/app",
		Pr:        "7",
		Root:      &root,
		Flags:     flags,
		Effective: core.Defaults(),
		JSONMode:  true,
	}
}

func TestPostCoverageGateIgnoresForce(t *testing.T) {
	postCoverageBundle(t, partialCoverage())
	_, ref := postcore.Run(context.Background(), postRequest(t, postcore.Flags{
		Approve:         "false",
		ReviewFile:      ".verdict/state/7/review.json",
		Force:           true,
		RequireCoverage: true,
		DryRun:          true,
	}))
	if ref == nil || ref.Code != codeCoverageIncomplete {
		t.Fatalf("refusal = %v, want %q on a forced run", ref, codeCoverageIncomplete)
	}
	if !strings.Contains(ref.Message, "notes.txt:3") {
		t.Errorf("message = %q, want it to name the unattested range", ref.Message)
	}
}

func TestRangeTypeRefusalsCapProblems(t *testing.T) {
	coverage := `"coverage":[{"file":"notes.txt","ranges":"broken"}` +
		strings.Repeat(`,{"file":"notes.txt","ranges":["1-2"]}`, 60) + `],`
	postCoverageBundle(t, coverageReview("notes.txt", coverage))
	post := postRequest(t, postcore.Flags{
		Approve:    "false",
		ReviewFile: ".verdict/state/7/review.json",
		DryRun:     true,
	})
	_, postRefusal := postcore.Run(t.Context(), post)
	assertRangeTypeRefusal(t, "post --dry-run", postRefusal)
	read := core.ReadRequest{Runtime: post.Runtime, Repo: "acme/app", Pr: "7"}
	_, nextRefusal := reportcore.RunNextCoverage(&core.NextRequest{ReadRequest: read})
	assertRangeTypeRefusal(t, "next --coverage", nextRefusal)
}

func assertRangeTypeRefusal(t *testing.T, verb string, ref *core.RefusalError) {
	t.Helper()
	if ref == nil || ref.Code != "bad-review-input" {
		t.Errorf("%s refusal = %v, want bad-review-input", verb, ref)
		return
	}
	if len(ref.Problems) != 50 || ref.ProblemsTruncated != 10 {
		t.Errorf("%s listed %d, omitted %d; want 50 and 10", verb, len(ref.Problems), ref.ProblemsTruncated)
		return
	}
	for i, problem := range ref.Problems {
		want := "error $.coverage[" + strconv.Itoa(i+1) + "].ranges"
		if got := problem.Level + " " + problem.Path; got != want {
			t.Errorf("%s problem %d = %q, want %q", verb, i, got, want)
		}
	}
}

func TestPostReceiptCarriesCoverageOnlyWhenAttested(t *testing.T) {
	cases := []struct {
		name    string
		review  string
		wantKey bool
	}{
		{name: "legacy-absent", review: coverageReview("notes.txt", ""), wantKey: false},
		{name: "partial-present", review: partialCoverage(), wantKey: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			postCoverageBundle(t, tc.review)
			_, ref := postcore.Run(context.Background(), postRequest(t, postcore.Flags{
				Approve:    "false",
				ReviewFile: ".verdict/state/7/review.json",
			}))
			if ref != nil {
				t.Fatalf("post refused: %v", ref)
			}
			assertStoredCoverage(t, decodeObject(t, ".verdict/state/7/post.json"), tc.wantKey,
				map[string]any{"percent": 66.0, "attested": 2.0, "total": 3.0})
		})
	}
}

func assertRefusalKeepsPriorStore(t *testing.T, dryRun bool) {
	t.Helper()
	coverageBundle(t, coverageDiff, partialCoverage())
	prior := "[]\n"
	testkit.WriteFile(t, ".verdict/state/"+coverageSlug+"/findings.json", prior)
	if ref := runCoverage(t, true, dryRun); ref == nil || ref.Code != codeCoverageIncomplete {
		t.Fatalf("refusal = %v, want %q", ref, codeCoverageIncomplete)
	}
	after, err := os.ReadFile(".verdict/state/" + coverageSlug + "/findings.json")
	if err != nil {
		t.Fatalf("read prior findings: %v", err)
	}
	if string(after) != prior {
		t.Errorf("prior findings.json changed:\n%s", after)
	}
	if _, err := os.Stat(".verdict/state/" + coverageSlug + "/record.json"); !os.IsNotExist(err) {
		t.Error("a refused run wrote record.json")
	}
}

func assertStoredCoverage(t *testing.T, stored map[string]any, wantKey bool, want map[string]any) {
	t.Helper()
	cov, present := stored["coverage"]
	if present != wantKey {
		t.Fatalf("coverage present = %v, want %v: %v", present, wantKey, stored)
	}
	if !wantKey {
		return
	}
	got, ok := cov.(map[string]any)
	if !ok {
		t.Fatalf("coverage = %T, want an object", cov)
	}
	for key, value := range want {
		if got[key] != value {
			t.Errorf("coverage.%s = %v (%T), want %v", key, got[key], got[key], value)
		}
	}
}

func TestCoverageGateRequiresTheChunkAttestation(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "chunks"), 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"chunks":[{"name":"chunk-01"},{"name":"chunk-02"}]}`
	if err := os.WriteFile(filepath.Join(dir, "chunks", "manifest.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	want := "coverage-incomplete: no chunks[] attestation in review.json on a chunked bundle (2 chunk(s))"
	for _, attest := range []string{``, `,"chunks":false`, `,"chunks":[]`} {
		ref := recordcore.CoverageGate(dir, []byte(`{"schema_version":"1","findings":[]`+attest+`}`))
		if ref == nil || ref.Code != "coverage-incomplete" || ref.Message != want {
			t.Errorf("attestation %q: ref = %v, want %q", attest, ref, want)
		}
	}
	if ref := recordcore.CoverageGate(dir, []byte(`{"schema_version":"1","findings":[],"chunks":["chunk-01","chunk-02"]}`)); ref != nil {
		t.Errorf("attested chunks refused: %v", ref)
	}
}
