package untrusted

import (
	"slices"
	"testing"
)

func TestBlocksTolerateStrayClose(t *testing.T) {
	t.Parallel()
	got := Blocks("a\n\n</details>\n\nb")
	if want := []string{"a", "</details>", "b"}; !slices.Equal(got, want) {
		t.Errorf("Blocks = %q, want %q", got, want)
	}
}
