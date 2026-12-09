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

func gitlabReactionHost(awards string) *bbHost {
	return &bbHost{routes: map[string]core.Result{
		glReactionSelf:        {Stdout: `{"id":10,"username":"verdict","bot":false}`},
		glReactionMR:          {Stdout: `{"author":{"id":44,"username":"alice","bot":false}}`},
		glReactionDiscussions: {Stdout: gitlabReactionDiscussions()},
		glReactionAward:       {Stdout: awards},
		"glab api users/10":   {Stdout: `{"id":10,"username":"renamed-poster","bot":false}`},
		"glab api users/22":   {Stdout: `{"id":22,"username":"reviewer","bot":false}`},
		"glab api users/23":   {Stdout: `{"id":23,"username":"general-only","bot":false}`},
		"glab api users/33":   {Stdout: `{"id":33,"username":"automation","bot":true}`},
		"glab api users/44":   {Stdout: `{"id":44,"username":"alice","bot":false}`},
	}}
}

func gitlabReactionDiscussions() string {
	return `[{"notes":[` +
		`{"id":101,"body":"` + strings.ReplaceAll(glReactionBody, "\n", `\n`) + `","author":{"id":10,"username":"poster"},"position":{"new_path":"notes.txt"}},` +
		`{"id":105,"system":true},` +
		`{"id":102,"body":"reviewer comment","author":{"id":22,"username":"reviewer"},"position":null},` +
		`{"id":103,"body":"` + strings.ReplaceAll(glReactionBody, "\n", `\n`) + `","author":{"id":22,"username":"reviewer"},"position":{"new_path":"notes.txt"}}` +
		`]}]`
}

func gitlabReactionEntries() []any {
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
	host := gitlabReactionHost(awards)
	st := bbState(host)
	st.provider = providerGitLab
	comments, author, ref := st.readGitLabReactions(t.Context(), gitlabReactionEntries(), "7")
	if ref != nil || author != "alice" {
		t.Fatalf("author %q, ref %v, calls %q", author, ref, host.calls)
	}
	got := reactionJSON(t, reactionProposals(gitlabReactionEntries(), comments, "7", "reason", author))
	want := `{"proposals":[` +
		`{"sig":"` + glReactionSig + `","proposed":"false-positive","claim":{"sig":"` + glReactionSig + `","status":"false-positive","rationale":"reason"},"reactor":"reviewer","role":"reviewer"},` +
		`{"sig":"` + glReactionSig + `","proposed":"helpful","claim":null,"reactor":"reviewer","role":"reviewer"}],"excluded":{"bot":1,"self":1,"author":1},"unmatched":1}`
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
		"second page": {Stdout: `[]` + "\n" + gitlabReactionDiscussions()},
		"malformed":   {Stdout: `{}`},
		"truncated":   {Stdout: `[]`, StdoutTruncated: true},
	} {
		t.Run(name, func(t *testing.T) {
			host := gitlabReactionHost(`[]`)
			host.routes[glReactionDiscussions] = answer
			st := bbState(host)
			st.provider = providerGitLab
			comments, _, ref := st.readGitLabReactions(t.Context(), gitlabReactionEntries(), "7")
			assertGitLabPageOutcome(t, name == "second page", comments, ref, 3)
		})
	}
}

func TestGitLabFullFinalPageIsCheckedAgainstTheNextPage(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		probe  *core.Result
		refuse bool
	}{
		"empty next page completes the set": {probe: &core.Result{Stdout: `[]`}},
		"rows on the next page refuse":      {probe: &core.Result{Stdout: `[{"notes":[]}]`}, refuse: true},
		"unreadable next page refuses":      {probe: &core.Result{Stdout: `{}`}, refuse: true},
		"unanswered next page refuses":      {refuse: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			comments, ref := gitlabFullPageRead(t, tc.probe)
			if refused := ref != nil && ref.Code == codeThreadsFailed && len(comments) == 0; refused != tc.refuse {
				t.Fatalf("comments %d, ref %v; want refused=%v", len(comments), ref, tc.refuse)
			}
		})
	}
}

// gitlabFullPageRead reads a single full discussions page whose next page
// answers probe (nil leaves it unrouted).
func gitlabFullPageRead(t *testing.T, probe *core.Result) ([]any, *core.RefusalError) {
	t.Helper()
	row := `{"notes":[]}`
	host := gitlabReactionHost(`[]`)
	host.routes[glReactionDiscussions] = core.Result{
		Stdout: `[` + strings.TrimSuffix(strings.Repeat(row+`,`, gitlabPageSize), `,`) + `]`,
	}
	if probe != nil {
		host.routes["glab api "+glReactionBase+"/discussions?per_page=100&page=2"] = *probe
	}
	st := bbState(host)
	st.provider = providerGitLab
	comments, _, ref := st.readGitLabReactions(t.Context(), gitlabReactionEntries(), "7")
	return comments, ref
}

func TestGitLabReactionIdentityIsMemoizedAcrossNotes(t *testing.T) {
	t.Parallel()
	secondNote := `{"id":104,"body":"` + strings.ReplaceAll(glReactionBody, "\n", `\n`) + `","author":{"id":10,"username":"poster"},"position":{"new_path":"notes.txt"}}`
	host := gitlabReactionHost(`[{"name":"thumbsup","user":{"id":22,"username":"reviewer"}}]`)
	host.routes[glReactionDiscussions] = core.Result{Stdout: strings.Replace(gitlabReactionDiscussions(), `]}]`, `,`+secondNote+`]}]`, 1)}
	host.routes["glab api "+glReactionBase+"/notes/104/award_emoji?per_page=100 --paginate"] = host.routes[glReactionAward]
	st := bbState(host)
	st.provider = providerGitLab
	_, _, ref := st.readGitLabReactions(t.Context(), gitlabReactionEntries(), "7")
	if ref != nil {
		t.Fatalf("read reactions: %s %s", ref.Code, ref.Message)
	}
	reads := 0
	for _, call := range host.calls {
		if call == "glab api users/22" {
			reads++
		}
	}
	if reads != 1 {
		t.Fatalf("users/22 reads = %d; want 1 across both notes", reads)
	}
}

func TestGitLabGeneralNoteAuthorIsNotReviewer(t *testing.T) {
	t.Parallel()
	generalNote := `{"id":106,"body":"general note","author":{"id":23,"username":"general-only"},"position":null}`
	host := gitlabReactionHost(`[{"name":"thumbsup","user":{"id":23,"username":"general-only"}}]`)
	host.routes[glReactionDiscussions] = core.Result{Stdout: `[{"notes":[` +
		`{"id":101,"body":"` + strings.ReplaceAll(glReactionBody, "\n", `\n`) + `","author":{"id":10,"username":"poster"},"position":{"new_path":"notes.txt"}},` +
		generalNote + `]}]`}
	st := bbState(host)
	st.provider = providerGitLab
	comments, author, ref := st.readGitLabReactions(t.Context(), gitlabReactionEntries(), "7")
	if ref != nil {
		t.Fatalf("read reactions: %s %s", ref.Code, ref.Message)
	}
	got := reactionJSON(t, reactionProposals(gitlabReactionEntries(), comments, "7", "", author))
	if !strings.Contains(got, `"reactor":"general-only","role":"other"`) {
		t.Fatalf("general-note-only author result = %s; want role other", got)
	}
}

func TestGitLabIdentityGuardsRefuse(t *testing.T) {
	t.Parallel()
	for name, mutate := range map[string]func(*bbHost){
		"user missing bot field": func(host *bbHost) {
			host.routes["glab api users/22"] = core.Result{Stdout: `{"id":22,"username":"reviewer"}`}
		},
		"user id mismatch": func(host *bbHost) {
			host.routes["glab api users/22"] = core.Result{Stdout: `{"id":23,"username":"reviewer","bot":false}`}
		},
		"MR author missing id": func(host *bbHost) {
			host.routes[glReactionMR] = core.Result{Stdout: `{"author":{"username":"alice"}}`}
		},
	} {
		t.Run(name, func(t *testing.T) {
			host := gitlabReactionHost(`[{"name":"thumbsup","user":{"id":22,"username":"reviewer"}}]`)
			mutate(host)
			st := bbState(host)
			st.provider = providerGitLab
			_, _, ref := st.readGitLabReactions(t.Context(), gitlabReactionEntries(), "7")
			if ref == nil || ref.Code != codeThreadsFailed {
				t.Fatalf("refusal = %v; want threads-failed", ref)
			}
		})
	}
}

func TestGitLabAwardPagesAreFollowedAndMalformedPagesRefuse(t *testing.T) {
	t.Parallel()
	for name, answer := range map[string]core.Result{
		"reaction malformed": {Stdout: `{}`},
		"reaction truncated": {Stdout: `[]`, StdoutTruncated: true},
	} {
		t.Run(name, func(t *testing.T) {
			host := gitlabReactionHost(answer.Stdout)
			host.routes[glReactionAward] = answer
			st := bbState(host)
			st.provider = providerGitLab
			comments, _, ref := st.readGitLabReactions(t.Context(), gitlabReactionEntries(), "7")
			assertGitLabPageOutcome(t, false, comments, ref, 3)
		})
	}
}

func TestGitLabAwardSecondPageVotesSurvive(t *testing.T) {
	t.Parallel()
	host := gitlabReactionHost(`[{"name":"thumbsup","user":{"id":22,"username":"reviewer"}}]` + "\n" +
		`[{"name":"thumbsdown","user":{"id":22,"username":"reviewer"}}]`)
	st := bbState(host)
	st.provider = providerGitLab
	comments, _, ref := st.readGitLabReactions(t.Context(), gitlabReactionEntries(), "7")
	if ref != nil {
		t.Fatalf("read reactions: %s %s", ref.Code, ref.Message)
	}
	got := reactionJSON(t, reactionProposals(gitlabReactionEntries(), comments, "7", "reason", "alice"))
	if !strings.Contains(got, `"proposed":"helpful"`) || !strings.Contains(got, `"proposed":"false-positive"`) {
		t.Fatalf("page votes = %s; want both page votes", got)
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
	host := gitlabReactionHost(`[{"name":"thumbsup","user":{"id":22,"username":"reviewer"}}]`)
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
