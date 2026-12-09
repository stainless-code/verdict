package readycore_test

import (
	"strings"
	"testing"

	readycore "github.com/stainless-code/verdict/internal/core/ready"
)

// TestReadyGitLabUnreadableThreadsBlock proves a discussion whose resolution
// cannot be read blocks readiness, while the discussions GitLab does not
// resolve (plain comments, system notes) neither block nor warn.
func TestReadyGitLabUnreadableThreadsBlock(t *testing.T) {
	cases := []struct {
		name    string
		discuss string
		blocked bool
	}{
		{name: "resolved flag missing", discuss: `[{"id":"d1","notes":[{"resolvable":true,"system":false}]}]`, blocked: true},
		{name: "resolved flag null", discuss: `[{"id":"d1","notes":[{"resolved":null,"system":false}]}]`, blocked: true},
		{name: "no notes", discuss: `[{"id":"d1"}]`, blocked: true},
		{name: "empty note list", discuss: `[{"id":"d1","notes":[]}]`, blocked: true},
		{name: "not an object", discuss: `["d1"]`, blocked: true},
		{name: "plain comment", discuss: `[{"id":"d1","notes":[{"resolvable":false,"system":false}]}]`},
		{name: "system note", discuss: `[{"id":"d1","notes":[{"resolvable":false,"system":true}]}]`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			writeGitLabReadyBundle(t)
			resp := runGitLabReady(t, &gitlabReadyCommander{
				mr: `{"id":9001,"iid":5201,"title":"Retry count off by one",` +
					`"description":"` + gitlabLongDescription + `",` +
					`"state":"opened","draft":false,"has_conflicts":false,` +
					`"sha":"` + gitlabHead + `","merged_at":null,` +
					`"head_pipeline":{"id":12,"status":"success","sha":"` + gitlabHead + `"}}`,
				pipelines: `[{"id":12,"status":"success"}]`,
				discuss:   tc.discuss,
			})
			assertUnreadableBlock(t, resp, tc.blocked)
		})
	}
}

func assertUnreadableBlock(t *testing.T, resp *readycore.Response, blocked bool) {
	t.Helper()
	if resp.Ready == blocked {
		t.Errorf("ready = %v, blockers = %+v, want blocked = %v", resp.Ready, resp.Data.Blockers, blocked)
	}
	warnings := strings.Join(resp.Warnings, "\n")
	if warned := strings.Contains(warnings, "no readable resolution state"); warned != blocked {
		t.Errorf("warnings = %q, want the unreadable warning = %v", warnings, blocked)
	}
}
