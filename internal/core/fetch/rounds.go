package fetchcore

import (
	"context"
	"errors"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/storelock"
)

// round is the review a fetch found in the bundle, and what it was about.
type round struct {
	release func()
	state   string
	place   string
}

// openRound takes the bundle for this fetch and moves its review aside before
// anything of the new state is written: a fetch that is killed halfway must not
// leave a review beside a change it never saw.
func (c *fetchRunCtx) openRound(ctx context.Context) *core.RefusalError {
	release, err := readcommon.LockBundle(ctx, c.dir, storelock.DefaultWait)
	switch {
	case errors.Is(err, storelock.ErrBusy):
		return &core.RefusalError{Code: "store-busy", Message: core.Msgf("another fetch is at work on %s", c.dir)}
	case err != nil:
		return &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf("could not lock %s for this fetch: %v", c.dir, err)}
	}
	c.round = &round{release: release, state: readcommon.BundleState(c.dir)}
	if c.round.state == "" {
		return nil
	}
	c.round.place, err = readcommon.SetReviewAside(c.dir)
	if err != nil {
		return &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf("could not set the earlier review aside: %v", err)}
	}
	return nil
}

// closeRound puts the review back when the bundle holds the state it was
// written for, also after a refusal that changed nothing.
func (c *fetchRunCtx) closeRound() {
	r := c.round
	if r == nil {
		return
	}
	c.round = nil
	defer r.release()
	if r.state == "" {
		return
	}
	if readcommon.BundleState(c.dir) == r.state {
		c.putBack(r.place)
		return
	}
	// Something may have written a review while the fetch ran.
	later, err := readcommon.SetReviewAside(c.dir)
	if err != nil {
		c.runner.Warn(core.Msgf("could not set the earlier review aside: %v", err))
	}
	if r.place != "" || later != "" {
		c.runner.Warn(core.Msgf("the change is not the one the review in this bundle was written for: that review does not "+
			"count for it and is kept in %s; findings that were recorded stay", c.runner.display(readcommon.EarlierReview(c.dir))))
	}
}

func (c *fetchRunCtx) putBack(place string) {
	if place == "" {
		return
	}
	if err := readcommon.PutReviewBack(c.dir, place); err != nil {
		c.runner.Warn(core.Msgf("could not put the review back from %s: %v", place, err))
	}
}
