package reportcore_test

import (
	"context"
	"reflect"
	"strings"
	"testing"

	reportcore "github.com/stainless-code/verdict/internal/core/report"
)

func categoryFinding(sig, severity, cat string) string {
	return `{"kind":"inline","path":"notes.txt","side":"RIGHT","line":2,` +
		`"anchored":true,"body":"Usable body here with enough substance.","suggestion":null,` +
		`"inBounds":true,"rigor":"walked","severity":` + severity + `,"category":` + cat + `,` +
		`"sig":"` + sig + `","sig_version":"1",` +
		`"firstSeen":"aaaaaaa","lastSeen":"aaaaaaa","status":"open",` +
		`"rationale":"","history":[]}`
}

const (
	catSigSecurity = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	catSigStyle    = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	catSigUntagged = "cccccccccccccccccccccccccccccccccccccccc"
)

func wantCategoryCounts() map[string]int {
	return map[string]int{
		"logic": 0, "edge-case": 0, "security": 1, "performance": 0,
		"accidental-commit": 0, "style": 1, "docs": 0, "other": 0, "untagged": 1,
	}
}

func checkCategoryCounts(t *testing.T, resp *reportcore.Response) {
	t.Helper()
	if !reflect.DeepEqual(resp.Data.Counts.ByCategory, wantCategoryCounts()) {
		t.Errorf("by_category = %v, want %v", resp.Data.Counts.ByCategory, wantCategoryCounts())
	}
}

func categoryStore() string {
	return "[" + strings.Join([]string{
		categoryFinding(catSigSecurity, `"critical"`, `"security"`),
		categoryFinding(catSigStyle, `"informational"`, `"style"`),
		categoryFinding(catSigUntagged, `"important"`, `null`),
	}, ",") + "]"
}

func TestReportCategoryFilter(t *testing.T) {
	req := fixture(t, categoryStore())
	resp, ref := reportcore.Run(context.Background(), &reportcore.Request{
		ReadRequest: req,
		Flags:       reportcore.Flags{Category: "security"},
	})
	if ref != nil {
		t.Fatalf("Run refusal: %v", ref)
	}
	checkFilteredItems(t, resp)

	if resp.Data.Filters.Category == nil || *resp.Data.Filters.Category != "security" {
		t.Errorf("filters.category = %+v, want security", resp.Data.Filters)
	}
	checkCategoryCounts(t, resp)
}

func TestReportByCategoryKeys(t *testing.T) {
	req := fixture(t, categoryStore())
	resp, ref := reportcore.Run(context.Background(), &reportcore.Request{ReadRequest: req})
	if ref != nil {
		t.Fatalf("Run refusal: %v", ref)
	}
	if resp.Data.Filters.Category != nil {
		t.Errorf("filters.category = %v, want null without a filter", *resp.Data.Filters.Category)
	}
	wantLine := "by category: security 1, style 1, untagged 1"
	found := false
	for _, line := range resp.Human {
		if line == wantLine {
			found = true
		}
	}
	if !found {
		t.Errorf("human = %v, want the group line %q", resp.Human, wantLine)
	}
	checkCategoryCounts(t, resp)
}

func TestReportCheckCategoryGate(t *testing.T) {
	for _, tc := range []struct {
		name     string
		category string
		failed   bool
	}{
		{"security-critical-fails", "security", true},
		{"style-below-tier-passes", "style", false},
		{"untagged-below-tier-passes", "logic", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runCategoryGate(t, tc.category, tc.failed)
		})
	}
}

func runCategoryGate(t *testing.T, category string, failed bool) {
	t.Helper()
	req := fixture(t, categoryStore())
	resp, ref := reportcore.Run(context.Background(), &reportcore.Request{
		ReadRequest: req,
		Flags:       reportcore.Flags{Check: "critical", Category: category, Live: "skip"},
	})
	if ref != nil {
		t.Fatalf("Run refusal: %v", ref)
	}
	if resp.GateFailed != failed {
		t.Errorf("GateFailed = %v, want %v", resp.GateFailed, failed)
	}
	if detail := dimOf(t, resp, "findings").Detail; !strings.Contains(detail+":", " in "+category+":") {
		t.Errorf("findings detail = %q, want the category %q named", detail, category)
	}
}

func TestReportBadCategoryRefusal(t *testing.T) {
	req := fixture(t, categoryStore())
	_, ref := reportcore.Run(context.Background(), &reportcore.Request{
		ReadRequest: req,
		Flags:       reportcore.Flags{Category: "securty", Check: "important", Live: "skip"},
	})
	if ref == nil {
		t.Fatal("Run with Category securty refused nothing, want bad-category")
	}
	if ref.Code != "bad-category" {
		t.Errorf("refusal code = %q, want bad-category", ref.Code)
	}
}

func eligibilityFinding(sig, anchored, rigor string) string {
	return `{"kind":"inline","path":"notes.txt","side":"RIGHT","line":2,` +
		`"anchored":` + anchored + `,"body":"Usable body here with enough substance.","suggestion":null,` +
		`"inBounds":true,"rigor":` + rigor + `,"severity":"important","category":"security",` +
		`"sig":"` + sig + `","sig_version":"1",` +
		`"firstSeen":"aaaaaaa","lastSeen":"aaaaaaa","status":"open",` +
		`"rationale":"","history":[]}`
}

func runEligibilityGate(t *testing.T, store string) bool {
	t.Helper()
	req := fixture(t, store)
	resp, ref := reportcore.Run(context.Background(), &reportcore.Request{
		ReadRequest: req,
		Flags:       reportcore.Flags{Check: "important", Category: "security", Live: "skip"},
	})
	if ref != nil {
		t.Fatalf("Run refusal: %v", ref)
	}
	return resp.GateFailed
}

func TestReportCategoryGateEligibility(t *testing.T) {
	for _, tc := range []struct {
		name     string
		anchored string
		rigor    string
		failed   bool
	}{
		{"anchored-said-fails", "true", `"said"`, true},
		{"anchored-walked-fails", "true", `"walked"`, true},
		{"anchored-ran-fails", "true", `"ran"`, true},
		{"unanchored-said-passes", "false", `"said"`, false},
		{"anchored-null-rigor-passes", "true", `null`, false},
		{"anchored-unknown-rigor-passes", "true", `"maybe"`, false},
		{"anchored-number-rigor-passes", "true", `3`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := "[" + eligibilityFinding("dddddddddddddddddddddddddddddddddddddddd", tc.anchored, tc.rigor) + "]"
			if got := runEligibilityGate(t, store); got != tc.failed {
				t.Errorf("GateFailed = %v, want %v (anchored=%s rigor=%s)",
					got, tc.failed, tc.anchored, tc.rigor)
			}
		})
	}
}

func TestReportBaselineGateIgnoresEligibility(t *testing.T) {
	store := "[" + eligibilityFinding("dddddddddddddddddddddddddddddddddddddddd", "false", `"said"`) + "]"
	req := fixture(t, store)
	resp, ref := reportcore.Run(context.Background(), &reportcore.Request{
		ReadRequest: req,
		Flags:       reportcore.Flags{Check: "important", Live: "skip"},
	})
	if ref != nil {
		t.Fatalf("Run refusal: %v", ref)
	}
	if !resp.GateFailed {
		t.Error("baseline GateFailed = false, want true: the unanchored said finding still counts without a category")
	}
}

func TestReportSarifCategory(t *testing.T) {
	req := fixture(t, categoryStore())
	resp, ref := reportcore.Run(context.Background(), &reportcore.Request{
		ReadRequest: req,
		Flags:       reportcore.Flags{Sarif: "report.sarif"},
	})
	if ref != nil {
		t.Fatalf("Run refusal: %v", ref)
	}
	if resp.Sarif == nil {
		t.Fatal("no SARIF artifact returned")
	}
	doc := string(resp.Sarif.Content)
	if !strings.Contains(doc, `"category": "security"`) {
		t.Errorf("SARIF has no security category property:\n%s", doc)
	}
	if !strings.Contains(doc, `"category": null`) {
		t.Errorf("SARIF has no null category property for the untagged finding:\n%s", doc)
	}
	if !strings.Contains(doc, `"ruleId": "verdict/inline"`) {
		t.Errorf("SARIF changed the rule id:\n%s", doc)
	}
}

func checkFilteredItems(t *testing.T, resp *reportcore.Response) {
	t.Helper()
	if len(resp.Data.Items) != 1 {
		t.Fatalf("items = %d, want only the security finding", len(resp.Data.Items))
	}
	if got := resp.Data.Items[0].Sig; got != catSigSecurity {
		t.Errorf("item sig = %s, want the security finding", got)
	}
	for _, line := range resp.Human {
		if strings.HasPrefix(line, "by category:") {
			t.Errorf("filtered human prints the group line: %q", line)
		}
	}
}
