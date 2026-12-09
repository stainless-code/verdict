package calibratecore

import (
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
)

const (
	glReactionBase        = "projects/acme%2Fapp/merge_requests/7"
	glReactionSelf        = "glab api user"
	glReactionMR          = "glab api " + glReactionBase
	glReactionDiscussions = "glab api " + glReactionBase + "/discussions?per_page=100 --paginate"
	glReactionAward       = "glab api " + glReactionBase + "/notes/101/award_emoji?per_page=100 --paginate"
	glReactionSig         = "0123456789abcdef0123456789abcdef01234567"
	glReactionBody        = "finding\n\n<!-- verdict-finding sig=" + glReactionSig + " -->"
)

func gitLabReactionHost(awards string) *bbHost {
	return &bbHost{routes: map[string]core.Result{
		glReactionSelf:        {Stdout: `{"id":10,"username":"verdict","bot":false}`},
		glReactionMR:          {Stdout: `{"author":{"id":44,"username":"alice","bot":false}}`},
		glReactionDiscussions: {Stdout: gitLabReactionDiscussions()},
		glReactionAward:       {Stdout: awards},
		"glab api users/10":   {Stdout: `{"id":10,"username":"renamed-poster","bot":false}`},
		"glab api users/22":   {Stdout: `{"id":22,"username":"reviewer","bot":false}`},
		"glab api users/33":   {Stdout: `{"id":33,"username":"automation","bot":true}`},
		"glab api users/44":   {Stdout: `{"id":44,"username":"alice","bot":false}`},
	}}
}

func gitLabReactionDiscussions() string {
	return `[{"notes":[` +
		`{"id":101,"body":"` + strings.ReplaceAll(glReactionBody, "\n", `\n`) + `","author":{"id":10,"username":"poster"},"position":{"new_path":"notes.txt"}},` +
		`{"id":102,"body":"reviewer comment","author":{"id":22,"username":"reviewer"},"position":null},` +
		`{"id":103,"body":"` + strings.ReplaceAll(glReactionBody, "\n", `\n`) + `","author":{"id":22,"username":"reviewer"},"position":{"new_path":"notes.txt"}}` +
		`]}]`
}

func gitLabReactionEntries() []any {
	return []any{jq.NewObj("kind", "inline", "sig", glReactionSig, "path", "notes.txt")}
}

func TestGitLabReactionsCountReviewerThumbsAndExcludeByID(t *testing.T) {
	t.Parallel()
	awards := `[` +
		`{"name":"thumbsup","user":{"id":22,"username":"reviewer"}},` +
		`{"name":"thumbsdown","user":{"id":22,"username":"reviewer"}},` +
		`{"name":"thumbsup","user":{"id":10,"username":"not-the-poster-name"}},` +
		`{"name":"thumbsdown","user":{"id":33,"username":"not-a-bot-name"}},` +
		`{"name":"thumbsup","user":{"id":44,"username":"alice"}},` +
		`{"name":"heart","user":{"id":22,"username":"reviewer"}}` + `]`
	host := gitLabReactionHost(awards)
	st := bbState(host)
	st.provider = providerGitLab
	comments, author, ref := st.readGitLabReactions(t.Context(), gitLabReactionEntries(), "7")
	if ref != nil || author != "alice" {
		t.Fatalf("author %q, ref %v, calls %q", author, ref, host.calls)
	}
	got := reactionJSON(t, reactionProposals(gitLabReactionEntries(), comments, "7", "reason", author))
	want := `{"proposals":[` +
		`{"sig":"` + glReactionSig + `","proposed":"false-positive","claim":{"sig":"` + glReactionSig + `","status":"false-positive","rationale":"reason"},"reactor":"reviewer","role":"reviewer"},` +
		`{"sig":"` + glReactionSig + `","proposed":"helpful","claim":null,"reactor":"reviewer","role":"reviewer"}],"excluded":{"bot":1,"self":1},"unmatched":1}`
	if got != want {
		t.Fatalf("proposals = %s\nwant       %s", got, want)
	}
	for _, call := range host.calls {
		if strings.Contains(call, "/notes/102/award_emoji") || strings.Contains(call, "/notes/103/award_emoji") {
			t.Fatal("read reactions from a reviewer-authored note")
		}
	}
}

func TestGitLabDiscussionPagesAreFollowedAndMalformedPagesRefuse(t *testing.T) {
	t.Parallel()
	for name, answer := range map[string]core.Result{
		"second page": {Stdout: `[]` + "\n" + gitLabReactionDiscussions()},
		"malformed":   {Stdout: `{}`},
		"truncated":   {Stdout: `[]`, StdoutTruncated: true},
	} {
		t.Run(name, func(t *testing.T) {
			host := gitLabReactionHost(`[]`)
			host.routes[glReactionDiscussions] = answer
			st := bbState(host)
			st.provider = providerGitLab
			comments, _, ref := st.readGitLabReactions(t.Context(), gitLabReactionEntries(), "7")
			assertGitLabPageOutcome(t, name == "second page", comments, ref, 3)
		})
	}
}

func TestGitLabAwardPagesAreFollowedAndMalformedPagesRefuse(t *testing.T) {
	t.Parallel()
	for name, answer := range map[string]core.Result{
		"reaction second page": {Stdout: `[]` + "\n" + `[{"name":"thumbsup","user":{"id":22,"username":"reviewer"}}]`},
		"reaction malformed":   {Stdout: `{}`},
		"reaction truncated":   {Stdout: `[]`, StdoutTruncated: true},
	} {
		t.Run(name, func(t *testing.T) {
			host := gitLabReactionHost(answer.Stdout)
			host.routes[glReactionAward] = answer
			st := bbState(host)
			st.provider = providerGitLab
			comments, _, ref := st.readGitLabReactions(t.Context(), gitLabReactionEntries(), "7")
			assertGitLabPageOutcome(t, name == "reaction second page", comments, ref, 3)
		})
	}
}

func assertGitLabPageOutcome(t *testing.T, followed bool, comments []any, ref *core.RefusalError, wantComments int) {
	t.Helper()
	if followed {
		if ref != nil || len(comments) != wantComments {
			t.Fatalf("comments %d, ref %v", len(comments), ref)
		}
		return
	}
	if ref == nil || ref.Code != codeThreadsFailed {
		t.Fatalf("comments %d, ref %v; want refusal", len(comments), ref)
	}
}

func TestGitLabCalibrateReactionsUsesAwardEmoji(t *testing.T) {
	t.Parallel()
	root := writeMatchBundle(t, providerGitLab, glReactionSig)
	host := gitLabReactionHost(`[{"name":"thumbsup","user":{"id":22,"username":"reviewer"}}]`)
	resp, ref := Run(t.Context(), &Request{
		Runtime: &core.Runtime{Commander: host}, Repo: "acme/app", Pr: "7", RepoRoot: root, Reactions: true,
	})
	if ref != nil {
		t.Fatalf("calibrate refused: %s %s", ref.Code, ref.Message)
	}
	got := reactionJSON(t, resp.Data.reactions)
	if !strings.Contains(got, `"reactor":"reviewer","role":"reviewer"`) || !strings.Contains(got, `"proposed":"helpful"`) {
		t.Fatalf("reaction result = %s", got)
	}
}
