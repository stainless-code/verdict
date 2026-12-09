package calibratecore

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/jq"
)

// toolGlab is the CLI every GitLab live read goes through.
const toolGlab = "glab"

const providerGitLab = "gitlab"

// gitlabAPIPath renders one MR-scoped REST path. The repo rides as a
// single URL-encoded segment, so the read needs no project-id lookup.
func gitlabAPIPath(repo, pr, suffix string) string {
	return "projects/" + url.PathEscape(repo) + "/merge_requests/" + pr + suffix
}

var errGitLabCompareShape = errors.New("gitlab compare read unreadable")

const (
	gitlabIdentityKey = "gitlab_identity"
	gitlabAuthorKey   = "gitlab_author_id"
	gitLabIDBase      = 10
	gitLabIDBits      = 64
)

func gitlabLivePR(ctx context.Context, st *state) (map[string]any, *core.RefusalError) {
	stdout, _, ok := coreexec.Host(ctx, st.commander(), toolGlab, cmdAPI, gitlabAPIPath(st.req.Repo, st.req.Pr, ""))
	if !ok {
		return nil, st.withWarnings(&core.RefusalError{Code: codePRReadFailed, Message: msgLivePRUnreadable})
	}
	if m, ok := decodeGitLabLivePR(stdout); ok {
		return m, nil
	}
	return map[string]any{}, nil
}

// decodeGitLabLivePR folds one merge-request payload onto the join's
// canonical keys; false reads an empty live state like the GitHub path.
func decodeGitLabLivePR(stdout string) (map[string]any, bool) {
	doc, err := jq.Decode([]byte(stdout))
	if err != nil {
		return nil, false
	}
	m, ok := jq.AsMap(doc)
	if !ok {
		return nil, false
	}
	return gitlabLivePRMap(m), true
}

// gitlabLivePRMap folds a merge-request payload onto the join's canonical
// keys (headRefOid, state, mergedAt): the head prefers sha with the
// diff-refs fallback fetch uses, and the state folds to the GitHub
// vocabulary the report shares.
func gitlabLivePRMap(m map[string]any) map[string]any {
	out := map[string]any{
		liveHeadRefOid: gitlabLiveHead(m),
		liveState:      gitlabLiveState(m),
	}
	if s, ok := m["merged_at"].(string); ok && s != "" {
		out["mergedAt"] = s
	}
	return out
}

func gitlabLiveHead(m map[string]any) string {
	if sha, ok := m["sha"].(string); ok && sha != "" {
		return sha
	}
	if refs, ok := m["diff_refs"].(map[string]any); ok {
		if sha, ok := refs["head_sha"].(string); ok {
			return sha
		}
	}
	return ""
}

func gitlabLiveState(m map[string]any) string {
	switch m["state"] {
	case "opened":
		return "OPEN"
	case "merged":
		return "MERGED"
	case "closed", "locked":
		return "CLOSED"
	default:
		return "UNKNOWN"
	}
}

// gitlabLiveChanged reads the files changed between the reviewed head and
// the live head through the repository compare read. A failed read warns
// exactly like the GitHub compare path and leaves resolved-unfixed off.
func gitlabLiveChanged(ctx context.Context, st *state, head0, live string) []any {
	if head0 == live {
		return []any{}
	}
	stdout, _, ok := coreexec.Host(ctx, st.commander(), toolGlab, cmdAPI,
		"projects/"+url.PathEscape(st.req.Repo)+"/repository/compare?from="+head0+"&to="+live)
	if !ok {
		st.warn("compare unavailable (rewritten history?) — changed-file evidence off, resolved reads as resolved-unfixed")
		return []any{}
	}
	files, err := gitlabCompareFiles(stdout)
	if err != nil {
		st.warn("compare unavailable (rewritten history?) — resolved reads as resolved-unfixed")
		return []any{}
	}
	return files
}

func gitlabCompareFiles(stdout string) ([]any, error) {
	doc, err := jq.Decode([]byte(stdout))
	if err != nil {
		return nil, jq.Sealed("gitlab compare", err)
	}
	m, _ := jq.AsMap(doc)
	diffs, listed := m["diffs"].([]any)
	if !listed {
		return nil, jq.Sealed("gitlab compare", errGitLabCompareShape)
	}
	var out []any
	for _, e := range diffs {
		em, ok := e.(map[string]any)
		if !ok {
			continue
		}
		if path := gitlabDiffPath(em); path != "" {
			out = append(out, path)
		}
	}
	return out, nil
}

func gitlabDiffPath(em map[string]any) string {
	if s, ok := em["new_path"].(string); ok && s != "" {
		return s
	}
	if s, ok := em["old_path"].(string); ok {
		return s
	}
	return ""
}

// readGitLabReactions joins verdict-authored discussion notes with their
// award emoji. User ids are the identity key; names are kept for display.
func (st *state) readGitLabReactions(ctx context.Context, entries []any, reviewID string) ([]any, string, *core.RefusalError) {
	read := func(endpoint string) (string, bool) {
		stdout, _, ok := coreexec.Host(ctx, st.commander(), toolGlab, cmdAPI, endpoint)
		return stdout, ok
	}
	self, author, ok := st.gitLabReactionPeople(read)
	if !ok {
		return nil, "", st.reactionReadFailed()
	}
	base := gitlabAPIPath(st.req.Repo, st.req.Pr, "")
	notes, ok := gitLabDiscussionNotes(ctx, st, base+"/discussions?per_page=100")
	if !ok {
		return nil, "", st.reactionReadFailed()
	}
	comments, ok := st.gitLabReactionComments(ctx, read, notes, entries, reviewID, self.id, author.id)
	if !ok {
		return nil, "", st.reactionReadFailed()
	}
	return comments, author.username, nil
}

func (st *state) gitLabReactionPeople(read func(string) (string, bool)) (gitLabIdentity, gitLabIdentity, bool) {
	selfRaw, ok := read("user")
	if !ok {
		return gitLabIdentity{}, gitLabIdentity{}, false
	}
	selfDoc, err := jq.Decode([]byte(selfRaw))
	if err != nil {
		return gitLabIdentity{}, gitLabIdentity{}, false
	}
	self, ok := gitLabUser(selfDoc)
	if !ok {
		return gitLabIdentity{}, gitLabIdentity{}, false
	}
	base := gitlabAPIPath(st.req.Repo, st.req.Pr, "")
	prRaw, ok := read(base)
	if !ok {
		return gitLabIdentity{}, gitLabIdentity{}, false
	}
	prDoc, err := jq.Decode([]byte(prRaw))
	if err != nil {
		return gitLabIdentity{}, gitLabIdentity{}, false
	}
	pr, ok := jq.AsMap(prDoc)
	if !ok {
		return gitLabIdentity{}, gitLabIdentity{}, false
	}
	author, ok := gitLabNameID(pr["author"])
	if !ok {
		return gitLabIdentity{}, gitLabIdentity{}, false
	}
	return self, author, true
}

func gitLabDiscussionNotes(ctx context.Context, st *state, endpoint string) ([]map[string]any, bool) {
	discussions, ok := gitLabPagedRows(ctx, st, endpoint)
	if !ok {
		return nil, false
	}
	var notes []map[string]any
	for _, raw := range discussions {
		discussionNotes, ok := gitLabDiscussionNoteRows(raw)
		if !ok {
			return nil, false
		}
		notes = append(notes, discussionNotes...)
	}
	return notes, true
}

func gitLabDiscussionNoteRows(raw any) ([]map[string]any, bool) {
	discussion, ok := jq.AsMap(raw)
	if !ok {
		return nil, false
	}
	discussionNotes, ok := discussion["notes"].([]any)
	if !ok {
		return nil, false
	}
	var notes []map[string]any
	for _, raw := range discussionNotes {
		note, ok := jq.AsMap(raw)
		if !ok {
			return nil, false
		}
		notes = append(notes, note)
	}
	return notes, true
}

func (st *state) gitLabReactionComments(
	ctx context.Context, read func(string) (string, bool), notes []map[string]any,
	entries []any, reviewID, selfID, authorID string,
) ([]any, bool) {
	comments := make([]any, 0, len(notes))
	for _, note := range notes {
		row, poster, ok := gitLabReactionComment(note, reviewID)
		if !ok {
			return nil, false
		}
		if !st.attachMatchedGitLabReaction(ctx, read, row, poster.id, selfID, authorID, entries, reviewID) {
			return nil, false
		}
		comments = append(comments, row)
	}
	return comments, true
}

func (st *state) attachMatchedGitLabReaction(
	ctx context.Context, read func(string) (string, bool), row map[string]any, posterID, selfID, authorID string,
	entries []any, reviewID string,
) bool {
	if posterID != selfID || !matchedReactionComment(row, entries, reviewID) {
		return true
	}
	row[gitlabAuthorKey] = authorID
	return st.attachGitLabReactions(ctx, read, row)
}

// GitLab's --paginate emits one JSON array per page. Match the discussion
// reader's bounded-capture and strict-page guard so a cut or shapeless answer
// cannot become an empty reaction set.
func gitLabPagedRows(ctx context.Context, st *state, endpoint string) ([]any, bool) {
	if st.commander() == nil {
		return nil, false
	}
	res, err := st.commander().Run(ctx, &core.Command{Argv: []string{toolGlab, cmdAPI, endpoint, "--paginate"}})
	if err != nil || res.ExitCode != 0 || res.StdoutTruncated {
		return nil, false
	}
	docs, err := jq.DecodeSlurp(strings.NewReader(res.Stdout))
	if err != nil || len(docs) == 0 {
		return nil, false
	}
	return gitLabFlattenPages(docs)
}

func gitLabFlattenPages(docs []any) ([]any, bool) {
	var rows []any
	for _, doc := range docs {
		page, ok := doc.([]any)
		if !ok {
			return nil, false
		}
		rows = append(rows, page...)
	}
	return rows, true
}

type gitLabIdentity struct {
	id       string
	username string
	bot      bool
}

func gitLabUser(raw any) (gitLabIdentity, bool) {
	user, ok := jq.AsMap(raw)
	if !ok {
		return gitLabIdentity{}, false
	}
	identity, ok := gitLabNameID(user)
	if !ok {
		return gitLabIdentity{}, false
	}
	bot, botOK := user["bot"].(bool)
	identity.bot = bot
	return identity, botOK
}

func gitLabNameID(raw any) (gitLabIdentity, bool) {
	user, ok := jq.AsMap(raw)
	if !ok {
		return gitLabIdentity{}, false
	}
	id := gitLabID(user[reactionIDKey])
	username, userOK := user["username"].(string)
	return gitLabIdentity{id: id, username: username}, id != "" && userOK && username != ""
}

func gitLabID(raw any) string {
	switch id := raw.(type) {
	case string:
		n, err := strconv.ParseInt(id, gitLabIDBase, gitLabIDBits)
		if err == nil && n > 0 {
			return strconv.FormatInt(n, gitLabIDBase)
		}
	case json.Number:
		n, err := id.Int64()
		if err == nil && n > 0 {
			return strconv.FormatInt(n, gitLabIDBase)
		}
	}
	return ""
}

func gitLabReactionComment(note map[string]any, reviewID string) (map[string]any, gitLabIdentity, bool) {
	id := gitLabID(note[reactionIDKey])
	body, bodyOK := note["body"].(string)
	author, ok := gitLabNameID(note["author"])
	if id == "" || !bodyOK || !ok {
		return nil, gitLabIdentity{}, false
	}
	return map[string]any{
		reactionIDKey: id, "body": body, "path": gitLabNotePath(note["position"]), "pull_request_review_id": json.Number(reviewID),
		reactionUserKey: map[string]any{reactionLoginKey: author.username, reactionIDKey: author.id, gitlabIdentityKey: true},
	}, author, true
}

func gitLabNotePath(raw any) string {
	position, ok := jq.AsMap(raw)
	if !ok {
		return ""
	}
	if path, ok := position["new_path"].(string); ok && path != "" {
		return path
	}
	if path, ok := position["old_path"].(string); ok {
		return path
	}
	return ""
}

func (st *state) attachGitLabReactions(ctx context.Context, read func(string) (string, bool), comment map[string]any) bool {
	id, ok := comment[reactionIDKey].(string)
	if !ok {
		return false
	}
	// GitLab documents GET /projects/:id/merge_requests/:iid/notes/:note_id/award_emoji,
	// returning emoji name and user id: https://docs.gitlab.com/api/emoji_reactions/#list-all-emoji-reactions-for-a-comment
	endpoint := gitlabAPIPath(st.req.Repo, st.req.Pr, "/notes/"+id+"/award_emoji?per_page=100")
	rows, ok := gitLabPagedRows(ctx, st, endpoint)
	if !ok {
		return false
	}
	users, ok := gitLabReactionRows(read, rows)
	if !ok {
		return false
	}
	comment["reaction_users"] = users
	return true
}

func gitLabReactionRows(read func(string) (string, bool), rows []any) ([]any, bool) {
	users := make([]any, 0, len(rows))
	for _, raw := range rows {
		user, ok := gitLabReactionRow(read, raw)
		if !ok {
			return nil, false
		}
		users = append(users, user)
	}
	return users, true
}

func gitLabReactionRow(read func(string) (string, bool), raw any) (map[string]any, bool) {
	reaction, ok := jq.AsMap(raw)
	if !ok {
		return nil, false
	}
	name, nameOK := reaction["name"].(string)
	user, ok := jq.AsMap(reaction[reactionUserKey])
	if !nameOK || name == "" || !ok {
		return nil, false
	}
	userID := gitLabID(user[reactionIDKey])
	if userID == "" {
		return nil, false
	}
	identity, ok := gitLabReactionIdentity(read, userID)
	if !ok {
		return nil, false
	}
	return map[string]any{
		reactionUserKey: map[string]any{
			reactionLoginKey: identity.username, reactionIDKey: userID,
			gitlabIdentityKey: true, reactionBotKey: identity.bot,
		},
		reactionContentKey: gitLabReactionContent(name),
	}, true
}

func gitLabReactionIdentity(read func(string) (string, bool), userID string) (gitLabIdentity, bool) {
	userRaw, ok := read("users/" + userID)
	if !ok {
		return gitLabIdentity{}, false
	}
	userDoc, err := jq.Decode([]byte(userRaw))
	if err != nil {
		return gitLabIdentity{}, false
	}
	identity, ok := gitLabUser(userDoc)
	if !ok || identity.id != userID {
		return gitLabIdentity{}, false
	}
	return identity, true
}

func gitLabReactionContent(name string) string {
	switch name {
	case "thumbsup":
		return "+1"
	case "thumbsdown":
		return "-1"
	default:
		return name
	}
}
