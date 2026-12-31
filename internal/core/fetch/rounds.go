package fetchcore

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/stainless-code/verdict/internal/config"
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
		return readcommon.BundleBusy(c.root, c.dir)
	case err != nil:
		return &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf("could not lock %s for this fetch: %v", c.dir, err)}
	}
	c.round = &round{release: release, state: readcommon.BundleState(c.dir)}
	// The fetch that held the lock may have removed a bundle it had created.
	created, serr := config.NewLayout(c.bundleRoot).CreateBundleDir(filepath.Base(c.dir))
	if serr != nil {
		return stateRefusal(serr, c.dir)
	}
	c.createdDir = c.createdDir || created
	if c.round.place, err = readcommon.SetReviewAside(c.dir, c.round.state); err == nil {
		err = readcommon.BeginFetch(c.dir)
	}
	if err != nil {
		return &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf("could not set the earlier review aside: %v", err)}
	}
	return nil
}

// closeRound ends a fetch that is whole. Where the bundle has no review, it
// gets back the one that was written for the state it now holds, whichever
// fetch set it aside.
func (c *fetchRunCtx) closeRound() {
	r := c.takeRound()
	if r == nil {
		return
	}
	defer r.release()
	// Written while the fetch ran, so nobody can say about which state. Until it
	// is out of the way, the bundle stays one that record and post refuse.
	written, err := readcommon.SetReviewAside(c.dir, "")
	if err != nil {
		c.runner.Warn(core.Msgf("could not set aside a review that was written during this fetch, so record and post "+
			"refuse this bundle until you fetch it again: %v", err))
		return
	}
	if err := readcommon.EndFetch(c.dir); err != nil {
		c.runner.Warn(core.Msgf("%v", err))
		return
	}
	back, err := readcommon.BringReviewBack(c.dir, readcommon.BundleState(c.dir))
	if err != nil {
		c.runner.Warn(core.Msgf("could not bring the review of this state back: %v", err))
	}
	if r.place != "" && r.place != back {
		c.keptIn(r.place, "is about an earlier state of the change, so it does not count for this one")
	}
	if written != "" {
		c.keptIn(written, "was written while this fetch ran, so it does not count")
	}
}

// abandonRound ends a fetch that refused. What it wrote may be a part of
// another state, which the next fetch replaces. One that refused before it
// wrote any leaves the bundle as it was. A bundle that this fetch created goes
// again, while no other fetch can be at work in it.
func (c *fetchRunCtx) abandonRound() {
	if c.round != nil && c.round.place == "" && c.createdDir && !c.preview {
		c.discardRound()
		return
	}
	if c.round != nil && readcommon.FetchChangedNothing(c.dir, c.round.state) {
		c.closeRound()
		return
	}
	r := c.takeRound()
	if r == nil {
		return
	}
	defer r.release()
	if r.place != "" {
		c.keptIn(r.place, "is set aside, because this fetch did not finish; it comes back with the next fetch of the same change")
	}
}

func (c *fetchRunCtx) discardRound() {
	defer c.takeRound().release()
	if msg := c.discardCreatedBundle(); msg != "" {
		c.runner.Warn(msg)
	}
}

func (c *fetchRunCtx) takeRound() *round {
	r := c.round
	c.round = nil
	return r
}

func (c *fetchRunCtx) keptIn(place, why string) {
	c.runner.Warn(core.Msgf("the review in this bundle %s: %s; findings that were recorded stay", why,
		c.runner.display(filepath.Join(c.dir, place, "review.json"))))
}
