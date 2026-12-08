package recordcore_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	recordcore "github.com/stainless-code/verdict/internal/core/record"
	"github.com/stainless-code/verdict/internal/testkit"
)

// swapProgress rewrites bundle inputs on the first human line, which the merge
// prints after it has decided and before record.json is written.
type swapProgress struct {
	core.Progress
	swap func()
}

func (p *swapProgress) Human(line string) {
	if p.swap != nil {
		p.swap()
		p.swap = nil
	}
	p.Progress.Human(line)
}

// TestRecordHashesTheBytesItDecidedFrom proves record.json is bound to the
// review and diff the decision came from: a file replaced mid-run must leave
// post refusing record-stale, never carrying the old approval to new bytes.
func TestRecordHashesTheBytesItDecidedFrom(t *testing.T) {
	githubBundle(t, `{"number":5101,"state":"OPEN","headRefOid":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",`+
		`"baseRefOid":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}`)
	const bundle = ".verdict/state/5101/"
	read := func(name string) []byte {
		raw, err := os.ReadFile(bundle + name)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	digest := func(raw []byte) string {
		sum := sha256.Sum256(raw)
		return hex.EncodeToString(sum[:])
	}
	review, diff := digest(read("review.json")), digest(read("full.diff"))
	req := recordRequest(t, &testkit.Collector{}, "5101")
	swapped := false
	req.Progress = &swapProgress{Progress: req.Progress, swap: func() {
		swapped = true
		testkit.WriteFile(t, bundle+"review.json", `{"schema_version":"1","body":"> Replaced mid-run.","comments":[]}`)
		testkit.WriteFile(t, bundle+"full.diff", "replaced mid-run\n")
	}}
	if _, ref := recordcore.Run(t.Context(), req); ref != nil {
		t.Fatalf("record refusal: %v", ref)
	}
	if !swapped {
		t.Fatal("the inputs were never replaced, so this test proved nothing")
	}
	var receipt struct {
		ReviewSHA256 string `json:"review_sha256"`
		DiffSHA256   string `json:"diff_sha256"`
	}
	if err := json.Unmarshal(read("record.json"), &receipt); err != nil {
		t.Fatal(err)
	}
	if receipt.ReviewSHA256 != review {
		t.Errorf("review_sha256 = %s, want %s (the bytes the decision read)", receipt.ReviewSHA256, review)
	}
	if receipt.DiffSHA256 != diff {
		t.Errorf("diff_sha256 = %s, want %s (the bytes the evidence pass read)", receipt.DiffSHA256, diff)
	}
}
