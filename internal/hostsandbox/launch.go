package hostsandbox

import (
	"cmp"
	"context"
	"os"
	"strings"
)

// buildAttempts bounds the launches made for one command that bubblewrap ended
// before the command could start.
const buildAttempts = 3

// Launch is one command's bwrap launch: what [NewGate] arms for each attempt.
type Launch struct {
	// Unmoved, when set, is asked last whether what the argv was planned from
	// still holds.
	Unmoved func() error
	// Hidden is what no mount may show.
	Hidden *Hidden
	// Remedy completes the refusal of a launch too long to start.
	Remedy string
	// Argv is the launch with its runner first, as [NewGate] takes it.
	Argv []string
	// Extra are the files the command starts with.
	Extra []*os.File
	Rules Rules
}

// VanishedMount reports whether output, what a launch printed, is
// bubblewrap's report of a path that was gone when it came to mount it.
func VanishedMount(output string) bool {
	return strings.Contains(output, "bwrap: Can't bind mount") && strings.Contains(output, "No such file or directory")
}

// Run arms a gate for l and has spawn run the held launch, and does it again
// while bubblewrap ends before the gate lets the command start and vanished
// says of the result that a path was gone when it was mounted. bubblewrap opens
// every path it mounts when it reaches it, so an entry the host removes between
// its look and its mount fails the whole launch ("Can't bind mount ... No such
// file or directory", exit 1) even where the bind is `-try`: nothing ran, and
// the entry is gone for the next look. Any other failure to build the sandbox
// is the same on the next try, and stands. The plan is not made again: every
// attempt launches l.Argv as it was planned, and is checked against l.Hidden
// and l.Unmoved as they were captured. What each attempt does afresh is the
// gate: it reads the mounts off the argv, takes its hold on every source, arms
// a new filter and new pipes, and checks the mounts bubblewrap made. So a
// relaunch succeeds where the entry the host removed is bound with `-try`,
// which bubblewrap skips once its path is gone, and sees no entry the host
// added since the plan. The refusal is of a launch that ran nothing: it failed
// the gate's check or was too long to start. Past the last attempt, or once ctx
// is over, spawn's last result stands.
func Run[R any](ctx context.Context, l *Launch, spawn func(argv []string, files []*os.File) (R, error),
	vanished func(R) bool,
) (res R, refused, err error) {
	for attempt := 1; ; attempt++ {
		gate, gateErr := NewGate(l.Argv, l.Extra, l.Hidden, l.Unmoved, l.Rules)
		if gateErr != nil {
			return res, gateErr, nil
		}
		res, err = spawn(gate.Argv, gate.Files)
		long := TooLong(err, l.Remedy)
		refused = cmp.Or(gate.Finish(), long)
		if refused != nil || gate.Started() || err != nil || ctx.Err() != nil || !vanished(res) || attempt >= buildAttempts {
			return res, refused, err //nolint:wrapcheck // the caller words spawn's own failure
		}
	}
}
