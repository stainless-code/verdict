package readycore_test

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	readycore "github.com/stainless-code/verdict/internal/core/ready"
	"github.com/stainless-code/verdict/internal/readcommon"
)

func TestReadyBlocksOnAnUnfinishedReview(t *testing.T) {
	for name, tc := range map[string]struct {
		mark         readcommon.Unfinished
		says, action string
	}{
		"it failed":  {readcommon.Unfinished{Agent: "claude", Code: "agent-failed", Reason: "claude exited 1"}, "claude exited 1", "review the change again"},
		"it runs on": {readcommon.Unfinished{Agent: "claude", StartedAt: "now"}, "claude began at now", "wait until the review that is running has ended"},
	} {
		t.Run(name, func(t *testing.T) { requireUnfinishedBlocker(t, &tc.mark, tc.says, tc.action) })
	}
}

func requireUnfinishedBlocker(t *testing.T, mark *readcommon.Unfinished, says, action string) {
	t.Helper()
	head := strings.Repeat("a", 40)
	resolved, rs := complianceResolved(t)
	rs.Outcomes = []config.CheckObservation{{Check: "head-current", Group: resolved.Plan.Groups[0].ID, Head: head, Passed: true}}
	bundle := writeReadyBundle(t, rs)
	write(t, filepath.Join(bundle, "PR.json"), `{"state":"OPEN","headRefOid":"`+head+`"}`)
	write(t, filepath.Join(bundle, "record.json"), `{"schema_version":"1","head":"`+head+`"}`)
	write(t, filepath.Join(bundle, "findings.json"), "[]")
	if err := readcommon.WriteUnfinished(bundle, mark); err != nil {
		t.Fatal(err)
	}
	var human humanLines
	req := &readycore.Request{}
	req.ReadRequest = core.ReadRequest{
		Runtime: &core.Runtime{Commander: &readyCommander{head: head}, Progress: &human}, Repo: "acme/app", Pr: "5201",
	}
	resp, ref := readycore.Run(context.Background(), req)
	if ref != nil {
		t.Fatal(ref)
	}
	if !slices.ContainsFunc(resp.Data.Blockers, func(b readycore.Blocker) bool {
		return b.Kind == "review-insufficient" && strings.Contains(b.Detail, says) && strings.HasPrefix(b.Action, action)
	}) {
		t.Errorf("blockers = %+v, want the review that did not finish", resp.Data.Blockers)
	}
}
