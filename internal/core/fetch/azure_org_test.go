package fetchcore

import (
	"context"
	"errors"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
)

// TestAzureOrgGateBeforeAnyCall: `az rest` sends the Azure DevOps token to the
// host in --url, so an organization outside the allowlist, or a repository that
// walks out of its path, refuses with nothing spawned.
func TestAzureOrgGateBeforeAnyCall(t *testing.T) {
	t.Parallel()
	const org = "https://dev.azure.com/acme"
	for name, tc := range map[string]struct{ org, repo, pr string }{
		"other host":     {"https://collector.invalid/acme", "proj/app", "7"},
		"plain http":     {"http://dev.azure.com/acme", "proj/app", "7"},
		"repo traversal": {org, "proj/..", "7"},
		"pr traversal":   {org, "proj/app", "7/../../user"},
	} {
		env := map[string]string{"AZURE_DEVOPS_ORG": tc.org, "AZURE_DEVOPS_EXT_PAT": "tok"}
		for path, call := range map[string]func(*session) error{
			"threads": func(s *session) error {
				s.env = env
				_, _, err := azureThreadFeed(context.Background(), s, tc.repo, tc.pr)
				return err
			},
			"fetch": func(s *session) error {
				_, err := azureSetup(context.Background(), &fetchRunCtx{runner: s, env: env, dir: t.TempDir()}, tc.repo, tc.pr)
				return err
			},
		} {
			assertRefusedUnspawned(t, name+"/"+path, call)
		}
	}
}

func assertRefusedUnspawned(t *testing.T, name string, call func(*session) error) {
	t.Helper()
	cmdr := &recordingCommander{}
	s, _ := newTestSession(cmdr)
	err := call(s)
	var ref *core.RefusalError
	if !errors.As(err, &ref) || ref.Code != "bad-target" {
		t.Errorf("%s: err = %v, want bad-target", name, err)
	}
	if len(cmdr.calls) != 0 {
		t.Errorf("%s: spawned %q", name, cmdr.calls)
	}
}

type recordingCommander struct{ calls [][]string }

func (c *recordingCommander) Run(_ context.Context, cmd *core.Command) (core.Result, error) {
	c.calls = append(c.calls, cmd.Argv)
	return core.Result{Stdout: "{}"}, nil
}

func (c *recordingCommander) LookPath(string) error { return nil }
