package calibratecore

import threadscore "github.com/stainless-code/verdict/internal/core/threads"

func feedThreads(feed *threadscore.File) []threadscore.Live {
	if feed == nil {
		return nil
	}
	contested := contestedSigs(feed.Threads)
	threads := make([]threadscore.Live, 0, len(feed.Threads))
	for i := range feed.Threads {
		if sig := feed.Threads[i].FindingSig; sig != nil && contested[*sig] {
			continue
		}
		threads = append(threads, feedThread(&feed.Threads[i]))
	}
	return threads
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

func feedThread(thread *threadscore.Thread) threadscore.Live {
	live := threadscore.Live{Path: thread.Path, Resolvable: true, Resolved: thread.Resolved, Own: true}
	if len(thread.Comments) > 0 {
		live.Body = thread.Comments[0].Body
	}
	return live
}

// StoredOutcome carries the dimensions and result used by the serve view.
type StoredOutcome struct {
	Category string
	Severity string
	Outcome  string
}

// StoredOutcomes joins the stored thread feed without changed-file evidence.
func StoredOutcomes(entries []any, feed *threadscore.File) []StoredOutcome {
	if feed != nil {
		if _, ok := liveHostFor(feed.Provider); !ok {
			feed = nil
		}
	}
	outcomes := joinOutcomes(entries, feedThreads(feed), nil)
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
