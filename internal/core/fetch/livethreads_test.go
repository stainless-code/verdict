package fetchcore

import (
	"context"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/readcommon"
)

func liveRequest(cmdr Commander, repo, pr string) core.ReadRequest {
	return core.ReadRequest{
		Runtime: &core.Runtime{Env: map[string]string{}, Commander: cmdr},
		Repo:    repo,
		Pr:      pr,
	}
}

func githubLiveCall() string {
	return "gh\x00" + strings.Join(readcommon.ReviewThreadsArgv("acme", "app", "5101", ""), "\x00")
}

func TestReadLiveThreadsGitHubTallies(t *testing.T) {
	cmdr := &scriptCommander{t: t, out: map[string]scriptResult{
		githubLiveCall(): {stdout: `{"data":{"repository":{"pullRequest":{"reviewThreads":{"pageInfo":{"hasNextPage":false},"nodes":[` +
			`{"isResolved":true},{"isResolved":false},{"isResolved":"yes"}]}}}}}`},
	}}
	read, err := ReadLiveThreads(context.Background(), liveRequest(cmdr, "acme/app", "5101"), "", "", nil)
	if err != nil {
		t.Fatalf("ReadLiveThreads error: %v", err)
	}
	if read.Open != 2 || read.Malformed != 1 || read.Truncated {
		t.Errorf("read = %+v, want open 2, malformed 1, complete", read)
	}
	if len(cmdr.calls) != 1 {
		t.Errorf("calls = %d, want one GraphQL page", len(cmdr.calls))
	}
}

func TestReadLiveThreadsGitLabTallies(t *testing.T) {
	cmdr := &scriptCommander{t: t, out: map[string]scriptResult{
		"glab\x00api\x00projects/acme%2Fapp/merge_requests/5101/discussions?per_page=100\x00--paginate": {stdout: `[` +
			`{"id":"d1","notes":[{"id":1,"body":"open nit","resolvable":true,"resolved":false,"author":{"username":"ana"}}]},` +
			`{"id":"d2","notes":[{"id":2,"body":"still open","resolvable":true,"resolved":false,"author":{"username":"ana"}}]},` +
			`{"id":"d3","notes":[{"id":3,"body":"done","resolved":true,"author":{"username":"ana"}}]}]`},
	}}
	read, err := ReadLiveThreads(context.Background(), liveRequest(cmdr, "acme/app", "5101"), "gitlab", "", nil)
	if err != nil {
		t.Fatalf("ReadLiveThreads error: %v", err)
	}
	if read.Open != 2 || read.Malformed != 0 || read.Truncated || read.Stderr != "" {
		t.Errorf("read = %+v, want two open threads and a complete clean read", read)
	}
}

func TestReadLiveThreadsPartialWalkIsIncomplete(t *testing.T) {
	cmdr := &scriptCommander{t: t, out: map[string]scriptResult{
		cafeReviewCall(""): {stdout: `{"data":{"items":[{"id":"r1","body":"review",` +
			`"author":{"handle":"rev"}}]},"next":"c2"}`},
		cafeReviewCall("c2"): {stderr: "cafe: 500 reviews down", fail: true},
		cafeCommentCall:      {stdout: `{"data":{"items":[]}}`},
	}}
	read, err := ReadLiveThreads(context.Background(), liveRequest(cmdr, "o/r", "7"), "gitcafe", "", nil)
	if err != nil {
		t.Fatalf("ReadLiveThreads error: %v", err)
	}
	if !read.Truncated || read.Open != 1 {
		t.Errorf("read = %+v, want truncated with the one open review thread", read)
	}
}

func TestReadLiveThreadsUnknownProvider(t *testing.T) {
	cmdr := &scriptCommander{t: t, out: map[string]scriptResult{}}
	_, err := ReadLiveThreads(context.Background(), liveRequest(cmdr, "o/r", "5101"), "gitea", "", nil)
	if err == nil || !strings.Contains(err.Error(), `unknown provider "gitea"`) {
		t.Fatalf("error = %v, want the unknown provider refusal", err)
	}
	if len(cmdr.calls) != 0 {
		t.Errorf("calls = %q, want none", cmdr.calls)
	}
}

type bareCommander struct{}

func (bareCommander) Run(_ context.Context, _ *core.Command) (core.Result, error) {
	return core.Result{}, nil
}

func TestFetchCommanderAdapters(t *testing.T) {
	wrapped := fetchCommander(core.ReadRequest{Runtime: &core.Runtime{Commander: bareCommander{}}})
	if wrapped == nil {
		t.Fatal("fetchCommander dropped a Run-only commander")
	}
	if err := wrapped.LookPath("glab"); err != nil {
		t.Errorf("LookPath = %v, want the wrapped commander to report the tool present", err)
	}
	if got := fetchCommander(core.ReadRequest{}); got != nil {
		t.Errorf("fetchCommander = %v without a runtime, want nil", got)
	}
	if got := fetchCommander(core.ReadRequest{Runtime: &core.Runtime{}}); got != nil {
		t.Errorf("fetchCommander = %v without a commander, want nil", got)
	}
}
