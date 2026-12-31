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
)

// A yes to a pull request with only excluded files says that nothing of it was
// reviewed. A bundle of an earlier head says nothing about this one.
func TestReadySaysThatNothingWasReviewed(t *testing.T) {
	const want = "nothing was reviewed: every changed file is excluded from review"
	fetched := strings.Repeat("a", 40)
	for name, live := range map[string]string{"the head that was fetched": fetched, "a later head": strings.Repeat("c", 40)} {
		t.Run(name, func(t *testing.T) {
			line, warnings := readyLineOfExcluded(t, fetched, live)
			said := strings.HasSuffix(line, "; "+want)
			if said != (live == fetched) || slices.Contains(warnings, want) != said {
				t.Errorf("line %q, warnings %q", line, warnings)
			}
		})
	}
}

func readyLineOfExcluded(t *testing.T, fetched, live string) (line string, warnings []string) {
	t.Helper()
	resolved, rs := complianceResolved(t)
	rs.Outcomes = []config.CheckObservation{{
		Check: "head-current", Group: resolved.Plan.Groups[0].ID, Head: fetched, Passed: true,
	}}
	bundle := writeReadyBundle(t, rs)
	for file, body := range map[string]string{
		"PR.json":       `{"state":"OPEN","headRefOid":"` + fetched + `","files":[{"path":"vendor/x/a.go"}]}`,
		"full.diff":     "",
		"full.raw.diff": "diff --git a/vendor/x/a.go b/vendor/x/a.go\n",
		"excluded.json": `{"excluded":[{"path":"vendor/x/a.go"}]}`,
	} {
		write(t, filepath.Join(bundle, file), body)
	}
	var human humanLines
	req := &readycore.Request{}
	req.ReadRequest = core.ReadRequest{
		Runtime: &core.Runtime{Commander: &readyCommander{head: live}, Progress: &human}, Repo: "acme/app", Pr: "5201",
	}
	resp, ref := readycore.Run(context.Background(), req)
	if ref != nil {
		t.Fatalf("ready refusal: %v", ref)
	}
	yes := slices.IndexFunc(human, func(line string) bool { return strings.HasPrefix(line, "ready: yes") })
	if yes < 0 {
		t.Fatalf("no yes:\n%s", strings.Join(human, "\n"))
	}
	return human[yes], resp.Warnings
}
