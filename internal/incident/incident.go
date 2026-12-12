// Package incident owns the tracked incident ledger: the merges a later
// revert or incident was traced back to, so `trend --incidents` can measure
// the reviews that missed them. internal/core/learn attaches rows through
// [Upsert]; internal/core/trend reads them through [Read].
package incident

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/jq"
)

// File is the tracked ledger at the reviewed repository root.
const File = ".verdict/incidents.jsonl"

// Version is the only ledger schema version this build reads or writes.
const Version = "1"

const (
	keySchemaVersion       = "schema_version"
	keyBundle              = "bundle"
	keySha                 = "sha"
	keyPaths               = "paths"
	keyNote                = "note"
	keyURL                 = "url"
	keyDetectedAt          = "detected_at"
	newline          int64 = 1
)

// Store-read sentinels: callers keep their own postures, so the reader says
// why the ledger did not load instead of choosing a message.
var (
	// ErrMissing marks an absent ledger (anything but a regular file).
	ErrMissing = errors.New("incident ledger missing")
	// ErrCorrupt marks a present ledger that is oversized, does not decode,
	// or holds a row this build cannot read.
	ErrCorrupt = errors.New("incident ledger unreadable")
	errInvalid = errors.New("incident row invalid")
	// ErrTooLarge marks a ledger whose next row would push the file past the
	// reader's cap. The attach writes nothing: a ledger no Read can open would
	// block every later attach and `trend --incidents` with it.
	ErrTooLarge = errors.New("incident ledger full")
)

func invalidf(format string, a ...any) error {
	return fmt.Errorf("%w: %s", errInvalid, fmt.Sprintf(format, a...)) //nolint:wrapcheck // the file's one error constructor
}

const (
	// minShaLen is the shortest abbreviation git itself resolves.
	minShaLen = 7
	maxShaLen = 40
)

// Row is one attached incident: the merge (`sha`) a review bundle shipped and
// the paths the later revert or incident touched.
type Row struct { //nolint:govet // field order mirrors the published ledger row
	SchemaVersion string   `json:"schema_version"`
	Bundle        string   `json:"bundle"`
	Sha           string   `json:"sha"`
	Paths         []string `json:"paths"`
	Note          *string  `json:"note"`
	URL           *string  `json:"url"`
	DetectedAt    string   `json:"detected_at"`
}

// Read decodes the ledger: one row per line, in file order, or ErrMissing /
// ErrCorrupt.
func Read(root string) ([]Row, error) {
	lines, err := readLines(root)
	if err != nil {
		return nil, err
	}
	rows := make([]Row, 0, len(lines))
	for _, line := range lines {
		rows = append(rows, line.row)
	}
	return rows, nil
}

// Upsert appends row unless its (bundle, sha) pair is already stored, keeping
// one row per pair and the file sorted by bundle then sha. An existing pair
// leaves every byte of the file untouched. Stored lines are rewritten
// verbatim, so a field this build does not read survives the write. The whole
// read-modify-write holds the ledger's lock, so parallel attaches keep every
// row. It returns the row the ledger holds for the pair, which for an existing
// pair is the stored one: the caller reports what is attached, not what it
// asked to attach.
func Upsert(root string, row *Row) (*Row, bool, error) {
	if err := Validate(row); err != nil {
		return nil, false, err
	}
	unlock, err := lock(root, lockWait)
	if err != nil {
		return nil, false, err
	}
	defer unlock()
	lines, err := readLines(root)
	if err != nil && !errors.Is(err, ErrMissing) {
		return nil, false, err
	}
	kept, appended, text, err := plan(lines, row)
	if err != nil || !appended {
		return kept, appended, err
	}
	if err := writeLines(root, append(lines, line{row: *row, text: text})); err != nil {
		return nil, false, err
	}
	return kept, true, nil
}

// Plan answers what [Upsert] would do with row, without writing: the row the
// ledger would hold for the pair, whether the pair is new, and the refusal the
// write would earn — the same refusal, so a dry run never promises an append
// the write refuses. It takes no lock, like every other read.
func Plan(root string, row *Row) (*Row, bool, error) {
	if err := Validate(row); err != nil {
		return nil, false, err
	}
	lines, err := readLines(root)
	if err != nil && !errors.Is(err, ErrMissing) {
		return nil, false, err
	}
	kept, appended, _, err := plan(lines, row)
	return kept, appended, err
}

func plan(lines []line, row *Row) (*Row, bool, string, error) {
	if existing, ok := stored(lines, row); ok {
		kept := existing.row
		return &kept, false, "", nil
	}
	text := encode(row)
	if err := refuseOverCap(size(lines) + int64(len(text)) + newline); err != nil {
		return nil, false, "", err
	}
	appended := *row
	return &appended, true, text, nil
}

func stored(lines []line, row *Row) (line, bool) {
	for _, existing := range lines {
		if existing.row.Bundle == row.Bundle && existing.row.Sha == row.Sha {
			return existing, true
		}
	}
	return line{}, false
}

func size(lines []line) int64 {
	total := int64(0)
	for _, l := range lines {
		total += int64(len(l.text)) + newline
	}
	return total
}

func refuseOverCap(bytes int64) error {
	if bytes <= jq.MaxKBBytes {
		return nil
	}
	return fmt.Errorf("%w: %d bytes would pass the %d-byte read cap", //nolint:wrapcheck // the sentinel is the contract
		ErrTooLarge, bytes, jq.MaxKBBytes)
}

func writeLines(root string, lines []line) error {
	slices.SortStableFunc(lines, compareLines)
	var sb strings.Builder
	for _, l := range lines {
		sb.WriteString(l.text)
		sb.WriteByte('\n')
	}
	return atomic.WriteFile(path(root), []byte(sb.String()))
}

// Validate reports why row cannot be stored or measured. A row that fails it
// is never written, and a stored row that fails it refuses the read.
func Validate(row *Row) error {
	if err := validateIdentity(row); err != nil {
		return err
	}
	return validatePaths(row)
}

func validateIdentity(row *Row) error {
	if row.SchemaVersion != Version {
		return invalidf("%s %q is not %q", keySchemaVersion, row.SchemaVersion, Version)
	}
	if !singleElement(row.Bundle) {
		return invalidf("%s %q is not one bundle name", keyBundle, row.Bundle)
	}
	if !ValidSha(row.Sha) {
		return invalidf("%s %q is not 7-40 lowercase hex digits", keySha, row.Sha)
	}
	if _, err := time.Parse(time.RFC3339, row.DetectedAt); err != nil {
		return invalidf("%s %q is not RFC 3339", keyDetectedAt, row.DetectedAt)
	}
	return nil
}

func validatePaths(row *Row) error {
	if len(row.Paths) == 0 {
		return invalidf("%s holds no path", keyPaths)
	}
	for _, p := range row.Paths {
		if p == "" || strings.ContainsFunc(p, unicode.IsControl) {
			return invalidf("%s holds an empty or control-bearing path", keyPaths)
		}
	}
	return nil
}

func singleElement(name string) bool {
	return name != "" && name != "." && name != ".." &&
		!strings.ContainsAny(name, `/\`) && !strings.ContainsFunc(name, unicode.IsControl)
}

// ValidSha reports whether sha is a git-abbreviated or full lowercase object
// id: the one sha rule the attach and the read share.
func ValidSha(sha string) bool {
	if len(sha) < minShaLen || len(sha) > maxShaLen {
		return false
	}
	for _, r := range sha {
		if !strings.ContainsRune("0123456789abcdef", r) {
			return false
		}
	}
	return true
}

type line struct {
	row  Row
	text string
}

func readLines(root string) ([]line, error) {
	file := path(root)
	if !isFile(file) {
		return nil, ErrMissing //nolint:wrapcheck // the package's own sentinel
	}
	raw, err := jq.CappedFile(file, jq.MaxKBBytes)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCorrupt, err) //nolint:wrapcheck // the read already caps and decodes
	}
	var lines []line
	for text := range strings.SplitSeq(string(raw), "\n") {
		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}
		row, err := decode(text)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrCorrupt, err) //nolint:wrapcheck // the decode error is the cause
		}
		lines = append(lines, line{row: row, text: text})
	}
	return lines, nil
}

func decode(text string) (Row, error) {
	doc, err := jq.DecodeOrdered([]byte(text))
	if err != nil {
		return Row{}, err //nolint:wrapcheck // readLines wraps every decode failure into ErrCorrupt
	}
	obj, ok := doc.(*jq.Obj)
	if !ok {
		return Row{}, invalidf("row is not a JSON object")
	}
	row, err := rowOf(obj)
	if err != nil {
		return Row{}, err
	}
	if err := Validate(&row); err != nil {
		return Row{}, err
	}
	return row, nil
}

func rowOf(obj *jq.Obj) (Row, error) {
	var row Row
	var err error
	if row.SchemaVersion, err = stringField(obj, keySchemaVersion); err != nil {
		return Row{}, err
	}
	if row.Bundle, err = stringField(obj, keyBundle); err != nil {
		return Row{}, err
	}
	if row.Sha, err = stringField(obj, keySha); err != nil {
		return Row{}, err
	}
	if row.DetectedAt, err = stringField(obj, keyDetectedAt); err != nil {
		return Row{}, err
	}
	if row.Paths, err = pathsField(obj); err != nil {
		return Row{}, err
	}
	if row.Note, err = optionalString(obj, keyNote); err != nil {
		return Row{}, err
	}
	if row.URL, err = optionalString(obj, keyURL); err != nil {
		return Row{}, err
	}
	return row, nil
}

func stringField(obj *jq.Obj, key string) (string, error) {
	v, _ := obj.Get(key)
	if v == nil {
		return "", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", invalidf("%s is not a string", key)
	}
	return s, nil
}

func optionalString(obj *jq.Obj, key string) (*string, error) {
	v, _ := obj.Get(key)
	if v == nil {
		return nil, nil //nolint:nilnil // an absent optional field is null, not an error
	}
	s, ok := v.(string)
	if !ok {
		return nil, invalidf("%s is neither null nor a string", key)
	}
	return &s, nil
}

func pathsField(obj *jq.Obj) ([]string, error) {
	v, _ := obj.Get(keyPaths)
	if v == nil {
		return nil, nil
	}
	list, ok := v.([]any)
	if !ok {
		return nil, invalidf("%s is not an array", keyPaths)
	}
	paths := make([]string, 0, len(list))
	for _, item := range list {
		s, ok := item.(string)
		if !ok {
			return nil, invalidf("%s holds a non-string element", keyPaths)
		}
		paths = append(paths, s)
	}
	return paths, nil
}

// Doc renders one row as the object an attach reports: the row's own fields,
// without the schema version, which belongs to the file rather than the row.
func Doc(row *Row) *jq.Obj {
	return jq.NewObj(rowFields(row)...)
}

func encode(row *Row) string {
	return jq.NewObj(append([]any{keySchemaVersion, row.SchemaVersion}, rowFields(row)...)...).MarshalCompact()
}

func rowFields(row *Row) []any {
	return []any{
		keyBundle, row.Bundle,
		keySha, row.Sha,
		keyPaths, pathList(row.Paths),
		keyNote, optionalValue(row.Note),
		keyURL, optionalValue(row.URL),
		keyDetectedAt, row.DetectedAt,
	}
}

func pathList(paths []string) []any {
	out := make([]any, 0, len(paths))
	for _, p := range paths {
		out = append(out, p)
	}
	return out
}

func optionalValue(p *string) any {
	if p == nil {
		return nil
	}
	return *p
}

// CompareRows orders rows by bundle, then sha: the ledger's own order, which
// the rewrite and the measurement join both sort by.
//
//nolint:gocritic // slices.SortStableFunc's comparator takes value rows
func CompareRows(a, b Row) int {
	if a.Bundle != b.Bundle {
		return strings.Compare(a.Bundle, b.Bundle)
	}
	return strings.Compare(a.Sha, b.Sha)
}

func compareLines(a, b line) int { //nolint:gocritic // lines are copied while sorting one ledger
	return CompareRows(a.row, b.row)
}

func path(root string) string {
	if root == "" {
		return File
	}
	return filepath.Join(root, filepath.FromSlash(File))
}

func isFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}
