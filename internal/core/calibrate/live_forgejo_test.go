package calibratecore

import (
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
)

const (
	fjOld     = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	fjNew     = "cccccccccccccccccccccccccccccccccccccccc"
	fjRepo    = "https://forgejo.invalid/api/v1/repos/acme/app"
	fjPull    = fjRepo + "/pulls/7"
	fjRead    = "curl --config - -sf "
	fjCompare = fjRead + fjRepo + "/compare/" + fjOld + "..." + fjNew
	fjSig     = "0123456789abcdef0123456789abcdef01234567"
)

// fjState is a calibrate state over a scripted Forgejo host.
func fjState(host *bbHost) *state {
	req := &Request{}
	req.ReadRequest = core.ReadRequest{
		Repo: "acme/app", Pr: "7",
		Runtime: &core.Runtime{Commander: host, Env: map[string]string{"FORGEJO_HOST": "https://forgejo.invalid", "FORGEJO_TOKEN": "tok"}},
	}
	return &state{req: req}
}

func TestForgejoChangedFiles(t *testing.T) {
	t.Parallel()
	host := &bbHost{routes: map[string]core.Result{fjCompare: {Stdout: `{"files":[{"filename":"a.go"},{"filename":"b/c.go"}]}`}}}
	st := fjState(host)
	got := forgejoLiveChanged(t.Context(), st, fjOld, fjNew)
	if !slices.Equal(got, []any{"a.go", "b/c.go"}) || len(st.warnings) != 0 {
		t.Fatalf("files %v, warnings %q", got, st.warnings)
	}
}

// TestForgejoChangedFilesFailsToNoEvidence: a compare that could not be read in
// full is no evidence, with the warning every host's compare gives.
func TestForgejoChangedFilesFailsToNoEvidence(t *testing.T) {
	t.Parallel()
	for name, answer := range map[string]core.Result{
		"failed":     {Stderr: "HTTP 404", ExitCode: 1},
		"empty":      {},
		"no list":    {Stdout: `{}`},
		"null list":  {Stdout: `{"files":null}`},
		"no name":    {Stdout: `{"files":[{"status":"modified"}]}`},
		"not a diff": {Stdout: `[]`},
	} {
		host := &bbHost{routes: map[string]core.Result{fjCompare: answer}}
		st := fjState(host)
		got := forgejoLiveChanged(t.Context(), st, fjOld, fjNew)
		if len(got) != 0 || len(st.warnings) != 1 || !strings.Contains(st.warnings[0], "compare unavailable") {
			t.Errorf("%s: files %v, warnings %q", name, got, st.warnings)
		}
	}
}

// TestForgejoChangedFilesSplicesOnlyCommitIds: the reviewed head comes from a
// file in the bundle, and reaches the URL only as a whole commit id.
func TestForgejoChangedFilesSplicesOnlyCommitIds(t *testing.T) {
	t.Parallel()
	for _, head0 := range []string{"", "abc", "../../user", fjOld + "/..", strings.ToUpper(fjOld), fjOld + "0", "a?b=c"} {
		host := &bbHost{routes: map[string]core.Result{}}
		st := fjState(host)
		if got := forgejoLiveChanged(t.Context(), st, head0, fjNew); len(got) != 0 || len(host.calls) != 0 || len(st.warnings) != 1 {
			t.Errorf("%q: files %v, calls %q, warnings %q", head0, got, host.calls, st.warnings)
		}
	}
	host := &bbHost{routes: map[string]core.Result{}}
	if got := forgejoLiveChanged(t.Context(), fjState(host), fjNew, fjNew); len(got) != 0 || len(host.calls) != 0 {
		t.Errorf("an unchanged head read %v with %q", got, host.calls)
	}
}

func TestForgejoLivePR(t *testing.T) {
	t.Parallel()
	pr := func(state string, merged bool) string {
		m := "false"
		if merged {
			m = "true"
		}
		return `{"state":"` + state + `","merged":` + m + `,"draft":false,"head":{"sha":"` + fjNew + `"}}`
	}
	for _, tc := range []struct {
		name, answer, state string
		ok                  bool
	}{
		{name: "open", answer: pr("open", false), state: "OPEN", ok: true},
		{name: "merged", answer: pr("closed", true), state: "MERGED", ok: true},
		{name: "closed", answer: pr("closed", false), state: "CLOSED", ok: true},
		{name: "no head", answer: `{"state":"open","merged":false,"draft":false}`},
		{name: "short head", answer: `{"state":"open","merged":false,"draft":false,"head":{"sha":"abc"}}`},
		{name: "empty", answer: ``},
		{name: "not an object", answer: `[]`},
	} {
		fjCheckLivePR(t, tc.name, tc.answer, tc.state, tc.ok)
	}
	host := &bbHost{routes: map[string]core.Result{}}
	if _, ref := forgejoLivePR(t.Context(), fjState(host)); ref == nil {
		t.Error("an unreachable host read as a live pull request")
	}
}

// fjCheckLivePR grades one pull request answer: a good one folds onto the
// canonical keys, a bad one is the typed refusal and never a partial read.
func fjCheckLivePR(t *testing.T, name, answer, state string, ok bool) {
	t.Helper()
	host := &bbHost{routes: map[string]core.Result{fjRead + fjPull: {Stdout: answer}}}
	live, ref := forgejoLivePR(t.Context(), fjState(host))
	if !ok {
		if ref == nil || ref.Code != codePRReadFailed {
			t.Errorf("%s: live %v, ref %v; want %s", name, live, ref, codePRReadFailed)
		}
		return
	}
	if ref != nil || live[liveState] != state || live[liveHeadRefOid] != fjNew {
		t.Errorf("%s: live %v, ref %v", name, live, ref)
	}
}

// fjReactionHost scripts one posted review (301) with the finding comment 11,
// a reply, and the reactions on the finding.
func fjReactionHost(reactions string) *bbHost {
	finding := `{"id":11,"pull_request_review_id":301,"path":"x.go","position":3,"user":{"login":"poster"},` +
		`"body":"finding\n\n<!-- verdict-finding sig=` + fjSig + ` -->","created_at":"2026-01-01T00:00:00Z"}`
	reply := `{"id":12,"pull_request_review_id":301,"path":"x.go","position":3,"user":{"login":"poster"},` +
		`"body":"thanks","created_at":"2026-01-02T00:00:00Z"}`
	return &bbHost{routes: map[string]core.Result{
		fjRead + fjPull: {Stdout: `{"state":"open","merged":false,"draft":false,"head":{"sha":"` + fjNew + `"},"user":{"login":"alice"}}`},
		fjRead + "-i " + fjPull + "/reviews?limit=50&page=1": {
			Stdout: "HTTP/2 200 \r\nX-Total-Count: 1\r\n\r\n" + `[{"id":301,"state":"COMMENT"}]`,
		},
		fjRead + fjPull + "/reviews/301/comments":         {Stdout: `[` + finding + `,` + reply + `]`},
		fjRead + fjRepo + "/issues/comments/11/reactions": {Stdout: reactions},
	}}
}

func fjEntries() []any {
	return []any{jq.NewObj("kind", "inline", "sig", fjSig, "path", "x.go")}
}

func TestForgejoReactionsNormaliseIntoProposals(t *testing.T) {
	t.Parallel()
	host := fjReactionHost(`[{"user":{"login":"bob"},"content":"+1"},{"user":{"login":"poster"},"content":"+1"},` +
		`{"user":{"login":"alice"},"content":"-1"},{"user":{"login":"ci[bot]"},"content":"+1"},{"user":{"login":"bob"},"content":"heart"}]`)
	comments, author, ref := fjState(host).readForgejoReactions(t.Context(), fjEntries(), "301")
	if ref != nil || author != "alice" || len(comments) != 2 {
		t.Fatalf("comments %d, author %q, ref %v", len(comments), author, ref)
	}
	got := reactionJSON(t, reactionProposals(fjEntries(), comments, "301", "not a defect", author))
	want := `{"proposals":[` +
		`{"sig":"` + fjSig + `","proposed":"false-positive","claim":{"sig":"` + fjSig + `","status":"false-positive","rationale":"not a defect"},"reactor":"alice","role":"pr-author"},` +
		`{"sig":"` + fjSig + `","proposed":"helpful","claim":null,"reactor":"bob","role":"other"}],` +
		`"excluded":{"bot":1,"self":1,"author":0},"unmatched":1}`
	if got != want {
		t.Fatalf("proposals = %s\nwant       %s", got, want)
	}
}

// TestForgejoReactionsFailClosed: a read that did not answer is a refusal,
// never a smaller set of reactions.
func TestForgejoReactionsFailClosed(t *testing.T) {
	t.Parallel()
	for name, mutate := range map[string]func(*bbHost){
		"reactions failed": func(h *bbHost) {
			h.routes[fjRead+fjRepo+"/issues/comments/11/reactions"] = core.Result{Stderr: "boom", ExitCode: 1}
		},
		"reactions garbled": func(h *bbHost) { h.routes[fjRead+fjRepo+"/issues/comments/11/reactions"] = core.Result{Stdout: `{}`} },
		"reaction no user": func(h *bbHost) {
			h.routes[fjRead+fjRepo+"/issues/comments/11/reactions"] = core.Result{Stdout: `[{"content":"+1"}]`}
		},
		"poster names no login": func(h *bbHost) {
			h.routes[fjRead+fjPull+"/reviews/301/comments"] = core.Result{Stdout: `[{"id":11,"pull_request_review_id":301,"path":"x.go","position":3,"user":{},` +
				`"body":"finding\n\n<!-- verdict-finding sig=` + fjSig + ` -->","created_at":"2026-01-01T00:00:00Z"}]`}
		},
		"comments failed": func(h *bbHost) {
			h.routes[fjRead+fjPull+"/reviews/301/comments"] = core.Result{Stderr: "boom", ExitCode: 1}
		},
		"reviews no total": func(h *bbHost) {
			h.routes[fjRead+"-i "+fjPull+"/reviews?limit=50&page=1"] = core.Result{Stdout: "HTTP/2 200 \r\n\r\n[]"}
		},
		"no author": func(h *bbHost) {
			h.routes[fjRead+fjPull] = core.Result{Stdout: `{"state":"open","merged":false,"draft":false,"head":{"sha":"` + fjNew + `"}}`}
		},
		"pull failed": func(h *bbHost) { h.routes[fjRead+fjPull] = core.Result{Stderr: "boom", ExitCode: 1} },
	} {
		host := fjReactionHost(`[{"user":{"login":"bob"},"content":"+1"}]`)
		mutate(host)
		if comments, _, ref := fjState(host).readForgejoReactions(t.Context(), fjEntries(), "301"); ref == nil || ref.Code != codeThreadsFailed {
			t.Errorf("%s: %d comment(s), ref %v", name, len(comments), ref)
		}
	}
}

func TestForgejoNoReactionsIsAnEmptyList(t *testing.T) {
	t.Parallel()
	comments, _, ref := fjState(fjReactionHost(`null`)).readForgejoReactions(t.Context(), fjEntries(), "301")
	if ref != nil || len(comments) != 2 {
		t.Fatalf("comments %d, ref %v", len(comments), ref)
	}
	got := reactionJSON(t, reactionProposals(fjEntries(), comments, "301", "", "alice"))
	if got != `{"proposals":[],"excluded":{"bot":0,"self":0,"author":0},"unmatched":1}` {
		t.Errorf("proposals = %s", got)
	}
}

func TestForgejoReactionsRefuseABadTargetBeforeAnyRead(t *testing.T) {
	t.Parallel()
	host := &bbHost{routes: map[string]core.Result{}}
	st := fjState(host)
	st.req.Repo = "acme/../app"
	if _, _, ref := st.readForgejoReactions(t.Context(), fjEntries(), "301"); ref == nil || len(host.calls) != 0 {
		t.Errorf("ref %v after %d call(s)", ref, len(host.calls))
	}
}
