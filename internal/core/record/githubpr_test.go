package recordcore_test

import (
	"os"
	"strings"
	"testing"

	recordcore "github.com/stainless-code/verdict/internal/core/record"
	"github.com/stainless-code/verdict/internal/testkit"
)

// githubBundle is a PR bundle as a GitHub fetch leaves it: PR.json is the
// host's own record, which names no provider.
func githubBundle(t *testing.T, prJSON string) {
	t.Helper()
	t.Chdir(t.TempDir())
	testkit.WriteFile(t, ".verdict/state/5101/PR.json", prJSON)
	testkit.WriteFile(t, ".verdict/state/5101/full.diff", "diff --git a/notes.txt b/notes.txt\nindex 1111111..2222222 100644\n"+
		"--- a/notes.txt\n+++ b/notes.txt\n@@ -1,3 +1,3 @@\n top\n-old line\n+new line\n bottom\n")
	testkit.WriteFile(t, ".verdict/state/5101/review.json", reviewJSON(""))
}

// TestRecordGitHubPRBundle proves a report-only review of a GitHub PR is
// checked and stored locally: the dry run writes nothing, the record writes the
// store and the receipt bound to the fetched head, and no post receipt appears.
func TestRecordGitHubPRBundle(t *testing.T) {
	githubBundle(t, `{"number":5101,"state":"OPEN","headRefOid":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",`+
		`"baseRefOid":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}`)
	req := recordRequest(t, &testkit.Collector{}, "5101")
	req.DryRun = true
	if _, ref := recordcore.Run(t.Context(), req); ref != nil {
		t.Fatalf("dry run refusal: %v", ref)
	}
	assertNotWritten(t, "findings.json")
	req.DryRun = false
	resp, ref := recordcore.Run(t.Context(), req)
	if ref != nil {
		t.Fatalf("record refusal: %v", ref)
	}
	if resp.Data == nil || resp.Data.Findings.Open != 1 {
		t.Fatalf("record data = %+v, want one open finding", resp.Data)
	}
	receipt, err := os.ReadFile(".verdict/state/5101/record.json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(receipt), `"head": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"`) {
		t.Errorf("record.json is not bound to the fetched head:\n%s", receipt)
	}
	assertNotWritten(t, "post.json")
}

func assertNotWritten(t *testing.T, name string) {
	t.Helper()
	if _, err := os.Stat(".verdict/state/5101/" + name); !os.IsNotExist(err) {
		t.Errorf("record wrote %s (stat err = %v)", name, err)
	}
}

// TestRecordRefusesAPRRecordWithoutAHead proves a PR.json that is neither a
// provider record nor a GitHub one still refuses: nothing says what was read.
func TestRecordRefusesAPRRecordWithoutAHead(t *testing.T) {
	githubBundle(t, `{"state":"OPEN"}`)
	req := recordRequest(t, &testkit.Collector{}, "5101")
	if _, ref := recordcore.Run(t.Context(), req); ref == nil || ref.Code != "not-local" {
		t.Fatalf("record = %+v, want not-local", ref)
	}
}
