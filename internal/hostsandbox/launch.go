package hostsandbox

import (
	"context"
	"os"
)

// Launch is one command's bwrap launch: what [NewGate] arms for a try.
type Launch struct {
	Unmoved func() error
	// Again plans the launch anew for another try. Without it there is one.
	Again  func() (*Launch, error)
	Hidden *Hidden
	Remedy string
	Argv   []string
	Extra  []*os.File
	Rules  Rules
}

// Run arms a gate for l and has spawn run the held launch. ended is what the
// launch printed when it ended by itself, empty for one that was stopped.
//
// A launch that ran nothing because an entry came or went while bubblewrap
// built the sandbox ([ChurnError]) is planned anew and tried again, for some
// seconds at most. bubblewrap opens every path it mounts when it reaches it, so
// an entry the host removes between its look and its mount fails the whole
// launch, even where the bind is `-try`. The new plan lists the directories
// again, and the gate holds it to the earlier plans too ([Tries]). Nothing else
// is tried again: not a launch whose command began, which the gate knows
// because it is what lets the command begin, and not any other refusal or
// failure, which stands. refused is of a launch that ran nothing.
func Run[R any](ctx context.Context, l *Launch, spawn func(argv []string, files []*os.File) (R, error),
	ended func(R) string,
) (res R, refused, err error) {
	for tries := new(Tries); ; {
		hidden, unmoved := tries.Judge(l.Hidden, l.Unmoved)
		gate, gateErr := NewGate(l.Argv, l.Extra, hidden, unmoved, l.Rules)
		if gateErr != nil {
			return res, gateErr, nil
		}
		res, err = spawn(gate.Argv, gate.Files)
		refused = gate.Refused(ended(res), err, l.Remedy)
		if l, refused = tries.next(ctx, l, refused); l == nil {
			return res, refused, err
		}
	}
}

func (t *Tries) next(ctx context.Context, l *Launch, refused error) (*Launch, error) {
	if l.Again == nil || !t.Again(ctx, refused) {
		return nil, refused
	}
	return l.Again()
}
