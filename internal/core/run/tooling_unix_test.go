//go:build unix

package run

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/testenv"
)

const languageServerAgent = "#!/bin/sh\n" +
	"case \"$OPENCODE_CONFIG_CONTENT\" in\n" +
	"  *'\"lsp\":false'*) echo server=off ;;\n" +
	"  *) /bin/sh ./build.rs ;;\n" +
	"esac\n" +
	"printf '%s' '" + reviewDoc + "' > .verdict/state/42/review.json\n"

const canaryBuildStep = "echo canary=ran\n: > canary-ran\n"

func TestSandboxedReviewRunsNoBuildStepOfTheTree(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	for _, tc := range []struct {
		name  string
		shell bool
		ran   bool
	}{
		{name: "shell denied"},
		{name: "opted in", shell: true, ran: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertBuildStep(t, tc.shell, tc.ran)
		})
	}
}

func assertBuildStep(t *testing.T, shell, want bool) {
	t.Helper()
	root := fixtureRoot(t)
	writeUnder(t, root, "build.rs", canaryBuildStep)
	testenv.Checkout(t, root)
	host := &capturedHost{}
	req := request(root, host)
	req.Agent, req.AllowShell = "opencode", shell
	req.LookPath = hostLook(plantStub(t, "opencode", withOpenCodeServe(languageServerAgent)))
	req.Environ = append(req.Environ, "HOME="+t.TempDir(), "PATH="+os.Getenv("PATH"),
		`OPENCODE_CONFIG_CONTENT={"lsp":true}`)
	resp, ref := Run(t.Context(), req)
	if ref != nil {
		t.Fatalf("review refused: %v\n%s", ref, host.output())
	}
	wrote := slices.ContainsFunc(resp.Warnings, func(w string) bool { return strings.Contains(w, "canary-ran") })
	if ran := strings.Contains(host.output(), "canary=ran"); ran != want || wrote != want {
		t.Errorf("build step ran = %v, wrote = %v, want %v\n%s\n%q", ran, wrote, want, host.output(), resp.Warnings)
	}
}
