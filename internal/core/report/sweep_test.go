package reportcore

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/testkit/mdoracle"
)

// poisonedBundle writes the bundle files the report reads, each string of them
// holding value.
func poisonedBundle(t *testing.T, value string) string {
	t.Helper()
	dir := t.TempDir()
	for name, doc := range map[string]any{
		"PR.json": map[string]any{
			"headRefOid": value, "headRefName": value, "title": value,
			"url":   "https://github.com/o/r/pull/1",
			"files": []any{map[string]any{"path": value, "additions": 1, "deletions": 0}},
		},
		"context.json": []any{map[string]any{"source": value, "role": "spec"}},
		"record.json":  map[string]any{"confidence": 3, "security_summary": value},
		"cost.json": map[string]any{
			"effort": value, "models": []any{map[string]any{"name": value, "in": 1, "out": 1}},
		},
	} {
		raw, err := jq.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// TestStoredTextStaysInertInTheReport puts live Markdown into every stored
// string the report document, its compare rows, and its preamble read.
func TestStoredTextStaysInertInTheReport(t *testing.T) {
	t.Parallel()
	for _, value := range mdoracle.Poisons() {
		quiet := mdoracle.Record(t, value, "withheld",
			map[string]any{"source": "exclusion", "exclusion_id": value, "reason": value, "at": value})
		open := mdoracle.Record(t, value, "rigor", "reproduced", "reproduction", map[string]any{"path": value})
		// Every word of a ranked line, the line number included, and one row
		// that cannot be linked.
		worded := mdoracle.Record(t, value, "status", value, "rigor", value, "line", value)
		unlinked := mdoracle.Record(t, value, "line", nil)
		st := &state{
			req: &Request{
				Repo: value, Pr: value,
				Effective: core.Effective{
					PublishOverview: core.FlagOn, DiagramsStructural: core.FlagOn,
					PublishFooter: core.FlagOn, PublishAttribution: core.AttributionFull,
				},
			},
			flags:   Flags{IncludeWithheld: true, Status: "all", Kind: "all"},
			dir:     poisonedBundle(t, value),
			headSHA: value,
			entries: []any{open, quiet},
			ranked: []readcommon.Ranked{
				{Entry: open, Rank: 1}, {Entry: worded, Rank: 2}, {Entry: unlinked, Rank: 3},
			},
		}
		st.req.Forces = &core.GlobalForces{PublishOverviewForce: core.FlagOn}
		document := buildDocument(st)
		mdoracle.Check(t, "report document", value, document)
		mdoracle.Reached(t, "report document", document)

		preamble := substitutePlaceholders("## {tier} {cost} {head_sha_short} {model} {files_reviewed}", st)
		mdoracle.Check(t, "report preamble", value, preamble)
		mdoracle.Reached(t, "report preamble", preamble)

		line := 3
		row := core.CompareFinding{}
		mdoracle.Fill(&row, value)
		row.Line = &line
		compared := compareRowLine(&row)
		mdoracle.Check(t, "compare row", value, compared)
		mdoracle.Reached(t, "compare row", compared)
	}
}
