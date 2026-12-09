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
	gitlabIDBase      = 10
	gitlabIDBits      = 64
	gitlabPageSize    = 100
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
	self, author, ok := st.gitlabReactionPeople(read)
	if !ok {
		return nil, "", st.reactionReadFailed()
	}
	base := gitlabAPIPath(st.req.Repo, st.req.Pr, "")
	notes, ok := gitlabDiscussionNotes(ctx, st, base+"/discussions?per_page="+strconv.Itoa(gitlabPageSize))
	if !ok {
		return nil, "", st.reactionReadFailed()
	}
	identities := make(map[string]gitlabIdentity)
	userIdentity := func(userID string) (gitlabIdentity, bool) {
		if identity, ok := identities[userID]; ok {
			return identity, true
		}
		identity, ok := gitlabReactionIdentity(read, userID)
		if ok {
			identities[userID] = identity
		}
		return identity, ok
	}
	comments, ok := st.gitlabReactionComments(ctx, userIdentity, notes, entries, reviewID, self.id, author.id)
	if !ok {
		return nil, "", st.reactionReadFailed()
	}
	return comments, author.username, nil
}

func (st *state) gitlabReactionPeople(read func(string) (string, bool)) (gitlabIdentity, gitlabIdentity, bool) {
	selfRaw, ok := read("user")
	if !ok {
		return gitlabIdentity{}, gitlabIdentity{}, false
	}
	selfDoc, err := jq.Decode([]byte(selfRaw))
	if err != nil {
		return gitlabIdentity{}, gitlabIdentity{}, false
	}
	self, ok := gitlabUser(selfDoc)
	if !ok {
		return gitlabIdentity{}, gitlabIdentity{}, false
	}
	base := gitlabAPIPath(st.req.Repo, st.req.Pr, "")
	prRaw, ok := read(base)
	if !ok {
		return gitlabIdentity{}, gitlabIdentity{}, false
	}
	prDoc, err := jq.Decode([]byte(prRaw))
	if err != nil {
		return gitlabIdentity{}, gitlabIdentity{}, false
	}
	pr, ok := jq.AsMap(prDoc)
	if !ok {
		return gitlabIdentity{}, gitlabIdentity{}, false
	}
	author, ok := gitlabNameID(pr["author"])
	if !ok {
		return gitlabIdentity{}, gitlabIdentity{}, false
	}
	return self, author, true
}

func gitlabDiscussionNotes(ctx context.Context, st *state, endpoint string) ([]map[string]any, bool) {
	discussions, ok := gitlabPagedRows(ctx, st, endpoint)
	if !ok {
		return nil, false
	}
	var notes []map[string]any
	for _, raw := range discussions {
		discussionNotes, ok := gitlabDiscussionNoteRows(raw)
		if !ok {
			return nil, false
		}
		notes = append(notes, discussionNotes...)
	}
	return notes, true
}

func gitlabDiscussionNoteRows(raw any) ([]map[string]any, bool) {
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

func (st *state) gitlabReactionComments(
	ctx context.Context, identity func(string) (gitlabIdentity, bool), notes []map[string]any,
	entries []any, reviewID, selfID, authorID string,
) ([]any, bool) {
	comments := make([]any, 0, len(notes))
	for _, note := range notes {
		if note["system"] == true {
			continue
		}
		row, poster, ok := gitlabReactionComment(note, reviewID)
		if !ok {
			return nil, false
		}
		if !st.attachMatchedGitLabReaction(ctx, identity, row, poster.id, selfID, authorID, entries, reviewID) {
			return nil, false
		}
		comments = append(comments, row)
	}
	return comments, true
}

func (st *state) attachMatchedGitLabReaction(
	ctx context.Context, identity func(string) (gitlabIdentity, bool),
	row map[string]any, posterID, selfID, authorID string,
	entries []any, reviewID string,
) bool {
	if posterID != selfID || !matchedReactionComment(row, entries, reviewID) {
		return true
	}
	row[gitlabAuthorKey] = authorID
	return st.attachGitLabReactions(ctx, identity, row)
}

// GitLab's --paginate emits one JSON array per page. Match the discussion
// reader's bounded-capture and strict-page guard so a cut or shapeless answer
// cannot become an empty reaction set.
func gitlabPagedRows(ctx context.Context, st *state, endpoint string) ([]any, bool) {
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
	if !gitlabPagesComplete(ctx, st, endpoint, docs) {
		return nil, false
	}
	return gitlabFlattenPages(docs)
}

// gitlabPagesComplete reports whether --paginate's pages are the whole set.
// --paginate follows the Link header alone, so a full final page may mean the
// header was missing: read the next page directly, and only an empty page
// proves the set is complete (an exact multiple of the page size).
func gitlabPagesComplete(ctx context.Context, st *state, endpoint string, docs []any) bool {
	last, ok := docs[len(docs)-1].([]any)
	if !ok {
		return false
	}
	if len(last) < gitlabPageSize {
		return true
	}
	stdout, _, ok := coreexec.Host(ctx, st.commander(), toolGlab, cmdAPI, endpoint+"&page="+strconv.Itoa(len(docs)+1))
	if !ok {
		return false
	}
	doc, err := jq.Decode([]byte(stdout))
	if err != nil {
		return false
	}
	rows, ok := doc.([]any)
	return ok && len(rows) == 0
}

func gitlabFlattenPages(docs []any) ([]any, bool) {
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

type gitlabIdentity struct {
	id       string
	username string
	bot      bool
}

func gitlabUser(raw any) (gitlabIdentity, bool) {
	user, ok := jq.AsMap(raw)
	if !ok {
		return gitlabIdentity{}, false
	}
	identity, ok := gitlabNameID(user)
	if !ok {
		return gitlabIdentity{}, false
	}
	bot, botOK := user["bot"].(bool)
	identity.bot = bot
	return identity, botOK
}

func gitlabNameID(raw any) (gitlabIdentity, bool) {
	user, ok := jq.AsMap(raw)
	if !ok {
		return gitlabIdentity{}, false
	}
	id := gitlabID(user[reactionIDKey])
	username, userOK := user["username"].(string)
	return gitlabIdentity{id: id, username: username}, id != "" && userOK && username != ""
}

func gitlabID(raw any) string {
	switch id := raw.(type) {
	case string:
		n, err := strconv.ParseInt(id, gitlabIDBase, gitlabIDBits)
		if err == nil && n > 0 {
			return strconv.FormatInt(n, gitlabIDBase)
		}
	case json.Number:
		n, err := id.Int64()
		if err == nil && n > 0 {
			return strconv.FormatInt(n, gitlabIDBase)
		}
	}
	return ""
}

func gitlabReactionComment(note map[string]any, reviewID string) (map[string]any, gitlabIdentity, bool) {
	id := gitlabID(note[reactionIDKey])
	body, bodyOK := note["body"].(string)
	author, ok := gitlabNameID(note["author"])
	if id == "" || !bodyOK || !ok {
		return nil, gitlabIdentity{}, false
	}
	position, _ := jq.AsMap(note["position"])
	// GitLab has no review ID for discussion notes, so the current review ID makes this match vacuous.
	return map[string]any{
		reactionIDKey: id, "body": body, "path": gitlabDiffPath(position), "pull_request_review_id": json.Number(reviewID),
		reactionUserKey: map[string]any{reactionLoginKey: author.username, reactionIDKey: author.id, gitlabIdentityKey: true},
	}, author, true
}

func (st *state) attachGitLabReactions(
	ctx context.Context, identity func(string) (gitlabIdentity, bool), comment map[string]any,
) bool {
	id, ok := comment[reactionIDKey].(string)
	if !ok {
		return false
	}
	// GitLab documents GET /projects/:id/merge_requests/:iid/notes/:note_id/award_emoji,
	// returning emoji name and user id: https://docs.gitlab.com/api/emoji_reactions/#list-all-emoji-reactions-for-a-comment
	endpoint := gitlabAPIPath(st.req.Repo, st.req.Pr, "/notes/"+id+"/award_emoji?per_page="+strconv.Itoa(gitlabPageSize))
	rows, ok := gitlabPagedRows(ctx, st, endpoint)
	if !ok {
		return false
	}
	users, ok := gitlabReactionRows(identity, rows)
	if !ok {
		return false
	}
	comment["reaction_users"] = users
	return true
}

func gitlabReactionRows(identity func(string) (gitlabIdentity, bool), rows []any) ([]any, bool) {
	users := make([]any, 0, len(rows))
	for _, raw := range rows {
		user, ok := gitlabReactionRow(identity, raw)
		if !ok {
			return nil, false
		}
		users = append(users, user)
	}
	return users, true
}

func gitlabReactionRow(identityForID func(string) (gitlabIdentity, bool), raw any) (map[string]any, bool) {
	reaction, ok := jq.AsMap(raw)
	if !ok {
		return nil, false
	}
	name, nameOK := reaction["name"].(string)
	user, ok := jq.AsMap(reaction[reactionUserKey])
	if !nameOK || name == "" || !ok {
		return nil, false
	}
	userID := gitlabID(user[reactionIDKey])
	if userID == "" {
		return nil, false
	}
	identity, ok := identityForID(userID)
	if !ok {
		return nil, false
	}
	return map[string]any{
		reactionUserKey: map[string]any{
			reactionLoginKey: identity.username, reactionIDKey: userID,
			gitlabIdentityKey: true, reactionBotKey: identity.bot,
		},
		reactionContentKey: gitlabReactionContent(name),
	}, true
}

func gitlabReactionIdentity(read func(string) (string, bool), userID string) (gitlabIdentity, bool) {
	userRaw, ok := read("users/" + userID)
	if !ok {
		return gitlabIdentity{}, false
	}
	userDoc, err := jq.Decode([]byte(userRaw))
	if err != nil {
		return gitlabIdentity{}, false
	}
	identity, ok := gitlabUser(userDoc)
	if !ok || identity.id != userID {
		return gitlabIdentity{}, false
	}
	return identity, true
}

func gitlabReactionContent(name string) string {
	switch name {
	case "thumbsup":
		return "+1"
	case "thumbsdown":
		return "-1"
	default:
		return name
	}
}
