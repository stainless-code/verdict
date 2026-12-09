package calibratecore

import (
	"os"
	"testing"

	threadscore "github.com/stainless-code/verdict/internal/core/threads"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
)

func withheldEntry(t *testing.T) any {
	t.Helper()
	raw, err := os.ReadFile("../report/testdata/withheld.json")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := jq.DecodeOrdered(raw)
	if err != nil {
		t.Fatal(err)
	}
	entries, ok := doc.([]any)
	if !ok || len(entries) != 1 {
		t.Fatal("fixture requires one finding")
	}
	return entries[0]
}

func TestWithheldCalibrationStaysUnknown(t *testing.T) {
	entry := withheldEntry(t)
	// A thread that would match, so only the withheld check keeps it unknown.
	root := rootComment{path: readcommon.FieldOf(entry, "path"), body: postedBody(entry), own: true}
	if sig := jq.StrOf(entrySig(entry)); sig != "" {
		root.body = threadscore.FindingMarker(sig)
	}
	host := liveHost{root: func(any) (rootComment, bool) { return root, true }, resolved: func(any) bool { return true }}
	out := joinOne(entry, []any{jq.NewObj()}, []any{jq.NewObj("filename", "notes.txt")}, host)
	if out.result != outcomeUnknown {
		t.Fatalf("outcome = %q; want unknown", out.result)
	}
	p := countPrecision([]outcome{out})
	if p.judged != 0 || p.fixed != 0 || p.unknown != 1 {
		t.Fatalf("precision = %+v", p)
	}
}
