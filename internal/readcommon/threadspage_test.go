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
		"no nodes":   `{"pageInfo":{"hasNextPage":false}}`,
		"null nodes": `{"pageInfo":{"hasNextPage":false},"nodes":null}`,
		"an object":  `{"pageInfo":{"hasNextPage":false},"nodes":{}}`,
	} {
		if nodes, _, _, err := readcommon.ThreadsPage(threadsConnection(connection)); err == nil {
			t.Errorf("%s: read %d threads without an error", name, len(nodes))
		}
	}
}

func threadsConnection(connection string) string {
	return `{"data":{"repository":{"pullRequest":{"reviewThreads":` + connection + `}}}}`
}

// TestThreadsPageNeedsAPagingSignal: a page that does not say whether more
// follow is a failed read, never the last page.
func TestThreadsPageNeedsAPagingSignal(t *testing.T) {
	t.Parallel()
	for name, pageInfo := range map[string]string{
		"no page info":          ``,
		"null page info":        `"pageInfo":null,`,
		"no signal":             `"pageInfo":{},`,
		"a string signal":       `"pageInfo":{"hasNextPage":"true"},`,
		"more with no cursor":   `"pageInfo":{"hasNextPage":true},`,
		"more with null cursor": `"pageInfo":{"hasNextPage":true,"endCursor":null},`,
		"more with no text":     `"pageInfo":{"hasNextPage":true,"endCursor":""},`,
	} {
		for _, nodes := range []string{`[]`, `[{"id":"t1"}]`} {
			page := threadsConnection(`{` + pageInfo + `"nodes":` + nodes + `}`)
			if got, _, _, err := readcommon.ThreadsPage(page); err == nil {
				t.Errorf("%s: read %d threads without an error", name, len(got))
			}
		}
	}
}
