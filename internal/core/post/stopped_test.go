package postcore

import (
	"context"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
)

type endingHost struct {
	inner  Commander
	cancel context.CancelFunc
	write  core.Result
}

func (h *endingHost) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	if cmd.Stdin == nil {
		return h.inner.Run(ctx, cmd)
	}
	h.cancel()
	return h.write, nil
}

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
			if ref.ContextStopped != tc.stopped {
				t.Errorf("ContextStopped = %v, want %v (%s)", ref.ContextStopped, tc.stopped, ref.Message)
			}
		})
	}
}

var limited = core.Result{ExitCode: 1, Stderr: "HTTP 429: secondary rate limit (Retry-After: 30)"}

type failingHost struct {
	inner  Commander
	cancel context.CancelFunc
	fails  func(*core.Command) bool
	answer core.Result
}

func (h *failingHost) Run(ctx context.Context, cmd *core.Command) (core.Result, error) {
	if !h.fails(cmd) {
		return h.inner.Run(ctx, cmd)
	}
	h.cancel()
	return h.answer, nil
}

func publicationRead(cmd *core.Command) bool {
	return strings.HasSuffix(strings.Join(cmd.Argv, " "), "pulls/7/reviews --paginate")
}

func secondWrite() func(*core.Command) bool {
	writes := 0
	return func(cmd *core.Command) bool {
		if cmd.Stdin != nil {
			writes++
		}
		return cmd.Stdin != nil && writes == 2
	}
}

func splitReview() string {
	moved := `{"path":"notes.txt","line":999,"side":"RIGHT","body":"` + strings.Repeat(`A long line of review text.\n\n`, 3000) +
		`","rigor":"pointed","severity":"informational"},`
	return strings.Replace(postReview, `"comments":[`, `"comments":[`+moved, 1)
}

func TestRunMarksABackoffTheContextCutShort(t *testing.T) { //nolint:revive // one matrix of where the failure lands
	refused := core.Result{ExitCode: 1, Stderr: "HTTP 422: Validation Failed"}
	for name, tc := range map[string]struct {
		fails   func(*core.Command) bool
		review  string
		says    string
		answer  core.Result
		stopped bool
	}{
		"read backoff": {
			review: postReview, fails: publicationRead, answer: limited,
			says: "live publication read failed", stopped: true,
		},
		"read refused": {
			review: postReview, fails: publicationRead, answer: refused,
			says: "live publication read failed",
		},
		"follow-up backoff": {
			review: splitReview(), fails: secondWrite(), answer: limited,
			says: "not posted (review 101 landed part 1", stopped: true,
		},
		"follow-up refused": {
			review: splitReview(), fails: secondWrite(), answer: refused,
			says: "not posted (review 101 landed part 1",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			postBundle(t, tc.review)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var warnings, human []string
			host := &failingHost{inner: postCommander(t), cancel: cancel, fails: tc.fails, answer: tc.answer}
			_, ref := Run(ctx, postTestReq(host, Flags{Approve: "false", ReviewFile: ".verdict/state/7/review.json"}, &warnings, &human))
			if ref == nil || ref.Code != codePostFailed || !strings.Contains(ref.Message, tc.says) {
				t.Fatalf("Run = %v, want post-failed saying %q", ref, tc.says)
			}
			if ref.ContextStopped != tc.stopped {
				t.Errorf("ContextStopped = %v, want %v (%s)", ref.ContextStopped, tc.stopped, ref.Message)
			}
		})
	}
}

type stopping struct{}

func (stopping) Run(context.Context, *core.Command) (core.Result, error) {
	return core.Result{ExitCode: 137, Stopped: true}, nil
}

func TestEveryCommanderPostHandsOutIsWatched(t *testing.T) { //nolint:revive // one assertion over every accessor
	t.Parallel()
	for name, hand := range map[string]func(*state) core.Commander{
		"host calls": func(st *state) core.Commander {
			cmdr, ref := st.commander()
			if ref != nil {
				return nil
			}
			return cmdr
		},
		"optional calls": func(st *state) core.Commander { return st.commanderOrNil() },
		"merge":          func(st *state) core.Commander { return st.mergeRuntime().Commander },
		"patch identity": func(st *state) core.Commander { return st.identityCommander() },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var warnings, human []string
			st := &state{}
			st.req = st.calls.around(postTestReq(stopping{}, Flags{}, &warnings, &human))
			if _, err := hand(st).Run(t.Context(), &core.Command{Argv: []string{"git"}}); err != nil {
				t.Fatal(err)
			}
			if !st.calls.stopped {
				t.Error("the stopped command was not recorded")
			}
		})
	}
}
