package spend

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/storepath"
)

// LedgerFile is the bundle's spend receipt ledger.
const LedgerFile = "budget.json"

// checkoutPrefix starts the name of every isolated checkout verdict puts in
// the state directory.
const checkoutPrefix = ".worktree-"

// gitFileLimit bounds a linked worktree's `.git` file: one path.
const gitFileLimit = 64 << 10

// The remedies an unreadable receipt names, by what is wrong with it.
const (
	fixAccess  = "make it readable (check its permissions and the disk)"
	fixLink    = "replace the link with a file of its own"
	fixKind    = "move it aside"
	fixContent = "repair its JSON, or move it aside after noting the spend it records, which verdict then stops counting"
	fixChange  = "wait for whatever is writing it"

	fixLinkedDir = "replace the link with a real directory"
)

// A read that lands while a concurrent write replaces the file is retried.
const (
	receiptAttempts = 20
	receiptBackoff  = 5 * time.Millisecond
)

// unreadableError is a spend receipt that is there but cannot be counted. It
// is never read as no spend.
type unreadableError struct {
	path string
	why  string
	fix  string
}

func (e *unreadableError) Error() string {
	return e.path + " " + e.why + " — " + e.fix + ", then re-run"
}

func unreadable(path, why, fix string) error {
	return &unreadableError{path: filepath.ToSlash(path), why: why, fix: fix}
}

// IsCheckout reports whether dir is one of verdict's isolated checkouts, which
// hold a project's own files and never spend receipts: a linked git worktree
// (its .git is a `gitdir:` file) under the checkout prefix. A bundle that only
// carries the prefix is a bundle, and its receipts count.
func IsCheckout(dir string) bool {
	if !strings.HasPrefix(filepath.Base(dir), checkoutPrefix) {
		return false
	}
	dotgit := filepath.Join(dir, ".git")
	if info, err := os.Lstat(dotgit); err != nil || !info.Mode().IsRegular() {
		return false
	}
	raw, err := jq.CappedFile(dotgit, gitFileLimit)
	return err == nil && bytes.HasPrefix(raw, []byte("gitdir: "))
}

// CheckLedger reports why [ReadLedger] could not read raw back as a ledger, or
// would not with room more bytes appended; nil when it could. A writer asks
// before it replaces the file, so it never writes one the next read refuses.
func CheckLedger(raw []byte, room int64) error {
	if int64(len(raw))+room > jq.MaxCostBytes {
		//nolint:wrapcheck // the writer's own sentence, wrapped by its refusal
		return errors.New("the ledger would be larger than any spend record: move it aside after noting " +
			"the spend it records, which verdict then stops counting, then re-run")
	}
	if _, ok := parseRows(raw, false); !ok {
		//nolint:wrapcheck // the writer's own sentence, wrapped by its refusal
		return errors.New("the new receipt would not read back as a JSON spend record, so nothing was written")
	}
	return nil
}

// accessError names a failed file call by its cause alone: the path is
// already in the sentence.
func accessError(path string, err error) error {
	if pe, ok := errors.AsType[*fs.PathError](err); ok {
		err = pe.Err
	}
	return unreadable(path, "cannot be read ("+err.Error()+")", fixAccess)
}

// ReadLedger returns the rows of the bundle's budget.json, each a *[jq.Obj]:
// nil when there is no ledger, empty when it holds no row. Only the first look
// at the name may answer "no ledger". A link, a file that cannot be read, and
// anything but a JSON array of objects are errors that name the file and its
// remedy, so no caller can mistake them for no spend.
func ReadLedger(bundleDir string) ([]any, error) {
	rows, err := readRows(bundleDir, LedgerFile, false)
	return rows, err
}

// readRows reads one receipt file's records under [ReadLedger]'s rule. A cost
// record may be one object instead of an array (single).
func readRows(bundleDir, name string, single bool) ([]any, error) {
	raw, found, err := readReceipt(bundleDir, name)
	if err != nil || !found {
		return nil, err
	}
	rows, ok := parseRows(raw, single)
	if !ok {
		return nil, unreadable(filepath.Join(bundleDir, name), "is not a JSON spend record", fixContent)
	}
	return rows, nil
}

// parseRows decodes raw as an array of objects, or one object when single.
// An empty array is an empty, non-nil slice.
func parseRows(raw []byte, single bool) ([]any, bool) {
	doc, err := jq.DecodeOrdered(raw)
	if err != nil {
		return nil, false
	}
	rows, array := doc.([]any)
	switch {
	case !array && !single:
		return nil, false
	case !array:
		rows = []any{doc}
	case rows == nil:
		rows = []any{}
	}
	return rows, !slices.ContainsFunc(rows, notObject)
}

func notObject(row any) bool {
	_, ok := row.(*jq.Obj)
	return !ok
}

// linkedStore reports a link at dir or above it in the store. Followed, it
// answers for another tree; dangling, it reads as nothing spent. Only a
// directory that is truly missing means that.
func linkedStore(dir string) error {
	err := storepath.CheckDir(dir)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, storepath.ErrLinked):
		return unreadable(dir, "is a symlink or sits below one", fixLinkedDir)
	}
	return accessError(dir, err)
}

// readReceipt reads one regular file below bundleDir, following no final link,
// bounded to jq.MaxCostBytes. found is false only when the first look finds
// nothing: a name that goes missing or turns into something else afterwards
// is an error.
func readReceipt(bundleDir, name string) (raw []byte, found bool, err error) {
	path := filepath.Join(bundleDir, name)
	if err := linkedStore(bundleDir); err != nil {
		return nil, false, err
	}
	root, err := os.OpenRoot(bundleDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, accessError(path, err)
	}
	defer func() { _ = root.Close() }()
	info, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	raw, err = readRetried(root, name, path, info, err)
	return raw, err == nil, err
}

// readRetried reads the file the first look found, looking again after a
// failure a concurrent replace explains. A later look never reads as absent.
func readRetried(root *os.Root, name, path string, info fs.FileInfo, lookErr error) ([]byte, error) {
	for attempt := 1; ; attempt++ {
		raw, again, err := readFound(root, name, path, info, lookErr)
		if !again || attempt == receiptAttempts {
			return raw, err
		}
		time.Sleep(receiptBackoff)
		info, lookErr = root.Lstat(name)
	}
}

// readFound reads the file the look at name found. again reports a failure a
// concurrent replace of the file explains, so a later look may succeed.
func readFound(root *os.Root, name, path string, info fs.FileInfo, lookErr error) (raw []byte, again bool, err error) {
	switch {
	case lookErr != nil:
		return nil, atomic.Transient(lookErr), accessError(path, lookErr)
	case info.Mode()&fs.ModeSymlink != 0:
		return nil, false, unreadable(path, "is a symlink", fixLink)
	case !info.Mode().IsRegular():
		return nil, false, unreadable(path, "is not a regular file", fixKind)
	}
	file, err := openNoBlock(root, name)
	if err != nil {
		return nil, atomic.Transient(err) || errors.Is(err, fs.ErrNotExist), accessError(path, err)
	}
	defer func() { _ = file.Close() }()
	return readHeld(root, name, path, file)
}

// readHeld reads the open file after checking that name still names it and is
// no link: [os.Root] follows a link that stays inside it, so one swapped in
// before the open is caught here.
func readHeld(root *os.Root, name, path string, file *os.File) (raw []byte, again bool, err error) {
	opened, err := file.Stat()
	if err != nil {
		return nil, false, accessError(path, err)
	}
	now, err := root.Lstat(name)
	if err != nil || !hostsandbox.SameFile(now, opened) || !opened.Mode().IsRegular() {
		return nil, true, unreadable(path, "changed while it was read", fixChange)
	}
	raw, err = jq.Capped(file, jq.MaxCostBytes)
	if errors.Is(err, jq.ErrTooLarge) {
		return nil, false, unreadable(path, "is larger than any spend record", fixContent)
	}
	if err != nil {
		return nil, false, accessError(path, err)
	}
	return raw, false, nil
}
