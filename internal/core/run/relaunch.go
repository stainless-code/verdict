package run

import (
	"context"

	"github.com/stainless-code/verdict/internal/hostsandbox"
)

// relaunched runs launch, one planned launch in box, and again while the
// sandbox could not be built because an entry of a rebuilt directory came or
// went meanwhile (hostsandbox.Tries). launch plans everything a launch plans,
// so each try sees the host as it is by then. No try follows one whose program
// began: the agent runs, and is paid for, at most once.
func relaunched[R any](ctx context.Context, box *reviewBox, launch func(*reviewBox) (R, error)) (R, error) {
	planned := *box
	planned.tries = new(hostsandbox.Tries)
	defer planned.tries.Close()
	for {
		res, err := launch(&planned)
		if !planned.tries.Again(ctx, err) {
			return res, err
		}
	}
}
