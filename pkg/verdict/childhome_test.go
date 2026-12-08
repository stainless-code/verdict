package verdict

import (
	"context"
	"os/user"
	"slices"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
)

type recordingCommander struct{ env []string }

func (r *recordingCommander) Run(_ context.Context, cmd *Command) (CommandResult, error) {
	r.env = cmd.Env
	return CommandResult{}, nil
}

// An injected runner starts the process itself, so it is handed the same
// absolute home the built-in runners give.
func TestAnInjectedRunnerIsHandedAnAbsoluteHome(t *testing.T) {
	account, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	got := &recordingCommander{}
	adapter := &commanderAdapter{c: got}
	if _, err := adapter.Run(t.Context(), &core.Command{Argv: []string{"gh"}, Env: []string{"HOME=rel"}}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(got.env, "HOME="+account.HomeDir) || slices.Contains(got.env, "HOME=rel") {
		t.Errorf("env = %q, want the account's HOME alone", got.env)
	}
}
