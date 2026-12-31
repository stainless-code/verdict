package hostsandbox

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// A busy machine stretches a try, and the more often one meets a change. So a
// launch is given time and not a number of tries: programs that start or build
// something are done with their folders in the cache after a few seconds.
const (
	triesFor     = 10 * time.Second
	leastTries   = 3
	firstPause   = 50 * time.Millisecond
	longestPause = time.Second
)

var testTries int

// TriesForTest sets how often a launch is planned for the rest of this process,
// however long that takes, and returns the function that restores the shipped
// limit. A test that keeps its home in the user's cache directory shares that
// directory with every other program: more tries keep what those do there from
// deciding it. No product caller touches it.
func TriesForTest(tries int) (restore func()) {
	prev := testTries
	testTries = tries
	return func() { testTries = prev }
}

// ChurnError is a launch that ran nothing because path, an entry of a directory
// the sandbox rebuilds, came or went while bubblewrap built it. Of the refusals
// to launch it is the only one that a new plan may answer.
type ChurnError struct {
	path   string
	tries  int
	secret bool
}

// Unhidden reports that the launch did not start because it would have left a
// file open to the command that an earlier try hid.
func (e *ChurnError) Unhidden() bool { return e.secret }

// Error implements error.
func (e *ChurnError) Error() string {
	times := ""
	if e.secret {
		return fmt.Sprintf("another program deleted, renamed or replaced %q, which the sandbox hides, while it was being "+
			"built, and after %d tries verdict still cannot hide what it held; nothing ran", e.path, e.tries)
	}
	if e.tries > 1 {
		times = fmt.Sprintf(", in each of %d tries (this path in the last one)", e.tries)
	}
	return fmt.Sprintf("another program created, deleted or replaced %q while the sandbox was being built%s; "+
		"nothing ran: run it again once nothing is changing the entries of %q", e.path, times, filepath.Dir(e.path))
}

// Tries is every try at one command's launch. A try is planned anew, so what
// one plan hid could be absent from the next: a key moved out of its directory
// between two plans is an ordinary file to the second. Tries therefore judges
// each launch by the plans of all tries so far, and a later try is never let
// through where an earlier one would have been stopped.
type Tries struct {
	since   time.Time
	latest  map[string]*hiddenOnce
	hidden  []*Hidden
	unmoved []func() error
	files   []*hiddenOnce
	pause   time.Duration
	made    int
}

// Judge counts a try and returns what its gate must hold the launch to: hidden
// and unmoved as this try planned them, and as every try before it did.
func (t *Tries) Judge(hidden *Hidden, unmoved func() error) (*Hidden, func() error) {
	if t.made == 0 {
		t.since, t.pause = time.Now(), firstPause
	}
	t.made++
	all := new(Hidden)
	if hidden != nil {
		*all = *hidden
	}
	all.earlier = t.hidden
	if hidden != nil {
		t.hidden = append(slices.Clip(t.hidden), hidden)
	}
	if unmoved != nil {
		t.unmoved = append(t.unmoved, unmoved)
	}
	return all, t.stillUnmoved
}

func (t *Tries) stillUnmoved() error {
	for _, unmoved := range t.unmoved {
		if err := unmoved(); err != nil {
			return err
		}
	}
	return nil
}

// Again reports, after a short pause, whether err leaves another try to plan:
// it says that an entry came or went, time is left, and ctx is not over. A
// [ChurnError] it gives up on says how often the launch was tried.
func (t *Tries) Again(ctx context.Context, err error) bool {
	churned, ok := errors.AsType[*ChurnError](err)
	if !ok {
		return false
	}
	churned.tries = t.made
	if t.over() {
		return false
	}
	pause := t.pause
	t.pause = min(2*pause, longestPause)
	select {
	case <-ctx.Done():
		return false
	case <-time.After(pause):
		return true
	}
}

func (t *Tries) over() bool {
	if testTries > 0 {
		return t.made >= testTries
	}
	return t.made >= leastTries && time.Since(t.since) >= triesFor
}

// changedPath matches bubblewrap's reports that it could not mount over or from
// a path because that path was gone, or no longer the file or folder that the
// plan found. The words are those of the releases 0.4.1 to 0.13.1. A report in
// any other words is no reason to try again.
var changedPath = regexp.MustCompile(`(?m)^(?:<\d+>)?bwrap: (?:` + strings.Join([]string{
	// An entry of a rebuilt folder. One removed between the mount and
	// bubblewrap's look at the mount table is there under a name that ends in
	// " (deleted)", which 0.6.1 does not say.
	`Can't bind mount (?:/oldroot)?(/.*?) on /.*: (?:.*: )?No such file or directory`,
	`Can't bind mount (?:/oldroot)?(/.*?) on /.*: Unable to find (?:".* \(deleted\)"|destination) in mount table`,
	// What [View.Withhold] covers or rebuilds: bubblewrap makes the missing
	// mount point, which the read-only host refuses.
	`Can't (?:create file(?: at)?|mkdir(?: parents for)?) (/.*): (?:Read-only file system|Not a directory|Is a directory)`,
	`(?:Destination is not a (?:file|directory)|Can't mount on symlink destination) (/.*)`,
}, "|") + `)$`)

// Refused ends the gate of a launch that has returned, with err and having
// printed output, and reports why the command never ran, nil where it did or
// where the launch failed for a reason of its own. It is a [ChurnError] when
// bubblewrap ended because a path was gone when it was mounted. remedy words a
// launch too long to start.
func (g *Gate) Refused(output string, err error, remedy string) error {
	refused := cmp.Or(g.Finish(), TooLong(err, remedy))
	if refused != nil || err != nil {
		return refused //nolint:wrapcheck // the gate's own
	}
	return g.ended(output)
}

// ended asks first whether the command can have begun. bubblewrap waits for g
// before it starts it, and where g let it go, output may be the command's own
// words.
func (g *Gate) ended(output string) error {
	if g.Started() {
		return nil
	}
	if changed := changedPath.FindStringSubmatch(output); changed != nil {
		return &ChurnError{path: strings.Clone(cmp.Or(changed[1:]...))}
	}
	return nil
}

// cameOrWent reports that m does not hold only because its entry was deleted or
// replaced by another file or directory since the plan. An entry that is or was
// a link, or that showed or now names something hidden, was relinked: that is
// refused for good.
func (g *Gate) cameOrWent(m *mount, root string, table map[string][]string) bool {
	if m.option != roBindTryOption || m.held != nil && isLink(m.held.Info) {
		return false
	}
	got, err := os.Lstat(root + m.landed(table))
	if err != nil || g.hides(m, got) {
		return false
	}
	now, err := os.Lstat(m.led)
	if errors.Is(err, fs.ErrNotExist) {
		return true
	}
	return err == nil && !g.hides(m, now)
}

func (g *Gate) hides(m *mount, info fs.FileInfo) bool {
	shows, err := g.hidden.shows(info, m.at, m.through)
	return err != nil || shows != "" || isLink(info)
}

func isLink(info fs.FileInfo) bool { return info.Mode()&fs.ModeSymlink != 0 }
