package postcore

import (
	"context"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
)

// endingHost answers every read from the script, and on the review write ends
// the context and answers as the test chose.
type endingHost struct {
	inner  Commander
	cancel context.CancelFunc
	write  core.Result
}

// Run implements [Commander].
func (h *endingHost) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	if cmd.Stdin == nil {
		return h.inner.Run(ctx, cmd)
	}
	h.cancel()
	return h.write, nil
}

// TestRunTellsAStoppedHostCallFromTheHostsOwnFailure pins the typed cause: both
// writes fail as the context ends, and only the one the commander stopped is
// marked.
//
// Break killed: marking by the context's state marks the host's own 422 too;
// not wrapping the commander marks neither.
func TestRunTellsAStoppedHostCallFromTheHostsOwnFailure(t *testing.T) { //nolint:revive // one assertion over both failures
	for name, tc := range map[string]struct {
		write   core.Result
		stopped bool
	}{
		"killed with the context": {write: core.Result{ExitCode: 137, Stopped: true}, stopped: true},
		"the host's own failure":  {write: core.Result{ExitCode: 1, Stderr: "HTTP 422: Validation Failed"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			postBundle(t, postReview)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var warnings, human []string
			host := &endingHost{inner: postCommander(t), cancel: cancel, write: tc.write}
			_, ref := Run(ctx, postTestReq(host, Flags{Approve: "false", ReviewFile: ".verdict/state/7/review.json"}, &warnings, &human))
			if ref == nil || ref.Code != codePostFailed {
				t.Fatalf("Run = %v, want post-failed", ref)
			}
			if ref.HostCallStopped != tc.stopped {
				t.Errorf("HostCallStopped = %v, want %v (%s)", ref.HostCallStopped, tc.stopped, ref.Message)
			}
		})
	}
}
