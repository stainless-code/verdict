package provenance_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/provenance"
)

func writeBundle(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for rel, content := range files {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestReviewBasisCounts(t *testing.T) {
	review := jq.NewObj("findings", []any{
		jq.NewObj("rigor", "walked", "kb", []any{"r1"}),
		jq.NewObj("rigor", "said", "kb", []any{"r1", "r2"}),
		jq.NewObj("rigor", "bogus"),
	})
	fresh := func(kb []any) any {
		return jq.NewObj("kb", kb, "history", []any{
			jq.NewObj("at", "now", "event", "reported"),
		})
	}
	carried := jq.NewObj("kb", []any{"old-rule"}, "history", []any{
		jq.NewObj("at", "earlier", "event", "reported"),
	})
	entries := []any{fresh([]any{"r1"}), fresh([]any{"r1", "r2"}), fresh([]any{}), carried}
	if got := provenance.ReviewBasisCounts(review, entries, "now"); got != "0 0 1 1 1 2 0" {
		t.Errorf("ReviewBasisCounts = %q; want walked+said with 2 stored cites", got)
	}
	if got := provenance.ReviewBasisCounts(review, nil, "now"); got != "0 0 1 1 1 0 0" {
		t.Errorf("ReviewBasisCounts without entries = %q; want no cites", got)
	}
}

func TestStripFooter(t *testing.T) {
	body := "> ✅ done\n\n---\n\n<!-- verdict-footer -->\n> receipt\n"
	if got := provenance.StripFooter(body); got != "> ✅ done" {
		t.Errorf("StripFooter() = %q; want body without the machine block", got)
	}
	plain := "> ✅ done\n\nSome prose."
	if got := provenance.StripFooter(plain); got != plain {
		t.Errorf("StripFooter() = %q; want untouched prose", got)
	}
}

func TestStripFooterKeepsReceipt(t *testing.T) {
	body := "> ✅ done\n\n> verdict `abc1234` old receipt\n"
	if got := provenance.StripFooter(body); got != "> ✅ done\n\n> verdict `abc1234` old receipt" {
		t.Errorf("StripFooter() = %q; want the agent receipt kept", got)
	}
}

func TestHeadShortDirty(t *testing.T) {
	refDir := writeBundle(t, map[string]string{
		"source.json": `{"head_ref":"work"}`,
	})
	if got := provenance.HeadShort(refDir); got != "unknown" {
		t.Errorf("HeadShort(branch only) = %q; want unknown", got)
	}
	boolDir := writeBundle(t, map[string]string{"source.json": `{"dirty":true}`})
	if got := provenance.HeadShort(boolDir); got != "dirty" {
		t.Errorf("HeadShort(bool dirty) = %q; want dirty", got)
	}
	strDir := writeBundle(t, map[string]string{"source.json": `{"dirty":"true"}`})
	if got := provenance.HeadShort(strDir); got != "dirty" {
		t.Errorf("HeadShort(string dirty) = %q; want dirty", got)
	}
	shaDir := writeBundle(t, map[string]string{"source.json": `{"head_sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`})
	if got := provenance.HeadShort(shaDir); got != "aaaaaaa" {
		t.Errorf("HeadShort(sha) = %q; want aaaaaaa", got)
	}
	unknownDir := writeBundle(t, map[string]string{"source.json": `{}`})
	if got := provenance.HeadShort(unknownDir); got != "unknown" {
		t.Errorf("HeadShort(empty) = %q; want unknown", got)
	}
}

func TestEvidenceLinkable(t *testing.T) {
	local := writeBundle(t, map[string]string{"source.json": `{}`})
	if got := provenance.EvidenceLinkable(local, "aaaaaaa"); got != "false" {
		t.Errorf("EvidenceLinkable(local) = %q; want false", got)
	}
	gh := writeBundle(t, map[string]string{
		"PR.json": `{"headRefOid":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`,
	})
	if got := provenance.EvidenceLinkable(gh, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"); got != "true" {
		t.Errorf("EvidenceLinkable(github) = %q; want true", got)
	}
	if got := provenance.EvidenceLinkable(gh, ""); got != "false" {
		t.Errorf("EvidenceLinkable(empty sha) = %q; want false", got)
	}
	other := writeBundle(t, map[string]string{
		"PR.json": `{"provider":"gitlab","head_sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`,
	})
	if got := provenance.EvidenceLinkable(other, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"); got != "false" {
		t.Errorf("EvidenceLinkable(gitlab) = %q; want false", got)
	}
}

func TestValidateEvidenceLinks(t *testing.T) {
	sha := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	ok := "see https://x/blob/aaaaaaa/p#L1 here sir"
	if warns := provenance.ValidateEvidenceLinks(ok, sha, "true"); len(warns) != 0 {
		t.Errorf("matching blob warns = %v; want none", warns)
	}
	bad := "see https://x/blob/bbbbbbb/p#L1 here sir"
	if warns := provenance.ValidateEvidenceLinks(bad, sha, "true"); len(warns) != 1 {
		t.Errorf("mismatched blob warns = %v; want one warning", warns)
	}
	if warns := provenance.ValidateEvidenceLinks(bad, sha, "false"); len(warns) != 1 {
		t.Errorf("non-github blob warns = %v; want one warning", warns)
	}
}

func TestFileCount(t *testing.T) {
	dir := writeBundle(t, map[string]string{
		"full.diff": "diff --git a/a b/a\n--- a/a\n+++ b/a\n@@ -1 +1 @@\n-x\n+y\ndiff --git a/b b/b\n--- a/b\n+++ b/b\n@@ -1 +1 @@\n-x\n+y\n",
	})
	if got := provenance.FileCount(dir); got != "2 files" {
		t.Errorf("FileCount() = %q; want 2 files", got)
	}
	empty := writeBundle(t, map[string]string{})
	if got := provenance.FileCount(empty); got != "files unrecorded" {
		t.Errorf("FileCount() = %q; want files unrecorded", got)
	}
}

func TestLinkedVersionPreference(t *testing.T) {
	dir := writeBundle(t, map[string]string{"package.json": `{"version":"0.3.1"}`})
	if got := provenance.ToolVersion(dir); got != "0.3.1" {
		t.Fatalf("ToolVersion(file) = %q; want 0.3.1", got)
	}
	provenance.SetBuildVersion("1.2.3")
	defer provenance.SetBuildVersion("")
	if got := provenance.ToolVersion(dir); got != "1.2.3" {
		t.Errorf("ToolVersion(linked) = %q; want 1.2.3", got)
	}
	if got := provenance.ToolVersion(filepath.Join(dir, "missing")); got != "1.2.3" {
		t.Errorf("ToolVersion(linked, no checkout) = %q; want 1.2.3", got)
	}
}

func TestToolVersionDegrade(t *testing.T) {
	dir := writeBundle(t, map[string]string{})
	if got := provenance.ToolVersion(filepath.Join(dir, "missing")); got != core.VersionUnknown {
		t.Errorf("ToolVersion(no metadata) = %q; want %q", got, core.VersionUnknown)
	}
}

func TestPromptsHashIgnoresDiskLayouts(t *testing.T) {
	dir := writeBundle(t, map[string]string{
		"PROCEDURE.md":                  "flat decoy",
		"prompts/system.md":             "flat system decoy",
		"procedure/PROCEDURE.md":        "nested decoy",
		"procedure/prompts/system.md":   "nested system decoy",
		"procedure/prompts/review.md":   "nested review decoy",
		"procedure/prompts/diagrams.md": "nested diagrams decoy",
		"procedure/prompts/verifier.md": "nested verifier decoy",
		"procedure/prompts/validate.md": "nested validate decoy",
	})
	t.Chdir(dir)
	const want = "ab3effe8071c9005ba1cb9a26bdb450b962351ec11692607c2529540a88c3efb"
	if got := provenance.PromptsHash(); got != want {
		t.Errorf("PromptsHash = %s, want the embedded set %s", got, want)
	}
}

func TestApplyBasisLine(t *testing.T) {
	const expected = "0 0 0 1 0 0 0"
	checkMatchingBasis(t, expected)
	checkReplacedBasis(t, expected)
	checkInsertedBasis(t, expected)
}

func checkMatchingBasis(t *testing.T, expected string) {
	t.Helper()
	body := "> Basis: " + expected + "\n> body"
	if got := provenance.ApplyBasisLine(expected, body); got != body {
		t.Errorf("matching line changed: %q", got)
	}
}

func checkReplacedBasis(t *testing.T, expected string) {
	t.Helper()
	got := provenance.ApplyBasisLine(expected, "> Confidence: 3/5\n> Basis: 9 9 9 9 9 9 9\n> body")
	if got != "> Confidence: 3/5\n> Basis: "+expected+"\n> body" {
		t.Errorf("mismatch body = %q", got)
	}
}

func checkInsertedBasis(t *testing.T, expected string) {
	t.Helper()
	got := provenance.ApplyBasisLine(expected, "> ✅ body")
	if got != "> ✅ body\n> Basis: "+expected {
		t.Errorf("missing body = %q", got)
	}
}

func TestApplyBasisLineSkipsFencedBasis(t *testing.T) {
	t.Parallel()
	const expected = "0 0 0 1 0 0 0"
	for name, body := range map[string]string{
		"bare-fence":   "> ✅ Reviewed.\n\n```\n> Basis: 9 9 9 9 9 9 9\n```",
		"quoted-fence": "> ✅ Reviewed.\n> ```\n> Basis: 9 9 9 9 9 9 9\n> ```\n> Tail",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			checkInsertedFencedBasis(t, expected, body)
		})
	}
}

func checkInsertedFencedBasis(t *testing.T, expected, body string) {
	t.Helper()
	got := provenance.ApplyBasisLine(expected, body)
	if !strings.Contains(got, "> Basis: "+expected) {
		t.Errorf("computed line missing:\n%s", got)
	}
	if !strings.Contains(got, "> Basis: 9 9 9 9 9 9 9") {
		t.Errorf("fenced example rewritten:\n%s", got)
	}
}

func TestApplyBasisLineInsertsBlankBeforeHeading(t *testing.T) {
	t.Parallel()
	const expected = "0 0 0 1 0 0 0"
	got := provenance.ApplyBasisLine(expected, "> ✅ Reviewed.\n## Summary")
	if want := "> ✅ Reviewed.\n> Basis: " + expected + "\n\n## Summary"; got != want {
		t.Errorf("body = %q, want %q", got, want)
	}
}

func TestApplyBasisLineSkipsPlainBody(t *testing.T) {
	t.Parallel()
	const body = "A plain review body with no quote lead.\n\n## Summary\nReviewed."
	if got := provenance.ApplyBasisLine("0 0 0 1 0 0 0", body); got != body {
		t.Fatalf("plain body = %q; want unchanged", got)
	}
}

func TestPlainBasisBelowConfidence(t *testing.T) {
	const body = "> Confidence: 3/5\nBasis: 0 0 0 1 0 0 0\n\n## Summary\nReviewed."
	if got := provenance.ApplyBasisLine("0 0 0 1 0 0 0", body); got != body {
		t.Fatalf("plain Basis = %q; want unchanged body", got)
	}
}

const recordedBundlePromptsHash = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func TestBundleProvenancePrefersRecordedPromptsHash(t *testing.T) {
	dir := writeBundle(t, nil)
	assertBundlePromptsHash(t, dir, provenance.PromptsHash(), "bundle without provenance.json")

	if err := os.WriteFile(filepath.Join(dir, provenance.ReceiptFile),
		[]byte(`{"schema_version":"1","prompts_hash":"`+recordedBundlePromptsHash+`"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	assertBundlePromptsHash(t, dir, recordedBundlePromptsHash, "bundle with a recorded prompts_hash")
}

func assertBundlePromptsHash(t *testing.T, dir, want, label string) {
	t.Helper()
	doc, err := jq.DecodeOrdered([]byte(provenance.BundleProvenance(t.TempDir(), dir)))
	if err != nil {
		t.Fatalf("%s: decode triple: %v", label, err)
	}
	obj, ok := doc.(*jq.Obj)
	if !ok || obj == nil {
		t.Fatalf("%s: triple is not an object", label)
	}
	v, _ := obj.Get("prompts_hash")
	if got := jq.StrOf(v); got != want {
		t.Fatalf("%s: prompts_hash = %q, want %q", label, got, want)
	}
}
