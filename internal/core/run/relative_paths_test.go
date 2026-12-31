package run

import (
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
)

const relativeLine = "Pass every file path to your tools relative to the current working directory; never write out the absolute path."

// TestEveryReviewerIsToldToPassRelativePaths reads the prompts of a whole
// review, the repair rounds of a finder and of a cross-checker included: the
// copy's long path is one that agents mistype.
func TestEveryReviewerIsToldToPassRelativePaths(t *testing.T) {
	t.Parallel()
	req, cmdr := coordinatorFixture(t)
	cmdr.repair, cmdr.crossRepair = true, true
	req.RoundsRaw = "2"
	if _, ref := TwoFinders(t.Context(), req); ref != nil {
		t.Fatal(ref)
	}
	if len(cmdr.prompts["x-finder-1"]) < 2 || len(cmdr.prompts["x-cross-1"]) < 2 {
		t.Fatalf("launches = %v, want a repair round of a finder and of a cross-checker", cmdr.calls)
	}
	for phase, prompts := range cmdr.prompts {
		assertRelative(t, phase, prompts, req.RepoRootPath())
	}
	const file = "Write your results to that file with your file tool: an answer in the chat is not read."
	if got := cmdr.prompts["x-cross-1"][0]; !strings.Contains(got, file) || strings.Contains(got, "Return {") {
		t.Errorf("the cross-check prompt does not ask for the file alone:\n%s", got)
	}
}

func assertRelative(t *testing.T, phase string, prompts []string, checkout string) {
	t.Helper()
	for i, prompt := range prompts {
		if !strings.Contains(prompt, relativeLine) || strings.Contains(prompt, checkout) {
			t.Errorf("%s, launch %d: the prompt lacks the line or holds the checkout's own path:\n%s", phase, i+1, prompt)
		}
	}
}

func TestAPrintedCommandForAnotherCheckoutKeepsItsPaths(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	for checkout, relative := range map[string]bool{"": true, t.TempDir(): false} {
		req := request(root, &scripted{res: core.Result{}})
		req.Print, req.Checkout = true, checkout
		resp, ref := Run(t.Context(), req)
		if ref != nil {
			t.Fatal(ref)
		}
		if got := strings.Contains(strings.Join(resp.Data.Argv, "\n"), relativeLine); got != relative {
			t.Errorf("checkout %q: the line is there: %v, want %v", checkout, got, relative)
		}
	}
}
