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
	root := threadscore.Live{Path: jq.StrOf(readcommon.FieldOf(entry, "path")), Body: postedBody(entry), Own: true, Resolved: true}
	if sig := jq.StrOf(entrySig(entry)); sig != "" {
		root.Body = threadscore.FindingMarker(sig)
	}
	out := joinOne(entry, []threadscore.Live{root}, []any{jq.NewObj("filename", "notes.txt")})
	if out.result != outcomeUnknown {
		t.Fatalf("outcome = %q; want unknown", out.result)
	}
	p := countPrecision([]outcome{out})
	if p.judged != 0 || p.fixed != 0 || p.unknown != 1 {
		t.Fatalf("precision = %+v", p)
	}
}
