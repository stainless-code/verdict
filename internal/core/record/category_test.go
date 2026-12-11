package recordcore_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	recordcore "github.com/stainless-code/verdict/internal/core/record"
	"github.com/stainless-code/verdict/internal/testenv"
	"github.com/stainless-code/verdict/internal/testkit"
)

func categoryComment(t *testing.T, cat string) string {
	t.Helper()
	extra := ""
	if cat != "absent" {
		extra = `,"category":` + cat
	}
	return `{"path":"notes.txt","line":2,"side":"RIGHT","body":"Cited finding here with enough substance."` + extra + `}`
}

func categoryReview(t *testing.T, cats ...string) string {
	t.Helper()
	comments := make([]string, 0, len(cats))
	for _, c := range cats {
		comments = append(comments, categoryComment(t, c))
	}
	return `{"schema_version":"1","body":"` + storeBody + `","approved":false,"comments":[` +
		strings.Join(comments, ",") + `]}`
}

func noteCategory(t *testing.T, seen map[string]bool, e map[string]any) {
	t.Helper()
	v, ok := e["category"]
	if !ok {
		t.Errorf("entry %v carries no category key", e["sig"])
		return
	}
	s, isStr := v.(string)
	if v == nil {
		seen["null"] = true
		return
	}
	if !isStr {
		t.Errorf("entry category = %#v, want a string or null", v)
		return
	}
	seen[s] = true
}

func TestCategoryRoundTrip(t *testing.T) {
	cats := []string{`"logic"`, `"edge-case"`, `"security"`, `"performance"`, `"accidental-commit"`, `"style"`, `"docs"`, `"other"`, `null`}
	writeStoreBundle(t, "local-cat", categoryReview(t, cats...))
	c := &testkit.Collector{}
	if _, ref := recordcore.Run(context.Background(), recordRequest(t, c, "local-cat")); ref != nil {
		t.Fatalf("Run refusal: %v", ref)
	}
	entries := storeEntries(t, "local-cat")
	if len(entries) != len(cats) {
		t.Fatalf("findings = %d, want %d", len(entries), len(cats))
	}
	seen := map[string]bool{}
	for _, e := range entries {
		noteCategory(t, seen, e)
	}
	for _, want := range []string{"logic", "edge-case", "security", "performance", "accidental-commit", "style", "docs", "other", "null"} {
		if !seen[want] {
			t.Errorf("category %q missing from the store; seen = %v", want, seen)
		}
	}
	checkWireOrder(t, ".verdict/state/local-cat/findings.json")
}

func checkWireOrder(t *testing.T, path string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read findings.json: %v", err)
	}
	text := string(raw)
	sev, cat, sig := strings.Index(text, `"severity"`), strings.Index(text, `"category"`), strings.Index(text, `"sig"`)
	if sev < 0 || cat < 0 || sig < 0 || sev >= cat || cat >= sig {
		t.Errorf("wire order is not severity then category then sig: %d %d %d", sev, cat, sig)
	}
}

func TestCategoryNotInSig(t *testing.T) {
	writeStoreBundle(t, "local-sigcat", categoryReview(t, "absent"))
	if _, ref := recordcore.Run(context.Background(), recordRequest(t, &testkit.Collector{}, "local-sigcat")); ref != nil {
		t.Fatalf("plain Run refusal: %v", ref)
	}
	plain := storeEntries(t, "local-sigcat")
	testkit.WriteFile(t, ".verdict/state/local-sigcat/review.json", categoryReview(t, `"security"`))
	if _, ref := recordcore.Run(context.Background(), recordRequest(t, &testkit.Collector{}, "local-sigcat")); ref != nil {
		t.Fatalf("categorized Run refusal: %v", ref)
	}
	categorized := storeEntries(t, "local-sigcat")
	if len(plain) != 1 || len(categorized) != 1 {
		t.Fatalf("findings = %d/%d, want one each", len(plain), len(categorized))
	}
	if plain[0]["sig"] != categorized[0]["sig"] {
		t.Errorf("sig moved with the category: %v vs %v", plain[0]["sig"], categorized[0]["sig"])
	}
}

func runBadCategory(t *testing.T, slug string, dryRun bool) (*recordcore.Response, []string) {
	t.Helper()
	writeStoreBundle(t, slug, categoryReview(t, `"sec"`))
	c := &testkit.Collector{}
	req := recordRequest(t, c, slug)
	req.DryRun = dryRun
	resp, ref := recordcore.Run(context.Background(), req)
	if ref != nil {
		t.Fatalf("dryRun=%v Run refusal: %v", dryRun, ref)
	}
	return resp, c.Warnings
}

func countWarnings(warns []string, want string) int {
	n := 0
	for _, w := range warns {
		if strings.Contains(w, want) {
			n++
		}
	}
	return n
}

func TestUnknownCategoryWarnsNull(t *testing.T) {
	resp, warns := runBadCategory(t, "local-badcat", false)
	if n := countWarnings(warns, `unknown category "sec"`); n != 1 {
		t.Errorf("unknown-category warnings = %d, want exactly one: %v", n, warns)
	}
	entries := storeEntries(t, "local-badcat")
	if len(entries) != 1 {
		t.Fatalf("findings = %d, want 1", len(entries))
	}
	if v, ok := entries[0]["category"]; !ok || v != nil {
		t.Errorf("entry category = %#v (present=%v), want stored null", entries[0]["category"], ok)
	}
	if resp.Data.Items[0].Sig == "" {
		t.Error("recorded item lost its sig")
	}
}

func TestUnknownCategoryWarnsNullDryRun(t *testing.T) {
	resp, warns := runBadCategory(t, "local-badcat-dry", true)
	if n := countWarnings(warns, `unknown category "sec"`); n != 1 {
		t.Errorf("unknown-category warnings = %d, want exactly one: %v", n, warns)
	}
	if len(resp.Data.ItemsRaw) != 1 {
		t.Fatalf("dryRun items = %d, want 1", len(resp.Data.ItemsRaw))
	}
}

func TestNonStringCategory(t *testing.T) {
	writeStoreBundle(t, "local-numcat", categoryReview(t, `3`))
	c := &testkit.Collector{}
	if _, ref := recordcore.Run(context.Background(), recordRequest(t, c, "local-numcat")); ref != nil {
		t.Fatalf("Run refusal: %v", ref)
	}
	entries := storeEntries(t, "local-numcat")
	if len(entries) != 1 {
		t.Fatalf("findings = %d, want 1", len(entries))
	}
	if v, ok := entries[0]["category"]; !ok || v != nil {
		t.Errorf("entry category = %#v (present=%v), want stored null", entries[0]["category"], ok)
	}
	if !hasWarning(c.Warnings, "storing null") {
		t.Errorf("warnings = %v, want the store-null warning", c.Warnings)
	}
}

func TestFalseCategoryWarnsOnceStoresNull(t *testing.T) {
	checkFalseCategory(t, "local-falsecat", false)
	entries := storeEntries(t, "local-falsecat")
	if len(entries) != 1 {
		t.Fatalf("findings = %d, want 1", len(entries))
	}
	if v, ok := entries[0]["category"]; !ok || v != nil {
		t.Errorf("entry category = %#v (present=%v), want stored null", v, ok)
	}
}

func TestFalseCategoryWarnsOnceDryRun(t *testing.T) {
	checkFalseCategory(t, "local-falsecat-dry", true)
}

func checkFalseCategory(t *testing.T, slug string, dryRun bool) {
	t.Helper()
	writeStoreBundle(t, slug, categoryReview(t, `false`))
	c := &testkit.Collector{}
	req := recordRequest(t, c, slug)
	req.DryRun = dryRun
	resp, ref := recordcore.Run(context.Background(), req)
	if ref != nil {
		t.Fatalf("dryRun=%v Run refusal: %v", dryRun, ref)
	}
	if n := countWarnings(c.Warnings, "category must be a string or null"); n != 1 {
		t.Errorf("dryRun=%v false-category warnings = %d, want exactly one: %v", dryRun, n, c.Warnings)
	}
	if len(resp.Data.Items) != 1 {
		t.Fatalf("dryRun=%v items = %d, want 1", dryRun, len(resp.Data.Items))
	}
}

func TestFalseCategoryStrictRefuses(t *testing.T) {
	writeStoreBundle(t, "local-falsecat-strict", categoryReview(t, `false`))
	c := &testkit.Collector{}
	dreq := recordRequest(t, c, "local-falsecat-strict")
	dreq.DryRun = true
	if _, ref := recordcore.Run(context.Background(), dreq); ref != nil {
		t.Fatalf("default Run refusal: %v", ref)
	}
	sreq := recordRequest(t, &testkit.Collector{}, "local-falsecat-strict")
	sreq.DryRun = true
	sreq.Strict = true
	_, ref := recordcore.Run(context.Background(), sreq)
	if ref == nil || ref.Code != "bad-review-input" {
		t.Fatalf("strict refusal = %+v, want bad-review-input", ref)
	}
	if !strictPromoted(ref.Problems, core.ProblemCodeWrongType) {
		t.Errorf("strict problems = %+v, want the category wrong-type as an error", ref.Problems)
	}
}

func TestCategoryPreservedAndClearedOnRepost(t *testing.T) {
	writeStoreBundle(t, "local-repost", categoryReview(t, `"security"`))
	if _, ref := recordcore.Run(context.Background(), recordRequest(t, &testkit.Collector{}, "local-repost")); ref != nil {
		t.Fatalf("first Run refusal: %v", ref)
	}
	testkit.WriteFile(t, ".verdict/state/local-repost/review.json", categoryReview(t, "absent"))
	if _, ref := recordcore.Run(context.Background(), recordRequest(t, &testkit.Collector{}, "local-repost")); ref != nil {
		t.Fatalf("absent re-post refusal: %v", ref)
	}
	if got := storeEntries(t, "local-repost")[0]["category"]; got != "security" {
		t.Errorf("absent re-post category = %#v, want the preserved label", got)
	}
	testkit.WriteFile(t, ".verdict/state/local-repost/review.json", categoryReview(t, `null`))
	if _, ref := recordcore.Run(context.Background(), recordRequest(t, &testkit.Collector{}, "local-repost")); ref != nil {
		t.Fatalf("explicit-null re-post refusal: %v", ref)
	}
	cleared := storeEntries(t, "local-repost")[0]
	if v, ok := cleared["category"]; !ok || v != nil {
		t.Errorf("explicit-null re-post category = %#v (present=%v), want cleared null", v, ok)
	}
}

func TestSummaryHeadingDoesNotCreateSectionEntry(t *testing.T) {
	review := `{"schema_version":"1","body":"` + storeBody + `\n\n### Watch\n\nProse under the watch heading.",` +
		`"approved":false,"comments":[]}`
	writeStoreBundle(t, "local-seccat", review)
	if _, ref := recordcore.Run(context.Background(), recordRequest(t, &testkit.Collector{}, "local-seccat")); ref != nil {
		t.Fatalf("Run refusal: %v", ref)
	}
	entries := storeEntries(t, "local-seccat")
	if len(entries) != 0 {
		t.Fatalf("findings = %d, want 0 (headings in summary are never scraped into findings.json)", len(entries))
	}
}

func TestCategoryCheckerWarnsNeverRefuses(t *testing.T) {
	review := checkReview(`,"findings":[` + checkComment(`,"category":"sec"`) + `,` +
		checkComment(`,"category":3`) + `]`)
	result := recordcore.CheckReview(testenv.FindingsBytes([]byte(review)), checkDiff)
	if result.Errors != 0 {
		t.Fatalf("errors = %d, want none: %+v", result.Errors, result.Problems)
	}
	unknown, wrongType := scanCategoryProblems(t, result.Problems)
	if !unknown || !wrongType {
		t.Errorf("category problems = %+v, want one bad-enum and one wrong-type warning", result.Problems)
	}
}

func scanCategoryProblems(t *testing.T, problems []core.Problem) (unknown, wrongType bool) {
	t.Helper()
	for _, p := range problems {
		if !strings.HasSuffix(p.Path, ".category") {
			continue
		}
		if p.Level != core.ProblemLevelWarning {
			t.Errorf("category problem level = %q, want warning: %+v", p.Level, p)
		}
		switch p.Code {
		case core.ProblemCodeBadEnum:
			unknown = true
		case core.ProblemCodeWrongType:
			wrongType = true
		}
	}
	return unknown, wrongType
}
