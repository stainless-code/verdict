package calibratecore

import (
	"context"
	"strings"

	"github.com/stainless-code/verdict/internal/azure"
	"github.com/stainless-code/verdict/internal/core"
	postcore "github.com/stainless-code/verdict/internal/core/post"
	"github.com/stainless-code/verdict/internal/jq"
)

const providerAzure = "azure"

// azureLivePR reads the live pull request onto the join's canonical keys. A
// head that cannot be named is no read: the join compares heads, and an Azure
// head is only a head while it is also the newest iteration's source.
func azureLivePR(ctx context.Context, st *state) (map[string]any, *core.RefusalError) {
	pr, ref := postcore.OpenAzure(st.commander(), st.env(), st.req.Repo, st.req.Pr)
	if ref != nil {
		return nil, st.withWarnings(ref)
	}
	doc, _, err := pr.Pull(ctx)
	if err != nil {
		return nil, st.withWarnings(&core.RefusalError{Code: codePRReadFailed, Message: msgLivePRUnreadable})
	}
	head, _, err := pr.Head(ctx, &doc)
	if err != nil || head == "" {
		return nil, st.withWarnings(&core.RefusalError{Code: codePRReadFailed, Message: msgLivePRUnreadable})
	}
	return map[string]any{liveHeadRefOid: head, liveState: doc.State}, nil
}

// azureLiveChanged lists the files the commits between the reviewed head and
// the live head touched. A failed, cut short, or unreadable read warns exactly
// like the other hosts' compare and leaves resolved-unfixed off.
func azureLiveChanged(ctx context.Context, st *state, head0, liveHead string) []any {
	if head0 == liveHead {
		return []any{}
	}
	if pr, ref := postcore.OpenAzure(st.commander(), st.env(), st.req.Repo, st.req.Pr); ref == nil {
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

// readAzureReactions joins the posted threads with who liked each. Azure keeps
// no review to group inline comments by, so a thread matches on the finding
// marker and the file, and only a root the signed-in account wrote can carry a
// proposal. Everyone is told apart by account id, never by display name. Any
// read that fails is an error, never a smaller set of likes.
func (st *state) readAzureReactions(ctx context.Context, entries []any, reviewID string) ([]any, string, *core.RefusalError) {
	pr, ref := postcore.OpenAzure(st.commander(), st.env(), st.req.Repo, st.req.Pr)
	if ref != nil {
		return nil, "", st.withWarnings(ref)
	}
	self, err := postcore.SelfLogin(ctx, st.commander(), providerAzure, st.env())
	if err != nil || self.ID == "" {
		return nil, "", st.reactionReadFailed()
	}
	doc, _, err := pr.Pull(ctx)
	if err != nil || doc.AuthorID == "" {
		return nil, "", st.reactionReadFailed()
	}
	threads, err := pr.Threads(ctx)
	if err != nil {
		return nil, "", st.reactionReadFailed()
	}
	comments, err := azureReactionRows(threads, entries, reviewID, self.ID)
	if err != nil {
		return nil, "", st.reactionReadFailed()
	}
	return comments, doc.AuthorID, nil
}

// azureReactionRows reads each live inline thread's root as the join's comment
// row, keeping every one in the host's order. Only a root the signed-in
// account wrote, which carries a finding of this review, has its likes read.
func azureReactionRows(threads []map[string]any, entries []any, reviewID, selfID string) ([]any, error) {
	rows := make([]any, 0, len(threads))
	for _, thread := range threads {
		if !azure.Inline(thread) || azure.Deleted(thread) || azure.System(thread) {
			continue
		}
		row, err := azureReactionEntry(thread, entries, reviewID, selfID)
		if err != nil {
			return nil, err
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// azureReactionEntry is one thread's row, with the root's likes attached only
// when the signed-in account wrote it and it carries a finding of this review.
func azureReactionEntry(thread map[string]any, entries []any, reviewID, selfID string) (map[string]any, error) {
	root, _ := azure.Root(thread)
	row, poster, err := azureReactionRow(thread, root, reviewID)
	if err != nil {
		return nil, err
	}
	if poster == selfID && matchedReactionComment(row, entries, reviewID) {
		if err := attachAzureLikes(root, row); err != nil {
			return nil, err
		}
	}
	return row, nil
}

// azureReactionRow maps one thread root onto the comment row the join reads.
// The poster is what keeps a self-like out of the proposals, so a root that
// names no author id is no reading at all. The review id is the one the join
// asks for: an Azure thread belongs to no review, so it is never what tells two
// reviews' comments apart.
func azureReactionRow(thread, root map[string]any, reviewID string) (row map[string]any, poster string, err error) {
	poster = jq.StrOf(mapOf(root["author"])["id"])
	if poster == "" {
		return nil, "", jq.NewErr("thread root carries no author id")
	}
	return map[string]any{
		"body": azure.Body(thread), "path": strings.TrimPrefix(jq.StrOf(mapOf(thread["threadContext"])["filePath"]), "/"),
		"pull_request_review_id": reviewID,
		reactionUserKey:          map[string]any{reactionLoginKey: poster},
	}, poster, nil
}

func mapOf(v any) map[string]any {
	m, _ := jq.AsMap(v)
	return m
}

// attachAzureLikes stores the root's likes in the shape the proposal join
// reads. Azure keeps likes only, no dislike, so every reaction is a thumbs-up.
func attachAzureLikes(root, row map[string]any) error {
	likers, ok := azure.Likers(root)
	if !ok {
		return jq.NewErr("root carries unreadable likes")
	}
	users := make([]any, 0, len(likers))
	for _, id := range likers {
		users = append(users, map[string]any{reactionUserKey: map[string]any{reactionLoginKey: id}, reactionContentKey: "+1"})
	}
	row["reaction_users"] = users
	return nil
}
