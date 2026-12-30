package readcommon

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/noblock"
	"github.com/stainless-code/verdict/internal/reviewstate"
	"github.com/stainless-code/verdict/internal/shellquote"
)

const (
	kindBranch = "branch"
	kindRange  = "range"
	kindStash  = "stash"
	keyHead    = "head_sha"
	keyRange   = "range"
	gitHead    = "HEAD"
)

// Keys of source.json that a later check reads.
const (
	// KeyEndsAt says whether the reviewed commits ended at HEAD at the fetch.
	KeyEndsAt = "ends_at"
	// KeyFetchOptions holds what fetch-local was asked to review.
	KeyFetchOptions = "fetch_options"
)

// Values of [KeyEndsAt].
const (
	EndsAtHead    = gitHead
	EndsElsewhere = "elsewhere"
)

// LocalReview is what a yes about a local bundle is a yes to.
type LocalReview struct {
	// Elsewhere names reviewed commits that are not what is checked out: a range
	// that ended somewhere else, or a stash. It is "" for any other review.
	Elsewhere string
	// Missing are the reviewed paths that HEAD does not hold as reviewed.
	Missing []string
	// Unshown are the reviewed files whose content no reviewer could see.
	Unshown []string
}

// Note says it in one line, "" when HEAD holds all that was reviewed and a
// reviewer could read all of it.
func (r *LocalReview) Note() string {
	notes := []string{r.MissingNote()}
	if r.Elsewhere != "" {
		notes = []string{"for " + r.Elsewhere + ", not for what is checked out now"}
	}
	if len(r.Unshown) > 0 {
		notes = append(notes, "changed, but the review could not show the content: "+ListPaths(r.Unshown))
	}
	return strings.Join(slices.DeleteFunc(notes, func(note string) bool { return note == "" }), "; ")
}

// MissingNote names what HEAD does not hold as reviewed.
func (r *LocalReview) MissingNote() string {
	if len(r.Missing) == 0 {
		return ""
	}
	return "reviewed, but not in HEAD: " + ListPaths(r.Missing)
}

// ListPaths names the first of paths and counts the others.
func ListPaths(paths []string) string {
	const shown = 5
	names := make([]string, 0, shown)
	for _, path := range paths[:min(len(paths), shown)] {
		names = append(names, core.FoldLine(path))
	}
	text := strings.Join(names, ", ")
	if rest := len(paths) - shown; rest > 0 {
		text += fmt.Sprintf(" and %d more", rest)
	}
	return text
}

// ReadLocalReview reads what the bundle in dir reviewed against HEAD as it is
// now. ok is false for a bundle of another kind, and where git cannot tell.
func ReadLocalReview(ctx context.Context, runner core.Commander, root, dir string) (review LocalReview, ok bool) {
	c := checkout{runner: runner, root: root, dir: dir}
	if runner == nil {
		return LocalReview{}, false
	}
	switch kind := c.source(keyKind); {
	case kind == kindStash, kind == kindRange && c.source(KeyEndsAt) != EndsAtHead:
		return LocalReview{Elsewhere: c.commits(), Unshown: Unshown(dir)}, true
	case kind == kindBranch, kind == kindRange:
		moved, err := c.git().Between(ctx, c.source(keyHead), gitHead)
		return LocalReview{Missing: slices.Sorted(maps.Keys(moved)), Unshown: Unshown(dir)}, err == nil
	case kind == kindStaged, uncommitted(dir):
		review, err := c.uncommittedPart(ctx)
		return review, err == nil
	}
	return LocalReview{}, false
}

// Unshown lists the files that the bundle in dir has no content of. A review of
// commits, or of a pull request, reads what git holds of them.
func Unshown(dir string) []string {
	diff, err := noblock.ReadFile(dir + bundledDiff)
	if err != nil {
		return nil
	}
	return reviewstate.UnshownIn(string(diff))
}

// uncommittedPart lists the reviewed paths that HEAD does not hold as reviewed,
// and those whose content the diff did not show.
func (c *checkout) uncommittedPart(ctx context.Context) (LocalReview, error) {
	want, why := c.recorded()
	if why != "" {
		return LocalReview{}, jq.NewErrf("%s", why)
	}
	base, err := c.base(ctx)
	if err != nil {
		return LocalReview{}, err
	}
	head, err := c.git().Head(ctx, base)
	if err != nil {
		return LocalReview{}, err //nolint:wrapcheck // the caller only asks whether it worked
	}
	missing := slices.DeleteFunc(slices.Sorted(maps.Keys(want.Reviewed)), func(path string) bool {
		return head[path] == want.Reviewed[path]
	})
	return LocalReview{Missing: missing, Unshown: slices.Sorted(maps.Keys(want.Unshown))}, nil
}

func (c *checkout) source(key string) string { return JSONStr(c.dir+sourceFile, key) }

func (c *checkout) git() reviewstate.Git { return reviewstate.Git{Cmdr: c.runner, Root: c.root} }

func (c *checkout) commits() string {
	name := ShortSHA(c.source(keyBase)) + ".." + ShortSHA(c.source(keyHead))
	if c.source(keyKind) == kindStash {
		return c.source(keyRange) + " (" + name + ")"
	}
	return name
}

// commitsMoved says why a yes about commits that ended at HEAD does not count
// for HEAD as it is now. Only its content counts: a merge, a rebase, or a
// commit and its revert may lead to the same.
func (c *checkout) commitsMoved(ctx context.Context) string {
	kind := c.source(keyKind)
	switch {
	case kind != kindBranch && kind != kindRange:
		return ""
	case kind == kindRange && c.source(KeyEndsAt) == "":
		return whyOldBundle
	case kind == kindRange && c.source(KeyEndsAt) != EndsAtHead:
		return ""
	}
	head := c.source(keyHead)
	moved, err := c.git().Between(ctx, head, gitHead)
	if err != nil {
		return unreadable(err)
	}
	if len(moved) == 0 {
		return ""
	}
	reviewed, err := c.git().Between(ctx, c.source(keyBase), head)
	if err != nil {
		return unreadable(err)
	}
	return movedInWords(moved, reviewed)
}

func movedInWords(moved, reviewed reviewstate.Entries) string {
	paths := slices.Sorted(maps.Keys(moved))
	first, read := paths[0], false
	for _, path := range paths {
		if _, read = reviewed[path]; read {
			first = path
			break
		}
	}
	if !read {
		return gitHead + " changes " + core.FoldLine(first) + ", which this review did not read" + andMore(len(paths))
	}
	return gitHead + " holds " + core.FoldLine(first) + " in a version this review did not read" + andMore(len(paths))
}

func andMore(paths int) string {
	if paths < 2 {
		return ""
	}
	return fmt.Sprintf(" (and %d more)", paths-1)
}

const whyOldBundle = "this bundle is from an older verdict, which did not record what a review counts for"

// fetchCommand makes the same bundle again. An older version did not record the
// options, so what its bundle tells of them is all there is to repeat.
func (c *checkout) fetchCommand() string {
	words := []string{"verdict", "fetch-local", c.source("repo"), c.source("slug")}
	options, known := jsonFieldAt(c.dir+sourceFile, KeyFetchOptions)
	if known {
		for _, option := range jq.Elements(options) {
			words = append(words, jq.StrOf(option))
		}
	} else {
		words = append(words, c.knownOptions()...)
	}
	for i, word := range words {
		words[i] = shellquote.Arg(word)
	}
	command := strings.Join(words, " ")
	if !known {
		command += " (and the paths you gave it, if any)"
	}
	return command
}

func (c *checkout) knownOptions() []string {
	spec, kind := c.source(keyRange), c.source(keyKind)
	if spec == "" && kind != kindScan {
		return nil
	}
	switch kind {
	case kindStaged:
		return []string{"--staged"}
	case kindScan:
		return []string{"--scan"}
	case kindRange:
		return []string{"--range", spec}
	case kindBranch:
		return []string{"--base", strings.TrimSuffix(spec, "..."+gitHead)}
	case kindStash:
		return []string{"--stash", strings.Trim(strings.TrimPrefix(spec, "stash@"), "{}")}
	}
	return nil
}
