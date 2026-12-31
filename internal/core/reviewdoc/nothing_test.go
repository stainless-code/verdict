package reviewdoc_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/reviewdoc"
	"github.com/stainless-code/verdict/internal/jq"
)

// The body of a change with only excluded files names none as reviewed and
// calls nothing good.
func TestBodyOfAChangeNobodyLookedAt(t *testing.T) {
	const summary = "Nothing was reviewed: every changed file is excluded from review."
	dir := t.TempDir()
	writeAll(t, dir, map[string]string{
		"full.diff":     "",
		"full.raw.diff": "diff --git a/vendor/x/a.go b/vendor/x/a.go\n",
		"excluded.json": `{"excluded":[{"path":"vendor/x/a.go"}]}`,
		"PR.json": `{"headRefOid":"` + testHeadFull + `","commits":[{"oid":"` + testHeadFull + `","messageHeadline":"Vendor x"}],` +
			`"files":[{"path":"vendor/x/a.go","additions":1}]}`,
	})
	in := &reviewdoc.RenderInput{
		Review:     jq.NewObj("summary", summary, "findings", []any{}),
		Approval:   &core.ApprovalReceipt{Approved: true, Reason: "clean"},
		BundleMeta: reviewdoc.LoadBundleMeta(dir, testHeadFull),
	}
	got := reviewdoc.Render(in)
	if !strings.HasPrefix(got, summary) || !strings.Contains(got, "- Files reviewed: 0\n") {
		t.Errorf("the body does not begin with what happened:\n%s", got)
	}
	saysNone(t, got, "No new issues found", "What we checked", "vendor/x/a.go", "Reviewed commits", "Basis:")
	in.Approval = &core.ApprovalReceipt{Reason: "a requirement is unmet"}
	if got := reviewdoc.Render(in); !strings.Contains(got, "Decision: withheld") || strings.HasPrefix(got, summary) {
		t.Errorf("a withheld approval lost its lead:\n%s", got)
	}
}

func writeAll(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func saysNone(t *testing.T, body string, claims ...string) {
	t.Helper()
	for _, claim := range claims {
		if strings.Contains(body, claim) {
			t.Errorf("the body says %q:\n%s", claim, body)
		}
	}
}
