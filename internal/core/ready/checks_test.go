package readycore_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	readycore "github.com/stainless-code/verdict/internal/core/ready"
)

// checksCommander answers ready's reads with one scripted CI result.
type checksCommander struct {
	readyCommander
	checks core.Result
	open   bool
}

func (c *checksCommander) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	joined := strings.Join(cmd.Argv, " ")
	if strings.Contains(joined, "pr checks") {
		return c.checks, nil
	}
	if c.open && strings.Contains(joined, "graphql") {
		return core.Result{Stdout: `{"data":{"repository":{"pullRequest":{"reviewThreads":{"pageInfo":{"hasNextPage":false},"nodes":[{"isResolved":false}]}}}}}`}, nil
	}
	return c.readyCommander.Run(ctx, cmd)
}

func runChecksReady(t *testing.T, cmdr *checksCommander) *readycore.Response {
	t.Helper()
	const head = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	resolved, rs := complianceResolved(t)
	rs.Outcomes = []config.CheckObservation{{
		Check: "head-current", Group: resolved.Plan.Groups[0].ID, Head: head, Passed: true,
	}}
	write(t, filepath.Join(writeReadyBundle(t, rs), "findings.json"), `[]`)
	cmdr.head = head
	resp, ref := readycore.Run(context.Background(), &readycore.Request{
		Runtime: &core.Runtime{Commander: cmdr}, Repo: "acme/app", Pr: "5201",
	})
	if ref != nil {
		t.Fatalf("ready refusal: %v", ref)
	}
	return resp
}

type checksCase struct {
	name     string
	kinds    string
	rec      string
	result   core.Result
	openNode bool
}

// unread is a CI answer that must block as unknown.
func unread(name string, result core.Result) checksCase {
	return checksCase{name: name, result: result, kinds: "signal-unknown", rec: "wait"}
}

// TestReadyUnreadChecksNeverReadGreen: only an answer counts. A head with no
// checks, and gh's non-zero exit over a pending or failing one, are answers.
func TestReadyUnreadChecksNeverReadGreen(t *testing.T) {
	const fail = `[{"bucket":"fail","name":"build","state":"FAILURE"}]`
	cases := []checksCase{
		unread("failed read", core.Result{Stderr: "HTTP 502", ExitCode: 1}),
		unread("failed read with an empty list", core.Result{Stdout: `[]`, ExitCode: 1}),
		unread("empty answer", core.Result{}),
		unread("not json", core.Result{Stdout: `<html>`}),
		unread("not a list", core.Result{Stdout: `{"message":"nope"}`}),
		unread("not a check", core.Result{Stdout: `["x"]`}),
		{
			name: "unknown beside an author's blocker", result: core.Result{ExitCode: 1}, openNode: true,
			kinds: "signal-unknown,threads-open", rec: "nudge-author",
		},
		{
			name: "no checks at all", rec: "review",
			result: core.Result{Stderr: "no checks reported on the 'topic' branch\n", ExitCode: 1},
		},
		{name: "failing check, non-zero exit", result: core.Result{Stdout: fail, ExitCode: 1}, kinds: "ci-failing", rec: "nudge-author"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { assertChecksCase(t, &tc) })
	}
}

func assertChecksCase(t *testing.T, tc *checksCase) {
	t.Helper()
	resp := runChecksReady(t, &checksCommander{checks: tc.result, open: tc.openNode})
	if got := blockerKinds(resp.Data.Blockers); got != tc.kinds {
		t.Errorf("blockers = %q, want %q", got, tc.kinds)
	}
	if resp.Data.Recommendation != tc.rec || resp.Ready != (tc.kinds == "") {
		t.Errorf("ready = %v recommendation = %q, want %q", resp.Ready, resp.Data.Recommendation, tc.rec)
	}
}

// TestReadyGitLabReadsEveryPipelinePage: a failed pipeline past the first page
// still blocks.
func TestReadyGitLabReadsEveryPipelinePage(t *testing.T) {
	writeGitLabReadyBundle(t)
	resp := runGitLabReady(t, &gitlabReadyCommander{
		mr: `{"state":"opened","draft":false,"has_conflicts":false,"sha":"` + gitlabHead + `",` +
			`"description":"` + gitlabLongDescription + `"}`,
		pipelines: `[{"id":12,"status":"success"}]` + "\n" + `[{"id":13,"status":"failed"}]`,
		discuss:   `[]`,
	})
	if got := blockerKinds(resp.Data.Blockers); got != "ci-failing" {
		t.Fatalf("blockers = %q, want ci-failing from the second page", got)
	}
}
