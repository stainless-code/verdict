package readcommon_test

import (
	"testing"

	"github.com/stainless-code/verdict/internal/readcommon"
)

// TestThreadsPageNeedsAThreadList: a page that does not carry a list is a
// failed read, never an empty one.
func TestThreadsPageNeedsAThreadList(t *testing.T) {
	t.Parallel()
	for name, connection := range map[string]string{
		"no nodes":   `{}`,
		"null nodes": `{"nodes":null}`,
		"an object":  `{"nodes":{}}`,
	} {
		page := `{"data":{"repository":{"pullRequest":{"reviewThreads":` + connection + `}}}}`
		if nodes, _, _, err := readcommon.ThreadsPage(page); err == nil {
			t.Errorf("%s: read %d threads without an error", name, len(nodes))
		}
	}
}
