package provenance

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/testkit/mdoracle"
)

// TestStoredTextStaysInertInProvenanceLines puts live Markdown into the
// receipts the footer, the inputs line, and the prior-review link read.
func TestStoredTextStaysInertInProvenanceLines(t *testing.T) {
	t.Parallel()
	for _, value := range mdoracle.Poisons() {
		receipt := &core.ProvenanceReceipt{}
		mdoracle.Fill(receipt, value)
		// The line cuts each value to a few characters, so the marker need
		// not survive; the cut is what unpairs a code span.
		mdoracle.Check(t, "inputs line", value, inputsFooterLine(receipt))

		for _, url := range []string{value, "https://host.test/o/r/pull/1"} {
			sweepBundle(t, value, url)
		}
	}
}

// sweepBundle reads one bundle whose records hold value and name url.
func sweepBundle(t *testing.T, value, url string) {
	t.Helper()
	dir := t.TempDir()
	writeDoc(t, dir, "PR.json", map[string]any{"headRefOid": value, "url": url})
	writeDoc(t, dir, "post.json", map[string]any{
		"head": "other", "review": map[string]any{"id": value, "html_url": url},
	})
	writeDoc(t, dir, "cost.json", map[string]any{
		"effort": value, "models": []any{map[string]any{"name": value, "in": 1, "out": 1}},
	})
	link := ReviewLink(dir)
	mdoracle.Check(t, "review link", value, link)
	mdoracle.Reached(t, "review link", link)

	footer, err := RenderFooter(&FooterOpts{
		Dir: dir, PublishFooter: core.FlagOn, PublishAttribution: core.AttributionFull,
		PublishAttributionText: "{model} {head_sha_short} {tier} {cost}",
	})
	if err != nil {
		t.Fatal(err)
	}
	mdoracle.Check(t, "footer", value, footer)
	mdoracle.Reached(t, "footer", footer)

	// With no url on record the base is built from the repository.
	unrecorded := t.TempDir()
	writeDoc(t, unrecorded, "PR.json", map[string]any{"headRefOid": value})
	for _, bundle := range []string{dir, unrecorded} {
		mdoracle.Check(t, "evidence base", value, "[ev-1]: "+EvidenceBaseURL(bundle, value)+"/blob/x")
	}
}

func writeDoc(t *testing.T, dir, name string, doc any) {
	t.Helper()
	raw, err := jq.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}
