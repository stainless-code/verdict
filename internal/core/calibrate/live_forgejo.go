package calibratecore

import (
	"context"

	"github.com/stainless-code/verdict/internal/core"
	postcore "github.com/stainless-code/verdict/internal/core/post"
	threadscore "github.com/stainless-code/verdict/internal/core/threads"
	"github.com/stainless-code/verdict/internal/forgejo"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
)

const providerForgejo = "forgejo"

func forgejoLivePR(ctx context.Context, st *state) (map[string]any, *core.RefusalError) {
	pr, ref := postcore.OpenForgejo(st.commander(), st.env(), st.req.Repo, st.req.Pr)
	if ref != nil {
		return nil, st.withWarnings(ref)
	}
	doc, _, err := pr.Pull(ctx)
	if err != nil {
		return nil, st.withWarnings(&core.RefusalError{Code: codePRReadFailed, Message: msgLivePRUnreadable})
	}
	return map[string]any{liveHeadRefOid: doc.Head, liveState: doc.State}, nil
}

func forgejoLiveChanged(ctx context.Context, st *state, head0, liveHead string) []any {
	if head0 == liveHead {
		return []any{}
	}
	if pr, ref := postcore.OpenForgejo(st.commander(), st.env(), st.req.Repo, st.req.Pr); ref == nil {
		if files, err := pr.ChangedFiles(ctx, head0, liveHead); err == nil {
			out := make([]any, 0, len(files))
			for _, file := range files {
				out = append(out, file)
			}
			return out
		}
	}
	st.warn("compare unavailable (rewritten history?) — changed-file evidence off, resolved reads as resolved-unfixed")
	return []any{}
}

func (st *state) readForgejoReactions(ctx context.Context, entries []any, reviewID string) ([]any, string, *core.RefusalError) {
	pr, ref := postcore.OpenForgejo(st.commander(), st.env(), st.req.Repo, st.req.Pr)
	if ref != nil {
		return nil, "", st.withWarnings(ref)
	}
	doc, _, err := pr.Pull(ctx)
	if err != nil || doc.Author == "" {
		return nil, "", st.reactionReadFailed()
	}
	rows, err := pr.ReviewComments(ctx)
	if err != nil {
		return nil, "", st.reactionReadFailed()
	}
	comments, err := reactionsOnMatches(ctx, pr, rows, entries, reviewID)
	if err != nil {
		return nil, "", st.reactionReadFailed()
	}
	return comments, doc.Author, nil
}

func reactionsOnMatches(
	ctx context.Context, pr *postcore.ForgejoPR, rows []map[string]any, entries []any, reviewID string,
) ([]any, error) {
	comments := make([]any, 0, len(rows))
	for _, row := range rows {
		if matchedReactionComment(row, entries, reviewID) {
			if err := attachForgejoReactions(ctx, pr, row); err != nil {
				return nil, err
			}
		}
		comments = append(comments, row)
	}
	return comments, nil
}

func attachForgejoReactions(ctx context.Context, pr *postcore.ForgejoPR, comment map[string]any) error {
	id, ok := readcommon.NumVal(comment["id"])
	if !ok || id <= 0 {
		return jq.NewErr("comment carries no id")
	}
	if poster, _ := threadscore.ReactionUser(comment[reactionUserKey]); poster == "" {
		return jq.NewErr("comment carries no poster login")
	}
	reactions, err := pr.Reactions(ctx, jq.Interp(comment["id"]))
	if err != nil {
		return jq.Sealed("read reactions", err)
	}
	users := make([]any, 0, len(reactions))
	for _, reaction := range reactions {
		users = append(users, forgejoReactionRow(reaction))
	}
	comment["reaction_users"] = users
	return nil
}

func forgejoReactionRow(reaction forgejo.Reaction) map[string]any {
	return map[string]any{"user": map[string]any{reactionLoginKey: reaction.Login}, reactionContentKey: reaction.Content}
}
