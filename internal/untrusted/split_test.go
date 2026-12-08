package untrusted

import (
	"slices"
	"testing"
)

// TestBlocksTolerateStrayClose proves an unbalanced closing tag never starts a
// region: the paragraphs around it stay separate blocks, so a stray tag cannot
// glue unrelated text into one split candidate.
func TestBlocksTolerateStrayClose(t *testing.T) {
	t.Parallel()
	got := Blocks("a\n\n</details>\n\nb")
	if want := []string{"a", "</details>", "b"}; !slices.Equal(got, want) {
		t.Errorf("Blocks = %q, want %q", got, want)
	}
}
