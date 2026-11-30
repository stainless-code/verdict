package run

import (
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/stainless-code/verdict/internal/jq"
)

// seedPathError is a path a review launch reads to make its throwaway home —
// a state directory, a directory on the way to a seed, a seed, the login
// database or its log — that is a link, or not the kind of file read there.
// The launch refuses rather than read through it. Its text names the path and
// the remedy, and it stays inspectable up to the command layer, which refuses
// it with its own code and hint rather than the binary's.
type seedPathError struct{ msg string }

// Error implements error.
func (e *seedPathError) Error() string { return e.msg }

// seedPathErrorf is a [seedPathError] saying format.
func seedPathErrorf(format string, args ...any) error {
	return &seedPathError{msg: fmt.Sprintf(format, args...)}
}

// namesNothing reports a link that names nothing, whose remedy cannot be the
// file it names. The stat is an existence check on the operator's own path,
// never a read, and it sees a target a root handle refuses to resolve because
// it leaves the root.
func namesNothing(path string) bool {
	_, err := os.Stat(path)
	return errors.Is(err, fs.ErrNotExist)
}

// nameSeed names the seed a refusal is about: one that is a link or not a
// regular file earns its own remedy, a refusal that already names its path
// stands, and every other failure says which seed it reads.
func nameSeed(seed string, err error) error {
	switch {
	case errors.Is(err, errSeedLinked) && namesNothing(seed):
		return seedPathErrorf("the seed %s is a link whose target is missing: remove the link and sign in again, "+
			"or copy a real file in its place", seed)
	case errors.Is(err, errSeedLinked):
		return seedPathErrorf("the seed %s is a link, not a regular file: copy the file it names in its place", seed)
	case errors.Is(err, errSeedIrregular):
		return seedPathErrorf("the seed %s is not a regular file: replace it with a regular file, "+
			"or move it aside and sign in again", seed)
	}
	if named, ok := errors.AsType[*seedPathError](err); ok {
		return named
	}
	return jq.NewErrf("the seed %s: %v", seed, err)
}

// unsafeDirectory is the error for path, on the way to a seed, whose lstat
// mode is not a directory's.
func unsafeDirectory(path string, mode fs.FileMode) error {
	switch {
	case mode&fs.ModeSymlink == 0:
		return seedPathErrorf("%s is not a directory: replace it with a directory, "+
			"or move it aside and sign in again", path)
	case namesNothing(path):
		return seedPathErrorf("the directory %s is a link whose target is missing: remove the link and sign in again", path)
	}
	return seedPathErrorf("the directory %s is a link: replace the link with the directory it names", path)
}

// nameDatabase names the login database a refusal is about. A database, or a
// log beside it, that is a link or not a regular file comes as the path error
// naming which of the two; every other failure says which database it reads.
// env is the variable that relocates the database.
func nameDatabase(env, db string, err error) error {
	leaf, ok := errors.AsType[*fs.PathError](err)
	if !ok {
		return jq.NewErrf("the database %s: %v", db, err)
	}
	linked := errors.Is(leaf, errSeedLinked)
	if leaf.Path != db {
		return unsafeLog(leaf.Path, linked)
	}
	switch {
	case !linked:
		return seedPathErrorf("the login database %s is not a regular file: replace it with a regular database file, "+
			"set %s to one, or move it aside and sign in again", db, env)
	case namesNothing(db):
		return seedPathErrorf("the login database %s is a link whose target is missing: remove the link "+
			"and sign in again", db)
	}
	// Moving the file into the link's place would leave its log behind.
	return seedPathErrorf("the login database %s is a link, not a regular file: set %s to the real path of "+
		"the file it names", db, env)
}

// unsafeLog is the error for a database's log that is a link, or else not a
// regular file.
func unsafeLog(path string, linked bool) error {
	switch {
	case !linked:
		return seedPathErrorf("the database log %s is not a regular file: replace it with a regular file, "+
			"or move it aside", path)
	case namesNothing(path):
		return seedPathErrorf("the database log %s is a link whose target is missing: remove the link", path)
	}
	return seedPathErrorf("the database log %s is a link, not a regular file: replace the link with "+
		"the file it names", path)
}

// unsafeRelocation is the error for the variable env naming value, a link,
// as its state directory.
func unsafeRelocation(env, value string) error {
	if namesNothing(value) {
		return seedPathErrorf("%s names %s, a link whose target is missing: point %s at a real directory, "+
			"or remove the link and sign in again", env, value, env)
	}
	return seedPathErrorf("%s names %s, a link, not a directory: point %s at the real directory, "+
		"or replace the link with the directory it names", env, value, env)
}

// linkFreeSource refuses a seeding source s reached through a symlink, naming
// the link and the variable env that can name the real directory instead.
func linkFreeSource(env string, s statePath) error {
	err := s.linkFree()
	link, ok := errors.AsType[*stateLinkError](err)
	switch {
	case !ok:
		return err
	case namesNothing(link.at):
		return seedPathErrorf("the state directory %s is reached through the link %s, whose target is missing: "+
			"remove the link and sign in again, or set %s to a real directory", s.path, link.at, env)
	}
	return seedPathErrorf("the state directory %s is reached through the link %s: replace the link with "+
		"the directory it names, or set %s to the real path of %s", s.path, link.at, env, s.path)
}
