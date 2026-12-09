package calibratecore

import threadscore "github.com/stainless-code/verdict/internal/core/threads"

// feedNodes reshapes the stored feed into live threads. The feed records no
// viewer, so offline a marked root counts as verdict's unless two accounts
// opened a thread for the same finding.
func feedNodes(feed *threadscore.File) []any {
	if feed == nil {
		return nil
	}
	contested := contestedSigs(feed.Threads)
	nodes := make([]any, 0, len(feed.Threads))
	for i := range feed.Threads {
		if sig := feed.Threads[i].FindingSig; sig != nil && contested[*sig] {
			continue
		}
		nodes = append(nodes, feedNode(feed.Provider, &feed.Threads[i]))
	}
	return nodes
}

func contestedSigs(threads []threadscore.Thread) map[string]bool {
	opener := map[string]string{}
	contested := map[string]bool{}
	for i := range threads {
		sig := threads[i].FindingSig
		if sig == nil {
			continue
		}
		if first, seen := opener[*sig]; seen && first != threads[i].Author {
			contested[*sig] = true
		}
		opener[*sig] = threads[i].Author
	}
	return contested
}

// feedNode stamps authorship on the root alone, the one comment the join reads.
func feedNode(provider string, thread *threadscore.Thread) any {
	comments := make([]any, 0, len(thread.Comments))
	for i := range thread.Comments {
		comments = append(comments, feedComment(provider, thread, &thread.Comments[i]))
	}
	if len(comments) > 0 {
		if root, ok := comments[0].(map[string]any); ok {
			root[keyViewerDidAuthor] = true
		}
	}
	if provider == providerGitLab {
		return map[string]any{"notes": comments}
	}
	return map[string]any{
		"isResolved": thread.Resolved,
		"comments":   map[string]any{"nodes": comments},
	}
}

func feedComment(provider string, thread *threadscore.Thread, comment *threadscore.Comment) map[string]any {
	if provider == providerGitLab {
		return map[string]any{
			"body":     comment.Body,
			"position": map[string]any{"new_path": thread.Path},
			"resolved": thread.Resolved,
			"system":   false,
		}
	}
	return map[string]any{"body": comment.Body, "path": thread.Path}
}

// StoredOutcome carries the dimensions and result used by the serve view.
type StoredOutcome struct {
	Category string
	Severity string
	Outcome  string
}

// StoredOutcomes uses the calibrate live join with the stored thread feed and
// no changed-file evidence. Fixed cannot be measured offline.
func StoredOutcomes(entries []any, feed *threadscore.File) []StoredOutcome {
	provider := providerGitHub
	if feed != nil {
		provider = feed.Provider
	}
	host, ok := liveHostFor(provider)
	if !ok {
		host = liveHosts[providerGitHub]
		feed = nil
	}
	outcomes := joinOutcomes(entries, feedNodes(feed), nil, host)
	rows := make([]StoredOutcome, 0, len(outcomes))
	for i := range outcomes {
		rows = append(rows, StoredOutcome{
			Category: outcomes[i].cat,
			Severity: outcomes[i].sev,
			Outcome:  outcomes[i].result,
		})
	}
	return rows
}
