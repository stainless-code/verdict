package calibratecore

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	threadscore "github.com/stainless-code/verdict/internal/core/threads"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
)

const (
	reactionUserKey    = "user"
	reactionLoginKey   = "login"
	reactionIDKey      = "id"
	reactionContentKey = "content"
	reactionBotKey     = "bot"
	excludedBot        = "bot"
	excludedSelf       = "self"
	excludedAuthor     = "author"
)

func (st *state) runReactions(ctx context.Context, dir string) (*Response, *core.RefusalError) {
	if reactionsUnsupported(dir) {
		return nil, st.withWarnings(reactionsRefusal(dir))
	}
	st.provider = cmp.Or(readcommon.ProviderOf(dir), providerGitHub)
	entries, reviewID, _, ref := st.liveBundle(dir)
	if ref != nil {
		return nil, ref
	}
	comments, author, ref := st.readReactionComments(ctx, entries, reviewID)
	if ref != nil {
		return nil, ref
	}
	result := reactionProposals(entries, comments, reviewID, strings.TrimSpace(st.req.ReactionReason), author)
	st.human(jq.PrettyOrdered(result))
	st.human("reaction proposals only — review helpful signals; submit reasoned false-positive claims through triage")
	return &Response{
		Repo: st.req.Repo, Pr: st.req.Pr, At: st.req.TimeUTC(), Next: "review proposals before triage",
		Warnings: st.warnings, Data: &Data{reactions: result},
	}, nil
}

func reactionsUnsupported(dir string) bool {
	return isLocalDir(dir) || !bundleCapabilities(dir).Reactions
}

func bundleCapabilities(dir string) core.HostCapabilities {
	return core.CapabilitiesFor(cmp.Or(readcommon.ProviderOf(dir), providerGitHub))
}

func reactionsRefusal(dir string) *core.RefusalError {
	const message = "calibrate --reactions supports posted GitHub, GitLab, Forgejo and Azure DevOps reviews only"
	if reason := bundleCapabilities(dir).ReactionsReason(); reason != "" && !isLocalDir(dir) {
		return &core.RefusalError{Code: codeProviderUnimplemented, Message: core.Msgf("%s (%s)", message, reason)}
	}
	return &core.RefusalError{Code: codeProviderUnimplemented, Message: message}
}

func (st *state) reactionRead(ctx context.Context, endpoint string) ([]any, bool) {
	stdout, _, ok := coreexec.Gh(ctx, st.commander(), cmdAPI, endpoint, "--paginate", "--slurp")
	if !ok {
		return nil, false
	}
	doc, err := jq.Decode([]byte(stdout))
	if err != nil {
		return nil, false
	}
	return threadscore.ReactionPages(doc), true
}

func (st *state) reactionReadFailed() *core.RefusalError {
	return st.withWarnings(&core.RefusalError{Code: codeThreadsFailed, Message: "could not read posted reaction identities"})
}

func (st *state) readReactionComments(ctx context.Context, entries []any, reviewID string) ([]any, string, *core.RefusalError) {
	switch st.provider {
	case providerGitLab:
		return st.readGitLabReactions(ctx, entries, reviewID)
	case providerForgejo:
		return st.readForgejoReactions(ctx, entries, reviewID)
	case providerAzure:
		return st.readAzureReactions(ctx, entries, reviewID)
	}
	base := "repos/" + st.req.Repo
	comments, ok := threadscore.ReviewComments(ctx, st.reactionRead, st.req.Repo, st.req.Pr)
	if !ok {
		return nil, "", st.reactionReadFailed()
	}
	author, ref := st.reactionPRAuthor(ctx, base)
	if ref != nil {
		return nil, "", ref
	}
	if ref := st.attachMatchedReactions(ctx, base, comments, entries, reviewID); ref != nil {
		return nil, "", ref
	}

	return comments, author, nil
}

func (st *state) reactionPRAuthor(ctx context.Context, base string) (string, *core.RefusalError) {
	rows, ok := st.reactionRead(ctx, base+"/pulls/"+st.req.Pr)
	if !ok || len(rows) != 1 {
		return "", st.reactionReadFailed()
	}
	pr, ok := jq.AsMap(rows[0])
	if !ok {
		return "", st.reactionReadFailed()
	}
	author, _ := threadscore.ReactionUser(pr[reactionUserKey])
	if author == "" {
		return "", st.reactionReadFailed()
	}
	return author, nil
}

func (st *state) attachReactionUsers(ctx context.Context, base string, m map[string]any) *core.RefusalError {
	author, _ := threadscore.ReactionUser(m[reactionUserKey])
	id, ok := readcommon.NumVal(m["id"])
	if author == "" || !ok || id <= 0 {
		return st.reactionReadFailed()
	}
	reactions, ok := st.reactionRead(ctx, fmt.Sprintf("%s/pulls/comments/%.0f/reactions", base, id))
	if !ok {
		return st.reactionReadFailed()
	}
	threadscore.WithReactions(m, reactions)
	return nil
}

func matchedReactionComment(m map[string]any, entries []any, reviewID string) bool {
	for _, entry := range entries {
		if reactionCommentMatches(m, entry, reviewID) {
			return true
		}
	}
	return false
}

func reactionCommentMatches(m map[string]any, entry any, reviewID string) bool {
	sig, ok := threadscore.FindingSig(jq.StrOf(m["body"]))
	return ok && sig == readcommon.FieldOf(entry, keySig) && readcommon.FieldOf(entry, "kind") == "inline" &&
		jq.R(m["pull_request_review_id"]) == reviewID &&
		readcommon.Cmp(m["path"], readcommon.FieldOf(entry, "path")) == 0
}

type reactionSignals struct {
	proposals         []any
	bot, self, author int
	unmatched         int
}

func reactionProposals(entries, comments []any, reviewID, reason, author string) *jq.Obj {
	result := &reactionSignals{proposals: []any{}}
	reviewers := reactionReviewers(comments)
	for _, comment := range comments {
		result.matchEntries(comment, entries, reviewID, reason, author, reviewers)
	}

	slices.SortStableFunc(result.proposals, func(a, b any) int { return strings.Compare(jq.PrettyOrdered(a), jq.PrettyOrdered(b)) })
	return jq.NewObj("proposals", result.proposals, "excluded", jq.NewObj("bot", result.bot, "self", result.self, "author", result.author),
		"unmatched", result.unmatched)
}

func reactionReviewers(comments []any) map[string]bool {
	reviewers := map[string]bool{}
	for _, comment := range comments {
		if m, ok := jq.AsMap(comment); ok {
			user, _ := jq.AsMap(m[reactionUserKey])
			if user[gitlabIdentityKey] == true && jq.StrOf(m["path"]) == "" {
				continue
			}
			login, _ := threadscore.ReactionUser(m[reactionUserKey])
			reviewers[strings.ToLower(login)] = true
		}
	}
	return reviewers
}

func (r *reactionSignals) addComment(m map[string]any, entry any, reason, author string, reviewers map[string]bool) {
	poster, _ := threadscore.ReactionUser(m[reactionUserKey])
	posterID := ""
	authorID := ""
	if user, ok := jq.AsMap(m[reactionUserKey]); ok && user[gitlabIdentityKey] == true {
		posterID = jq.StrOf(user[reactionIDKey])
		authorID = jq.StrOf(m[gitlabAuthorKey])
	}
	users, ok := m["reaction_users"].([]any)
	if !ok {
		return
	}
	for _, raw := range users {
		if reaction, ok := raw.(map[string]any); ok {
			r.addReaction(reaction, entry, poster, posterID, authorID, reason, author, reviewers)
		}
	}
}

func (r *reactionSignals) addReaction(
	reaction map[string]any, entry any, poster, posterID, authorID, reason, author string, reviewers map[string]bool,
) {
	login, excluded := reactionReactor(reaction[reactionUserKey], poster, posterID, authorID)
	switch excluded {
	case excludedBot:
		r.bot++
		return
	case excludedSelf:
		r.self++
		return
	case excludedAuthor:
		r.author++
		return
	}
	if login == "" {
		return
	}
	proposed, claim := reactionClaim(reaction[reactionContentKey], entry, reason)
	if proposed == "" {
		return
	}
	role := reactionRole(login, author, reviewers)
	r.proposals = append(r.proposals, jq.NewObj(keySig, readcommon.FieldOf(entry, keySig), "proposed", proposed,
		"claim", claim, "reactor", login, "role", role))
}

func reactionReactor(raw any, poster, posterID, authorID string) (string, string) {
	user, ok := jq.AsMap(raw)
	if ok && user[gitlabIdentityKey] == true {
		return gitLabReactionReactor(user, posterID, authorID)
	}
	login, bot := threadscore.ReactionUser(raw)
	if bot {
		return login, excludedBot
	}
	if strings.EqualFold(login, poster) {
		return login, excludedSelf
	}
	return login, ""
}

func gitLabReactionReactor(user map[string]any, posterID, authorID string) (string, string) {
	login := jq.StrOf(user[reactionLoginKey])
	if user[reactionBotKey] == true {
		return login, excludedBot
	}
	id := jq.StrOf(user[reactionIDKey])
	if id == posterID {
		return login, excludedSelf
	}
	if id == authorID {
		return login, excludedAuthor
	}
	return login, ""
}

func reactionRole(login, author string, reviewers map[string]bool) string {
	if strings.EqualFold(login, author) {
		return "pr-author"
	}
	if reviewers[strings.ToLower(login)] {
		return "reviewer"
	}
	return "other"
}

func reactionClaim(content any, entry any, reason string) (string, any) {
	switch content {
	case "+1":
		return "helpful", nil
	case "-1":
		if reason != "" {
			return "false-positive", core.TriageClaim{
				Sig: jq.StrOf(readcommon.FieldOf(entry, keySig)), Status: "false-positive", Rationale: reason,
			}
		}
	}
	return "", nil
}

func (st *state) attachMatchedReactions(ctx context.Context, base string, comments, entries []any, reviewID string) *core.RefusalError {
	for _, comment := range comments {
		m, ok := comment.(map[string]any)
		if !ok || !matchedReactionComment(m, entries, reviewID) {
			continue
		}
		if ref := st.attachReactionUsers(ctx, base, m); ref != nil {
			return ref
		}
	}
	return nil
}

func (r *reactionSignals) matchEntries(comment any, entries []any, reviewID, reason, author string, reviewers map[string]bool) {
	m, ok := jq.AsMap(comment)
	if !ok {
		r.unmatched++
		return
	}
	for _, entry := range entries {
		if reactionCommentMatches(m, entry, reviewID) {
			r.addComment(m, entry, reason, author, reviewers)
			return
		}
	}
	r.unmatched++
}
