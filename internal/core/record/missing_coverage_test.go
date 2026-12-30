package recordcore_test

import (
	"testing"

	"github.com/stainless-code/verdict/internal/core/coverage"
	recordcore "github.com/stainless-code/verdict/internal/core/record"
)

func TestMissingCoverageAsksWhatTheGateAsks(t *testing.T) {
	const unmeasured = `review.json has no "coverage"; nothing here has lines to measure, so say that with "coverage": []`
	half, full := 50, 100
	for _, tc := range []struct {
		name string
		sum  *coverage.Summary
		want string
	}{
		{"no summary", nil, unmeasured},
		{"nothing to measure and nothing said", &coverage.Summary{}, unmeasured},
		{"nothing to measure and said so", &coverage.Summary{Present: true}, ""},
		{"absent", &coverage.Summary{Total: 2}, `review.json has no "coverage"`},
		{
			"partial",
			&coverage.Summary{
				Total: 2, Attested: 1, Percent: &half, Present: true,
				Unattested: []coverage.Gap{{File: "a.txt", Ranges: "2"}},
			},
			"50% of " + coverage.Basis + " attested (1/2); unattested: a.txt:2",
		},
		{"complete", &coverage.Summary{Total: 2, Attested: 2, Percent: &full, Present: true}, ""},
		{"no chunk", &coverage.Summary{Chunked: true, Chunks: 3}, `review.json names none of the 3 chunk(s) in "chunks"`},
		{"some chunks", &coverage.Summary{Chunked: true, Chunks: 3, ChunksAttested: 2}, "1 of 3 chunk(s) unattested"},
		{"every chunk", &coverage.Summary{Chunked: true, Chunks: 3, ChunksAttested: 3}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := recordcore.MissingCoverage(tc.sum); got != tc.want {
				t.Errorf("MissingCoverage = %q, want %q", got, tc.want)
			}
		})
	}
}
