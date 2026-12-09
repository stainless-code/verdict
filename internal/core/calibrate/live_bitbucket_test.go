package calibratecore

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
)

const (
	bbOld  = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	bbNew  = "cccccccccccccccccccccccccccccccccccccccc"
	bbRepo = "https://api.bitbucket.org/2.0/repositories/acme/app"
	bbDiff = "curl --config - -sfL " + bbRepo + "/diffstat/" + bbNew + ".." + bbOld + "?topic=false&pagelen=100"
)

type bbHost struct {
	routes map[string]core.Result
	calls  []string
}

func (*bbHost) LookPath(string) error { return nil }

func (h *bbHost) Run(_ context.Context, cmd *core.Command) (core.Result, error) {
	line := strings.Join(cmd.Argv, " ")
	h.calls = append(h.calls, line)
	if res, ok := h.routes[line]; ok {
		return res, nil
	}
	return core.Result{Stderr: "unrouted", ExitCode: 1}, nil
}

func bbState(host *bbHost) *state {
	req := &Request{}
	req.ReadRequest = core.ReadRequest{
		Repo: "acme/app", Pr: "7",
		Runtime: &core.Runtime{Commander: host, Env: map[string]string{"BITBUCKET_TOKEN": "tok"}},
	}
	return &state{req: req}
}

func bbDiffHost(answer core.Result) *bbHost {
	return &bbHost{routes: map[string]core.Result{bbDiff: answer}}
}

func TestBitbucketChangedFiles(t *testing.T) {
	t.Parallel()
	host := bbDiffHost(core.Result{Stdout: `{"values":[{"new":{"path":"a.go"},"old":{"path":"a.go"}},` +
		`{"new":null,"old":{"path":"gone.go"}}],"next":"` + bbRepo + `/diffstat/p2"}`})
	host.routes["curl --config - -sfL "+bbRepo+"/diffstat/p2"] = core.Result{Stdout: `{"values":[{"new":{"path":"b.go"}}]}`}
	st := bbState(host)
	got := bitbucketLiveChanged(t.Context(), st, bbOld, bbNew)
	if !slices.Equal(got, []any{"a.go", "gone.go", "b.go"}) || len(st.warnings) != 0 {
		t.Fatalf("files %v, warnings %q", got, st.warnings)
	}
}

// TestBitbucketChangedFilesFailsToNoEvidence: a diff that could not be read in
// full is no evidence, with the warning every host's compare gives.
func TestBitbucketChangedFilesFailsToNoEvidence(t *testing.T) {
	t.Parallel()
	for name, answer := range map[string]core.Result{
		"failed":        {Stderr: "HTTP 404", ExitCode: 1},
		"empty":         {},
		"no list":       {Stdout: `{}`},
		"no path":       {Stdout: `{"values":[{"status":"modified"}]}`},
		"not a row":     {Stdout: `{"values":[null]}`},
		"bad next":      {Stdout: `{"values":[],"next":7}`},
		"off origin":    {Stdout: `{"values":[],"next":"https://evil.invalid/x"}`},
		"unrouted next": {Stdout: `{"values":[],"next":"` + bbRepo + `/diffstat/p2"}`},
	} {
		st := bbState(bbDiffHost(answer))
		got := bitbucketLiveChanged(t.Context(), st, bbOld, bbNew)
		if len(got) != 0 || len(st.warnings) != 1 || !strings.Contains(st.warnings[0], "compare unavailable") {
			t.Errorf("%s: files %v, warnings %q", name, got, st.warnings)
		}
	}
}

// TestBitbucketChangedFilesSplicesOnlyCommitIds: the reviewed head comes from a
// file in the bundle, and reaches the URL only as a commit id.
func TestBitbucketChangedFilesSplicesOnlyCommitIds(t *testing.T) {
	t.Parallel()
	for _, head0 := range []string{"", "abc", "../../user", bbOld + "/..", "ABCDEF1234", bbOld + "0", "a?b=c"} {
		host := &bbHost{routes: map[string]core.Result{}}
		st := bbState(host)
		if got := bitbucketLiveChanged(t.Context(), st, head0, bbNew); len(got) != 0 || len(host.calls) != 0 || len(st.warnings) != 1 {
			t.Errorf("%q: files %v, calls %q, warnings %q", head0, got, host.calls, st.warnings)
		}
	}
	host := &bbHost{routes: map[string]core.Result{}}
	if got := bitbucketLiveChanged(t.Context(), bbState(host), bbNew, bbNew); len(got) != 0 || len(host.calls) != 0 {
		t.Errorf("an unchanged head read %v with %q", got, host.calls)
	}
}

// livePRCase is one pull request answer and what the live read makes of it.
type livePRCase struct {
	name, answer, state string
	ok                  bool
}

func TestBitbucketLivePR(t *testing.T) {
	t.Parallel()
	pull := "curl --config - -sf https://api.bitbucket.org/2.0/repositories/acme/app/pullrequests/7"
	commit := "curl --config - -sf " + bbRepo + "/commit/cccccccccccc"
	for _, tc := range []livePRCase{
		{name: "open", answer: `{"state":"OPEN","source":{"commit":{"hash":"` + bbNew + `"}}}`, state: "OPEN", ok: true},
		{name: "merged", answer: `{"state":"MERGED","source":{"commit":{"hash":"` + bbNew + `"}}}`, state: "MERGED", ok: true},
		{name: "declined", answer: `{"state":"DECLINED","source":{"commit":{"hash":"` + bbNew + `"}}}`, state: "CLOSED", ok: true},
		{name: "abbreviated", answer: `{"state":"OPEN","source":{"commit":{"hash":"cccccccccccc"}}}`, state: "OPEN", ok: true},
		{name: "no state", answer: `{"source":{"commit":{"hash":"` + bbNew + `"}}}`},
		{name: "no head", answer: `{"state":"OPEN"}`},
		{name: "empty", answer: ``},
		{name: "not an object", answer: `[]`},
	} {
		host := &bbHost{routes: map[string]core.Result{pull: {Stdout: tc.answer}, commit: {Stdout: `{"hash":"` + bbNew + `"}`}}}
		checkLivePR(t, tc, host)
	}
	host := &bbHost{routes: map[string]core.Result{pull: {Stdout: `{"state":"OPEN","source":{"commit":{"hash":"cccccccccccc"}}}`}}}
	if _, ref := bitbucketLivePR(t.Context(), bbState(host)); ref == nil {
		t.Error("a head that could not be resolved was read as live")
	}
}

// checkLivePR holds one answer to its outcome: a read, or the refusal.
func checkLivePR(t *testing.T, tc livePRCase, host *bbHost) {
	t.Helper()
	live, ref := bitbucketLivePR(t.Context(), bbState(host))
	switch {
	case (ref == nil) != tc.ok:
		t.Errorf("%s: %v, %v", tc.name, live, ref)
	case tc.ok && (live["headRefOid"] != bbNew || live["state"] != tc.state):
		t.Errorf("%s: %v", tc.name, live)
	case !tc.ok && ref.Code != "pr-read-failed":
		t.Errorf("%s: code %q", tc.name, ref.Code)
	}
}
