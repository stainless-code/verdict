package readycore

import (
	"context"

	"github.com/stainless-code/verdict/internal/core"
	postcore "github.com/stainless-code/verdict/internal/core/post"
)

const waitPageLimit = 100

func waitThreads(ctx context.Context, req *core.ReadRequest) ([]any, *core.RefusalError) {
	threads, _, err := postcore.HostThreads(ctx, req.Commander, req.Env, providerGitHub, req.Repo, req.Pr)
	if err != nil {
		return nil, waitReadFailed()
	}
	nodes := make([]any, 0, len(threads))
	for i := range threads {
		if threads[i].Capped {
			return nil, waitReadFailed()
		}
		nodes = append(nodes, threads[i].Raw)
	}
	return nodes, nil
}
