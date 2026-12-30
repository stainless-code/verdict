package reportcore

import (
	"strings"
	"testing"
)

func TestCoverageLabelNamesWhatWasReviewed(t *testing.T) {
	t.Parallel()
	for key, want := range map[string]string{
		strings.Repeat("a", 40):            "HEAD aaaaaaa",
		"state:" + strings.Repeat("b", 64): "uncommitted state bbbbbbb",
		"diff:" + strings.Repeat("c", 64):  "uncommitted diff ccccccc",
	} {
		if got := coverageLabel(key); got != want {
			t.Errorf("coverageLabel(%q) = %q, want %q", key, got, want)
		}
	}
}
