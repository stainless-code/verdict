package verdict

import "context"

func SetRepoRootForTest(c *Client, fn func(context.Context) (string, error)) {
	c.repoRoot = fn
}
