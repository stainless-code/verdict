package run

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
)

// seedPathError is a path a review launch reads to make its throwaway home —
// a state directory, a directory on the way to a seed, a seed, the login
// database or its log — that it cannot seed from: a link, a hard link, not the
// kind of file read there, or unreadable. The launch refuses rather than read
// through it. Its text names the path and the remedy, and it stays inspectable
// up to the command layer, which refuses it with its own code and hint rather
// than the binary's.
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

// otherName is what a hard link makes of a file seeding reads.
const otherName = "has another hard link, so it may be a different file under this name"

// nameSeed names the seed a refusal is about, with the remedy for what is
// wrong with it; a refusal that already names its path stands.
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
	case errors.Is(err, errSeedHardLinked):
		return seedPathErrorf("the seed %s %s: replace it with a copy of its own", seed, otherName)
	case errors.Is(err, errSeedOversized):
		return seedPathErrorf("the seed %s is larger than a login or configuration file: put that file back "+
			"in its place, or move it aside and sign in again", seed)
	}
	return unreadableSeed("the seed "+seed, err)
}

// nameSource names the state directory a refusal is about.
func nameSource(dir string, err error) error {
	return unreadableSeed("the state directory "+dir, err)
}

// unreadableSeed is the refusal for what, which could not be read for err; a
// refusal that already names its path stands.
func unreadableSeed(what string, err error) error {
	if named, ok := errors.AsType[*seedPathError](err); ok {
		return named
	}
	if errors.Is(err, errSeedChanged) {
		return seedPathErrorf("%s kept changing while it was read: re-run once nothing is rewriting it", what)
	}
	return seedPathErrorf("%s cannot be read (%v): make it readable, or move it aside and sign in again", what, err)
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
// log beside it, that is not a file seeding reads comes as the path error
// naming which of the two; a refusal that already names its path stands. env is
// the variable that relocates the database.
func nameDatabase(env, db string, err error) error {
	leaf, ok := errors.AsType[*fs.PathError](err)
	switch {
	case !ok:
		return unreadableSeed("the login database "+db, err)
	case errors.Is(leaf, errSeedChanged):
		return unreadableSeed(leaf.Path, errSeedChanged)
	case leaf.Path != db:
		return unsafeLog(leaf.Path, leaf.Err)
	case errors.Is(leaf, errSeedHardLinked):
		return seedPathErrorf("the login database %s %s: replace it with a copy of its own, leaving its log "+
			"beside it", db, otherName)
	case !errors.Is(leaf, errSeedLinked):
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

// unsafeLog is the error for a database's log that is a link, a hard link, or
// not a regular file.
func unsafeLog(path string, why error) error {
	switch {
	case errors.Is(why, errSeedHardLinked):
		return seedPathErrorf("the database log %s %s: replace it with a copy of its own", path, otherName)
	case !errors.Is(why, errSeedLinked):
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
// Every refusal is a [seedPathError].
func linkFreeSource(env string, s statePath) error {
	err := s.linkFree()
	link, ok := errors.AsType[*stateLinkError](err)
	switch {
	case err == nil:
		return nil
	case !ok:
		return seedPathErrorf("%v", err)
	case namesNothing(link.at):
		return seedPathErrorf("the state directory %s is reached through the link %s, whose target is missing: "+
			"remove the link and sign in again, or set %s to a real directory", s.path, link.at, env)
	}
	return seedPathErrorf("the state directory %s is reached through the link %s: replace the link with "+
		"the directory it names, or set %s to the real path of %s", s.path, link.at, env, s.path)
}
