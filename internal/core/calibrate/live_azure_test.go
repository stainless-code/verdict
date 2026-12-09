package calibratecore

import (
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
)

const (
	azOld     = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	azNew     = "cccccccccccccccccccccccccccccccccccccccc"
	azOrg     = "https://dev.azure.com/acme"
	azRepo    = azOrg + "/acme/_apis/git/repositories/app"
	azPull    = azRepo + "/pullRequests/7"
	azRead    = "az rest --method get --resource 499b84ac-1321-427f-aa17-267ca6975798 --url "
	azSig     = "0123456789abcdef0123456789abcdef01234567"
	azCompare = azRead + azRepo + "/diffs/commits?baseVersion=" + azOld + "&baseVersionType=commit&targetVersion=" +
		azNew + "&targetVersionType=commit&$top=1000&api-version=7.1"
	azPullRoute    = azRead + azPull + "?api-version=7.1"
	azIterRoute    = azRead + azPull + "/iterations?api-version=7.1"
	azThreadsRoute = azRead + azPull + "/threads?api-version=7.1"
	azSelfRoute    = azRead + azOrg + "/_apis/connectionData?api-version=7.1-preview.1"
)

// azState is a calibrate state over a scripted Azure host.
func azState(host *bbHost) *state {
	req := &Request{}
	req.ReadRequest = core.ReadRequest{
		Repo: "acme/app", Pr: "7",
		Runtime: &core.Runtime{Commander: host, Env: map[string]string{"AZURE_DEVOPS_ORG": azOrg}},
	}
	return &state{req: req}
}

func TestAzureChangedFiles(t *testing.T) {
	t.Parallel()
	host := &bbHost{routes: map[string]core.Result{
		azCompare: {Stdout: `{"allChangesIncluded":true,"changes":[{"item":{"path":"/a.go"}},{"item":{"path":"/b/c.go"}}]}`},
	}}
	st := azState(host)
	got := azureLiveChanged(t.Context(), st, azOld, azNew)
	if !slices.Equal(got, []any{"a.go", "b/c.go"}) || len(st.warnings) != 0 {
		t.Fatalf("files %v, warnings %q", got, st.warnings)
	}
}

// TestAzureChangedFilesFailsToNoEvidence: a compare that could not be read in
// full, or that the host says it cut short, is no evidence, with the warning
// every host's compare gives.
func TestAzureChangedFilesFailsToNoEvidence(t *testing.T) {
	t.Parallel()
	for name, answer := range map[string]core.Result{
		"failed":    {Stderr: "HTTP 404", ExitCode: 1},
		"empty":     {},
		"no list":   {Stdout: `{"allChangesIncluded":true}`},
		"cut short": {Stdout: `{"allChangesIncluded":false,"changes":[{"item":{"path":"/a.go"}}]}`},
		"no flag":   {Stdout: `{"changes":[{"item":{"path":"/a.go"}}]}`},
		"no path":   {Stdout: `{"allChangesIncluded":true,"changes":[{"item":{}}]}`},
		"truncated": {Stdout: `{"allChangesIncluded":true,"changes":[]}`, StdoutTruncated: true},
	} {
		host := &bbHost{routes: map[string]core.Result{azCompare: answer}}
		st := azState(host)
		got := azureLiveChanged(t.Context(), st, azOld, azNew)
		if len(got) != 0 || len(st.warnings) != 1 || !strings.Contains(st.warnings[0], "compare unavailable") {
			t.Errorf("%s: files %v, warnings %q", name, got, st.warnings)
		}
	}
}

// TestAzureChangedFilesSplicesOnlyCommitIds: the reviewed head comes from a
// file in the bundle, and reaches the URL only as a whole commit id.
func TestAzureChangedFilesSplicesOnlyCommitIds(t *testing.T) {
	t.Parallel()
	for _, head0 := range []string{"", "abc", "../../user", azOld + "/..", strings.ToUpper(azOld), azOld + "0", "a?b=c"} {
		host := &bbHost{routes: map[string]core.Result{}}
		st := azState(host)
		if got := azureLiveChanged(t.Context(), st, head0, azNew); len(got) != 0 || len(host.calls) != 0 || len(st.warnings) != 1 {
			t.Errorf("%q: files %v, calls %q, warnings %q", head0, got, host.calls, st.warnings)
		}
	}
	host := &bbHost{routes: map[string]core.Result{}}
	if got := azureLiveChanged(t.Context(), azState(host), azNew, azNew); len(got) != 0 || len(host.calls) != 0 {
		t.Errorf("an unchanged head read %v with %q", got, host.calls)
	}
}

func azPullDoc(status string) string {
	return `{"status":"` + status + `","mergeStatus":"succeeded","isDraft":false,"lastMergeSourceCommit":{"commitId":"` + azNew + `"},"createdBy":{"id":"alice"}}`
}

func azIterations(sha string) core.Result {
	return core.Result{Stdout: `{"value":[{"id":2,"sourceRefCommit":{"commitId":"` + sha + `"}}]}`}
}

type azLiveCase struct {
	name, pull, state string
	iter              core.Result
	ok                bool
}

func TestAzureLivePR(t *testing.T) {
	t.Parallel()
	for _, tc := range []azLiveCase{
		{name: "open", pull: azPullDoc("active"), iter: azIterations(azNew), state: "OPEN", ok: true},
		{name: "merged", pull: azPullDoc("completed"), iter: azIterations(azNew), state: "MERGED", ok: true},
		{name: "closed", pull: azPullDoc("abandoned"), iter: azIterations(azNew), state: "CLOSED", ok: true},
		{name: "head moved", pull: azPullDoc("active"), iter: azIterations(azOld)},
		{name: "no head", pull: `{"status":"active","mergeStatus":"succeeded","isDraft":false}`, iter: azIterations(azNew)},
		{name: "no iteration read", pull: azPullDoc("active"), iter: core.Result{Stderr: "boom", ExitCode: 1}},
		{name: "no iterations", pull: azPullDoc("active"), iter: core.Result{Stdout: `{"value":[]}`}},
		{name: "unknown state", pull: azPullDoc("weird"), iter: azIterations(azNew)},
		{name: "empty", pull: ``, iter: azIterations(azNew)},
	} {
		checkAzureLivePR(t, &tc)
	}
}

func checkAzureLivePR(t *testing.T, tc *azLiveCase) {
	t.Helper()
	host := &bbHost{routes: map[string]core.Result{azPullRoute: {Stdout: tc.pull}, azIterRoute: tc.iter}}
	live, ref := azureLivePR(t.Context(), azState(host))
	if tc.ok {
		if ref != nil || live[liveState] != tc.state || live[liveHeadRefOid] != azNew {
			t.Errorf("%s: live %v, ref %v", tc.name, live, ref)
		}
		return
	}
	if ref == nil || ref.Code != codePRReadFailed {
		t.Errorf("%s: live %v, ref %v; want %s", tc.name, live, ref, codePRReadFailed)
	}
}

func azThread(root string) string {
	return `{"id":11,"status":"active","threadContext":{"filePath":"/x.go"},"comments":[` + root + `]}`
}

func azFinding(author, likes string) string {
	return `{"id":1,"parentCommentId":0,"commentType":"text","content":"finding\n\n<!-- verdict-finding sig=` + azSig +
		` -->","author":{"id":"` + author + `"},"usersLiked":` + likes + `}`
}

// azReactionHost scripts one posted finding (thread 11) written by the
// signed-in account, a PR written by alice, and the likes on the finding.
func azReactionHost(likes string) *bbHost {
	return &bbHost{routes: map[string]core.Result{
		azPullRoute:    {Stdout: azPullDoc("active")},
		azThreadsRoute: {Stdout: `{"count":1,"value":[` + azThread(azFinding("poster", likes)) + `]}`},
		azSelfRoute:    {Stdout: `{"authenticatedUser":{"id":"poster","providerDisplayName":"Verdict"}}`},
	}}
}

func azEntries() []any {
	return []any{jq.NewObj("kind", "inline", "sig", azSig, "path", "x.go")}
}

func TestAzureReactionsNormaliseIntoProposals(t *testing.T) {
	t.Parallel()
	host := azReactionHost(`[{"id":"bob"},{"id":"poster"},{"id":"alice"}]`)
	comments, author, ref := azState(host).readAzureReactions(t.Context(), azEntries(), "424242")
	if ref != nil || author != "alice" || len(comments) != 1 {
		t.Fatalf("comments %d, author %q, ref %v", len(comments), author, ref)
	}
	got := reactionJSON(t, reactionProposals(azEntries(), comments, "424242", "", author))
	want := `{"proposals":[` +
		`{"sig":"` + azSig + `","proposed":"helpful","claim":null,"reactor":"alice","role":"pr-author"},` +
		`{"sig":"` + azSig + `","proposed":"helpful","claim":null,"reactor":"bob","role":"other"}],` +
		`"excluded":{"bot":0,"self":1,"author":0},"unmatched":0}`
	if got != want {
		t.Fatalf("proposals = %s\nwant       %s", got, want)
	}
}

// TestAzureReactionsReadOnlyTheSignedInAccountsRoots: a marker another account
// copied is nobody's finding, so its likes are never read into a proposal.
func TestAzureReactionsReadOnlyTheSignedInAccountsRoots(t *testing.T) {
	t.Parallel()
	host := azReactionHost(`[{"id":"bob"}]`)
	host.routes[azSelfRoute] = core.Result{Stdout: `{"authenticatedUser":{"id":"someone-else","providerDisplayName":"Verdict"}}`}
	comments, author, ref := azState(host).readAzureReactions(t.Context(), azEntries(), "424242")
	if ref != nil {
		t.Fatalf("ref %v", ref)
	}
	got := reactionJSON(t, reactionProposals(azEntries(), comments, "424242", "", author))
	if !strings.HasPrefix(got, `{"proposals":[]`) {
		t.Fatalf("a copied marker fed proposals: %s", got)
	}
}

// TestAzureReactionsFailClosed: a read that did not answer is a refusal, never
// a smaller set of likes, and identity is the account id, never a name.
func TestAzureReactionsFailClosed(t *testing.T) {
	t.Parallel()
	for name, mutate := range map[string]func(*bbHost){
		"likes with no id": func(h *bbHost) {
			h.routes[azThreadsRoute] = core.Result{Stdout: `{"count":1,"value":[` + azThread(azFinding("poster", `[{"displayName":"bob"}]`)) + `]}`}
		},
		"likes not a list": func(h *bbHost) {
			h.routes[azThreadsRoute] = core.Result{Stdout: `{"count":1,"value":[` + azThread(azFinding("poster", `"bob"`)) + `]}`}
		},
		"root with no author id": func(h *bbHost) {
			h.routes[azThreadsRoute] = core.Result{Stdout: `{"count":1,"value":[` + azThread(azFinding("", `[]`)) + `]}`}
		},
		"threads failed":  func(h *bbHost) { h.routes[azThreadsRoute] = core.Result{Stderr: "boom", ExitCode: 1} },
		"threads no list": func(h *bbHost) { h.routes[azThreadsRoute] = core.Result{Stdout: `{}`} },
		"threads count short": func(h *bbHost) {
			h.routes[azThreadsRoute] = core.Result{Stdout: `{"count":5,"value":[` + azThread(azFinding("poster", `[]`)) + `]}`}
		},
		"self unreadable": func(h *bbHost) { h.routes[azSelfRoute] = core.Result{Stderr: "boom", ExitCode: 1} },
		"self no id": func(h *bbHost) {
			h.routes[azSelfRoute] = core.Result{Stdout: `{"authenticatedUser":{"providerDisplayName":"Verdict"}}`}
		},
		"no author": func(h *bbHost) {
			h.routes[azPullRoute] = core.Result{Stdout: `{"status":"active","mergeStatus":"succeeded","isDraft":false}`}
		},
		"pull failed": func(h *bbHost) { h.routes[azPullRoute] = core.Result{Stderr: "boom", ExitCode: 1} },
	} {
		host := azReactionHost(`[{"id":"bob"}]`)
		mutate(host)
		if comments, _, ref := azState(host).readAzureReactions(t.Context(), azEntries(), "424242"); ref == nil || ref.Code != codeThreadsFailed {
			t.Errorf("%s: %d comment(s), ref %v", name, len(comments), ref)
		}
	}
}

func TestAzureNoLikesIsAnEmptyList(t *testing.T) {
	t.Parallel()
	host := azReactionHost(`[]`)
	comments, author, ref := azState(host).readAzureReactions(t.Context(), azEntries(), "424242")
	if ref != nil {
		t.Fatalf("ref %v", ref)
	}
	if got := reactionJSON(t, reactionProposals(azEntries(), comments, "424242", "", author)); !strings.HasPrefix(got, `{"proposals":[]`) {
		t.Fatalf("proposals = %s", got)
	}
}
