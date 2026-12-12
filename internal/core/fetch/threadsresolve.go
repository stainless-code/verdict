package fetchcore

import (
	"context"
	"fmt"

	"github.com/stainless-code/verdict/internal/core"
	postcore "github.com/stainless-code/verdict/internal/core/post"
	"github.com/stainless-code/verdict/internal/core/threads"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
)

// ThreadsResolveData is the threads resolve --json data profile.
type ThreadsResolveData struct { //nolint:govet // field order is the published property order
	Dir        string                    `json:"dir"`
	File       string                    `json:"file"`
	Provider   string                    `json:"provider"`
	HeadSHA    string                    `json:"head_sha"`
	ResolvedAt string                    `json:"resolved_at"`
	DryRun     bool                      `json:"dry_run"`
	Resolved   []string                  `json:"resolved"`
	Skipped    []threadscore.ResolveSkip `json:"skipped"`
}

// Wire renders the profile in published wire order.
func (d *ThreadsResolveData) Wire() *jq.Obj {
	resolved := make([]any, 0, len(d.Resolved))
	for _, id := range d.Resolved {
		resolved = append(resolved, id)
	}
	skipped := make([]any, 0, len(d.Skipped))
	for _, skip := range d.Skipped {
		skipped = append(skipped, jq.NewObj("id", skip.ID, "reason", skip.Reason))
	}
	return jq.NewObj(
		"dir", d.Dir,
		"file", d.File,
		"provider", d.Provider,
		"head_sha", d.HeadSHA,
		"resolved_at", d.ResolvedAt,
		"dry_run", d.DryRun,
		"resolved", resolved,
		"skipped", skipped,
	)
}

type resolveSelection struct {
	resolved []string
	skipped  []threadscore.ResolveSkip
}

func (st *threadsRun) resolve(ctx context.Context) (*ThreadsResponse, *core.RefusalError) {
	dir, ref := readcommon.ResolveBundleDir(st.req.RepoRootPath(), st.req.Pr)
	if ref != nil {
		return nil, st.withWarnings(ref)
	}
	if ref := st.resolveBundle(dir); ref != nil {
		return nil, ref
	}
	provider, feed, sel, ref := st.resolvePlan(ctx, dir)
	if ref != nil {
		return nil, ref
	}
	at := st.req.TimeUTC()
	data := &ThreadsResolveData{
		Dir: dir, File: dir + "/" + threadscore.KeyResolveReceipt,
		Provider: provider, HeadSHA: feed.HeadSHA, ResolvedAt: at,
		DryRun: st.req.DryRun, Resolved: append([]string{}, sel.resolved...),
		Skipped: sel.skipped,
	}
	st.reportSelection(data)
	if st.req.DryRun || len(sel.resolved) == 0 {
		return st.resolveResponse(data, at), nil
	}
	if ref := st.writeThreads(ctx, dir, provider, feed, sel, at); ref != nil {
		return nil, ref
	}
	return st.resolveResponse(data, at), nil
}

func (st *threadsRun) resolvePlan(
	ctx context.Context, dir string,
) (string, *threadscore.File, resolveSelection, *core.RefusalError) {
	provider, ref := st.resolveProvider(ctx, dir)
	if ref != nil {
		return "", nil, resolveSelection{}, st.withWarnings(ref)
	}
	feed, ref := st.resolveFeed(dir)
	if ref != nil {
		return "", nil, resolveSelection{}, ref
	}
	self, ref := st.resolveSelfLogin(ctx, provider)
	if ref != nil {
		return "", nil, resolveSelection{}, ref
	}
	sel, ref := st.selectThreads(feed, dir, self)
	if ref != nil {
		return "", nil, resolveSelection{}, ref
	}
	return provider, feed, sel, nil
}

func (st *threadsRun) resolveBundle(dir string) *core.RefusalError {
	if !fileExists(dir + suffixPRJSON) {
		return st.withWarnings(&core.RefusalError{
			Code:    CodeFetchFailed,
			Message: core.Msgf("missing %s/PR.json (fetch the PR first)", dir),
		})
	}
	if !fileExists(dir + suffixThreadsJSON) {
		return st.withWarnings(&core.RefusalError{
			Code:    codeThreadsFailed,
			Message: core.Msgf("missing %s/threads.json (run threads first)", dir),
		})
	}
	return nil
}

func (st *threadsRun) resolveFeed(dir string) (*threadscore.File, *core.RefusalError) {
	feed, err := threadscore.ReadFile(dir + suffixThreadsJSON)
	if err != nil {
		return nil, st.withWarnings(&core.RefusalError{
			Code:    codeThreadsFailed,
			Message: core.Msgf("unreadable %s/threads.json: %v", dir, err),
		})
	}
	if feed.Truncated {
		return nil, st.withWarnings(&core.RefusalError{
			Code:    codeThreadsFailed,
			Message: core.Msgf("%s/threads.json is truncated — refresh threads before resolving", dir),
		})
	}
	return feed, nil
}

func (st *threadsRun) resolveProvider(ctx context.Context, dir string) (string, *core.RefusalError) {
	provider, ref := st.selectProvider(ctx, dir)
	if ref != nil {
		return "", ref
	}
	caps := core.CapabilitiesFor(provider)
	if !caps.ThreadResolution {
		return "", st.withWarnings(&core.RefusalError{Code: "provider-unimplemented", Message: core.Msgf(
			"thread resolution on %s is not implemented (%s)",
			provider, caps.ReasonFor(core.CapabilityThreadResolution))})
	}
	return provider, nil
}

func (st *threadsRun) resolveSelfLogin(ctx context.Context, provider string) (threadscore.Identity, *core.RefusalError) {
	s, ref := st.session()
	if ref != nil {
		return threadscore.Identity{}, ref
	}
	self, err := postcore.SelfLogin(ctx, s.commander, provider, s.env)
	if err != nil || !self.Is(self.Login, self.ID) {
		return threadscore.Identity{}, st.withWarnings(&core.RefusalError{
			Code:    codeThreadsFailed,
			Message: core.Msgf("could not read authenticated login for %s: %v", provider, err),
		})
	}
	return self, nil
}

func (st *threadsRun) findingsStore(dir string) (map[string]string, *core.RefusalError) {
	entries, err := readcommon.LoadFindings(dir)
	if err != nil {
		if ref, ok := asRefusal(err); ok {
			return nil, st.withWarnings(ref)
		}
		return nil, st.withWarnings(&core.RefusalError{
			Code:    codeThreadsFailed,
			Message: core.Msgf("unreadable %s/findings.json: %v", dir, err),
		})
	}
	store := make(map[string]string, len(entries))
	for _, entry := range entries {
		if sig, status, ok := storeEntry(entry); ok {
			store[sig] = status
		}
	}
	return store, nil
}

func storeEntry(entry any) (sig, status string, ok bool) {
	obj, ok := entry.(*jq.Obj)
	if !ok || obj == nil {
		return "", "", false
	}
	rawSig, _ := obj.Get("sig")
	sig, ok = rawSig.(string)
	if !ok || sig == "" {
		return "", "", false
	}
	rawStatus, _ := obj.Get("status")
	if s, ok := rawStatus.(string); ok {
		status = s
	}
	return sig, status, true
}

func (st *threadsRun) selectThreads(feed *threadscore.File, dir string, self threadscore.Identity) (resolveSelection, *core.RefusalError) {
	if len(st.req.Threads) > 0 {
		return st.selectNamed(feed, self)
	}
	store, ref := st.findingsStore(dir)
	if ref != nil {
		return resolveSelection{}, ref
	}
	return defaultSelection(feed, store, self), nil
}

// SelfAuthored reports whether verdict's own account wrote one thread's root.
func SelfAuthored(thread *threadscore.Thread, self threadscore.Identity) bool {
	return thread.AuthorKind == threadscore.AuthorVerdict && self.Is(thread.Author, thread.AuthorID)
}

func defaultSelection(feed *threadscore.File, store map[string]string, self threadscore.Identity) resolveSelection {
	var sel resolveSelection
	for i := range feed.Threads {
		thread := &feed.Threads[i]
		if thread.AuthorKind != threadscore.AuthorVerdict {
			continue
		}
		if !SelfAuthored(thread, self) {
			sel.skip(thread.ID, "not-self-authored")
			continue
		}
		switch {
		case thread.Resolved:
			sel.skip(thread.ID, "already-resolved")
		case thread.FindingSig == nil:
			sel.skip(thread.ID, "no-finding-link")
		case store[*thread.FindingSig] != "addressed":
			sel.skip(thread.ID, "finding-not-addressed")
		default:
			sel.resolved = append(sel.resolved, thread.ID)
		}
	}
	return sel
}

//nolint:revive // the named-id loop reads as one selection pass
func (st *threadsRun) selectNamed(feed *threadscore.File, self threadscore.Identity) (resolveSelection, *core.RefusalError) {
	byID := make(map[string]*threadscore.Thread, len(feed.Threads))
	for i := range feed.Threads {
		byID[feed.Threads[i].ID] = &feed.Threads[i]
	}
	var sel resolveSelection
	seen := make(map[string]bool, len(st.req.Threads))
	for _, id := range st.req.Threads {
		if seen[id] {
			continue
		}
		seen[id] = true
		skip, ref := st.namedID(byID, id, self)
		if ref != nil {
			return sel, ref
		}
		if skip {
			sel.skip(id, "already-resolved")
			continue
		}
		sel.resolved = append(sel.resolved, id)
	}
	return sel, nil
}

func (st *threadsRun) namedID(
	byID map[string]*threadscore.Thread, id string, self threadscore.Identity,
) (bool, *core.RefusalError) {
	thread, ok := byID[id]
	if !ok {
		return false, st.withWarnings(&core.RefusalError{Code: "unknown-thread", Message: core.Msgf(
			"no thread %q in threads.json (refresh threads first)", id)})
	}
	return st.namedSelection(thread, id, self)
}

func (st *threadsRun) namedSelection(
	thread *threadscore.Thread, id string, self threadscore.Identity,
) (bool, *core.RefusalError) {
	if thread.AuthorKind != threadscore.AuthorVerdict {
		return false, st.withWarnings(&core.RefusalError{Code: "not-verdict-authored", Message: core.Msgf(
			"thread %q is %s-authored, not verdict-authored — refusing to resolve it", id, thread.AuthorKind)})
	}
	if !self.Is(thread.Author, thread.AuthorID) {
		return false, st.withWarnings(&core.RefusalError{Code: "not-verdict-authored", Message: core.Msgf(
			"thread %q is not self-authored (root author %q) — refusing to resolve it", id, thread.Author)})
	}
	return thread.Resolved, nil
}

func (s *resolveSelection) skip(id, reason string) {
	s.skipped = append(s.skipped, threadscore.ResolveSkip{ID: id, Reason: reason})
}

func (st *threadsRun) writeThreads(
	ctx context.Context, dir, provider string, feed *threadscore.File, sel resolveSelection, at string,
) *core.RefusalError {
	s, ref := st.session()
	if ref != nil {
		return ref
	}
	for _, id := range sel.resolved {
		if ref := postcore.ResolveThread(ctx, s.commander, provider, s.env, st.req.Repo, st.req.Pr, id); ref != nil {
			return st.withWarnings(ref)
		}
		st.human(core.Msgf("resolved %s", id))
	}
	markResolved(feed, sel.resolved)
	if err := threadscore.WriteFile(dir+suffixThreadsJSON, feed); err != nil {
		return st.withWarnings(&core.RefusalError{
			Code:    codeThreadsFailed,
			Message: core.Msgf("could not write %s/threads.json: %v", dir, err),
		})
	}
	receipt := &threadscore.ResolveReceipt{
		SchemaVersion: threadscore.SchemaVersion,
		Provider:      provider,
		Repo:          st.req.Repo,
		PR:            threadscore.PRNumber(st.req.Pr),
		HeadSHA:       feed.HeadSHA,
		ResolvedAt:    at,
		Resolved:      append([]string{}, sel.resolved...),
		Skipped:       append([]threadscore.ResolveSkip{}, sel.skipped...),
	}
	if err := threadscore.WriteResolveReceipt(dir+"/"+threadscore.KeyResolveReceipt, receipt); err != nil {
		return st.withWarnings(&core.RefusalError{
			Code:    codeThreadsFailed,
			Message: core.Msgf("could not write %s/%s: %v", dir, threadscore.KeyResolveReceipt, err),
		})
	}
	st.human(core.Msgf("done: resolved %d thread(s) -> %s/%s",
		len(sel.resolved), dir, threadscore.KeyResolveReceipt))
	return nil
}

func markResolved(feed *threadscore.File, ids []string) {
	closed := make(map[string]bool, len(ids))
	for _, id := range ids {
		closed[id] = true
	}
	for i := range feed.Threads {
		if closed[feed.Threads[i].ID] {
			feed.Threads[i].Resolved = true
		}
	}
}

func (st *threadsRun) reportSelection(data *ThreadsResolveData) {
	if data.DryRun {
		st.human(core.Msgf("dry-run: would resolve %d thread(s)", len(data.Resolved)))
	} else {
		st.human(core.Msgf("resolve: %d thread(s)", len(data.Resolved)))
	}
	for _, id := range data.Resolved {
		st.human(core.Msgf("  %s", id))
	}
	for _, skip := range data.Skipped {
		st.human(core.Msgf("  skip %s (%s)", skip.ID, skip.Reason))
	}
}

func (st *threadsRun) resolveResponse(data *ThreadsResolveData, at string) *ThreadsResponse {
	next := "no verdict-authored addressed threads to resolve"
	if data.DryRun && len(data.Resolved) > 0 {
		next = fmt.Sprintf("re-run without --dry-run to resolve %d thread(s)", len(data.Resolved))
	} else if len(data.Resolved) > 0 {
		next = "re-run threads to refresh resolution state"
	}
	return &ThreadsResponse{
		Repo: st.req.Repo, Pr: st.req.Pr, At: at,
		Warnings: st.warnings, Next: next, Resolve: data,
	}
}
