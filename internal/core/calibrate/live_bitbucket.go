package calibratecore

import (
	"context"

	"github.com/stainless-code/verdict/internal/bitbucket"
	"github.com/stainless-code/verdict/internal/core"
	postcore "github.com/stainless-code/verdict/internal/core/post"
	"github.com/stainless-code/verdict/internal/jq"
)

const providerBitbucket = "bitbucket"

// msgLivePRUnreadable is the refusal every host's live PR read gives when it
// cannot answer.
const msgLivePRUnreadable = "could not read live PR state"

// bitbucketLivePR reads the live pull request onto the join's canonical keys.
// A head that cannot be named in full is no read: the join compares heads.
func bitbucketLivePR(ctx context.Context, st *state) (map[string]any, *core.RefusalError) {
	refusal := st.withWarnings(&core.RefusalError{Code: codePRReadFailed, Message: msgLivePRUnreadable})
	bb, ref := postcore.OpenBitbucket(st.commander(), st.env(), st.req.Repo, st.req.Pr)
	if ref != nil {
		return nil, st.withWarnings(ref)
	}
	pull, _, err := bb.Pull(ctx)
	state, ok := bitbucket.PullState(pull.Doc)
	if err != nil || !ok || pull.Head == "" {
		return nil, refusal
	}
	return map[string]any{liveHeadRefOid: pull.Head, liveState: state}, nil
}

// bitbucketLiveChanged lists the files changed between the reviewed head and
// the live head. A failed or unreadable read warns exactly like the other
// hosts' compare and leaves resolved-unfixed off. Both heads are spliced into
// the URL, so only commit ids reach it.
func bitbucketLiveChanged(ctx context.Context, st *state, head0, liveHead string) []any {
	if head0 == liveHead {
		return []any{}
	}
	files, ok := bitbucketChangedFiles(ctx, st, head0, liveHead)
	if !ok {
		st.warn("compare unavailable (rewritten history?) — changed-file evidence off, resolved reads as resolved-unfixed")
		return []any{}
	}
	return files
}

func bitbucketChangedFiles(ctx context.Context, st *state, head0, liveHead string) ([]any, bool) {
	if !bitbucket.CommitHash(head0) || !bitbucket.CommitHash(liveHead) {
		return nil, false
	}
	bb, ref := postcore.OpenBitbucket(st.commander(), st.env(), st.req.Repo, st.req.Pr)
	if ref != nil {
		return nil, false
	}
	// The first commit is the one whose changes are wanted, the opposite of
	// git diff's order; topic=false is the plain two-way diff.
	rows, _, err := bb.RepoList(ctx, "/diffstat/"+liveHead+".."+head0+"?topic=false&pagelen="+bitbucketPageLen)
	if err != nil {
		return nil, false
	}
	out := make([]any, 0, len(rows))
	for _, row := range rows {
		path := bitbucketDiffPath(row)
		if path == "" {
			return nil, false
		}
		out = append(out, path)
	}
	return out, true
}

const bitbucketPageLen = "100"

// bitbucketDiffPath reads the path one diffstat row changed: the new side, or
// the old one for a deletion.
func bitbucketDiffPath(row map[string]any) string {
	for _, side := range []string{"new", "old"} {
		if file, ok := row[side].(map[string]any); ok {
			if path := jq.StrOf(file["path"]); path != "" {
				return path
			}
		}
	}
	return ""
}
