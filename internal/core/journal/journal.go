// Package journal owns the per-bundle append-only audit trail
// (<state>/verdict/journal/<repo-key>/<pr>.jsonl): start/end invocation
// records, content-digest bundle sweeps and write diffs, lock-guarded appends
// with whole-line truncation at the size cap, and the lock-free streaming fold
// reader.
package journal

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/storelock"
	"github.com/stainless-code/verdict/internal/storepath"
)

const (
	// SchemaVersion is the wire schema version every journal line carries.
	SchemaVersion = "1"

	// PhaseStart marks the opening line of a verb invocation.
	PhaseStart = "start"
	// PhaseEnd marks the closing line of a verb invocation.
	PhaseEnd = "end"
	// PhaseTruncated marks a truncation notice prepended after a cap rewrite.
	PhaseTruncated = "truncated"

	// ChannelCLI identifies an invocation entered through the CLI front door.
	ChannelCLI = "cli"
	// ChannelMCP identifies an invocation entered through the MCP server.
	ChannelMCP = "mcp"

	// MaxBytes is the journal size cap (1 MiB) that triggers whole-line
	// truncation after an append.
	MaxBytes int64 = 1 << 20
	// KeepBytes is the target tail size (512 KiB) retained on truncation.
	KeepBytes int64 = 512 << 10

	// journalFileMode is the owner-only permission mode for journal files.
	journalFileMode os.FileMode = 0o600
	// journalDirMode is the owner-only permission mode for state directories.
	journalDirMode os.FileMode = 0o700
)

// WarningMessage formats the frozen diagnostic warning for an append failure.
func WarningMessage(path string, err error) string {
	return fmt.Sprintf("journal: could not append to %s: %v", path, err)
}

// AppendStart marshals and appends a start line to path under the advisory
// store lock sitting beside it.
func AppendStart(path string, line *StartLine, now time.Time) error {
	raw, err := marshalLine(line)
	if err != nil {
		return err
	}
	return appendLineWithLimits(path, line.Repo, raw, now, storelock.DefaultWait, MaxBytes, KeepBytes)
}

// AppendEnd marshals and appends an end line to path under the advisory store
// lock sitting beside it.
func AppendEnd(path string, line *EndLine, now time.Time) error {
	raw, err := marshalLine(line)
	if err != nil {
		return err
	}
	return appendLineWithLimits(path, line.Repo, raw, now, storelock.DefaultWait, MaxBytes, KeepBytes)
}

type opError struct {
	err error
	op  string
}

func (e opError) Error() string { return e.op + ": " + e.err.Error() }

func (e opError) Unwrap() error { return e.err }

func wrapErr(op string, err error) error { return opError{err: err, op: op} }

var errSymlinkJournal = errors.New("refusing symlinked journal path")

func marshalLine(v any) ([]byte, error) {
	raw, err := jq.Marshal(v)
	if err != nil {
		return nil, wrapErr("encode journal line", err)
	}
	return append(raw, '\n'), nil
}

// appendLineWithLimits appends one newline-terminated JSON line under
// [storelock.Acquire], creating parent state directories, refusing a symlinked
// journal path, and truncating whole lines atomically when the file exceeds
// maxBytes.
func appendLineWithLimits(path, repo string, raw []byte, now time.Time, wait time.Duration, maxBytes, keepBytes int64) error {
	dir, _ := filepath.Split(path) // as written: filepath.Dir would clean it
	if err := journalDir(dir); err != nil {
		return wrapErr("create journal dir for "+path, err)
	}
	if err := refuseSymlink(path); err != nil {
		return err
	}
	unlock, err := storelock.Acquire(path, wait)
	if err != nil {
		return wrapErr("acquire lock for "+path, err)
	}
	defer unlock()
	if err := refuseSymlink(path); err != nil {
		return err
	}
	size, err := appendRawLocked(path, raw)
	if err != nil {
		return err
	}
	if maxBytes > 0 && size > maxBytes {
		return truncateLocked(path, repo, now, keepBytes)
	}
	return nil
}

// journalOwnDirs counts the directories of a journal path verdict creates
// under the user's state directory: `verdict`, `journal`, and the
// repository's key. None of them may be a link.
const journalOwnDirs = 3

func journalDir(dir string) error {
	if err := storepath.CheckTail(dir, journalOwnDirs); err != nil {
		return err //nolint:wrapcheck // the store rule's own sentence; the caller names the journal
	}
	return storepath.MkdirAll(dir, journalDirMode) //nolint:wrapcheck // the caller names the journal
}

func refuseSymlink(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return wrapErr("stat "+path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return wrapErr(path, errSymlinkJournal)
	}
	return nil
}

func appendRawLocked(path string, raw []byte) (int64, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, journalFileMode)
	if err != nil {
		return 0, wrapErr("open "+path, err)
	}
	if err := terminateTornTail(f); err != nil {
		_ = f.Close()
		return 0, wrapErr("repair torn tail of "+path, err)
	}
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		return 0, wrapErr("write "+path, err)
	}
	info, statErr := f.Stat()
	closeErr := f.Close()
	if statErr != nil {
		return 0, wrapErr("stat "+path, statErr)
	}
	if closeErr != nil {
		return 0, wrapErr("close "+path, closeErr)
	}
	return info.Size(), nil
}

// terminateTornTail writes a newline when the file is non-empty and its last
// byte is not one. A process crash can leave a fragment without its terminator;
// without this, the next record would be appended onto that fragment and both
// lines would become unreadable instead of only the torn one.
func terminateTornTail(f *os.File) error {
	info, err := f.Stat()
	if err != nil {
		return wrapErr("stat for torn tail", err)
	}
	if info.Size() == 0 {
		return nil
	}
	var last [1]byte
	if _, err := f.ReadAt(last[:], info.Size()-1); err != nil {
		return wrapErr("read last journal byte", err)
	}
	if last[0] == '\n' {
		return nil
	}
	if _, err := f.Write([]byte{'\n'}); err != nil {
		return wrapErr("write torn tail terminator", err)
	}
	return nil
}

func truncateLocked(path, repo string, now time.Time, keepBytes int64) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return wrapErr("read "+path+" for truncation", err)
	}
	lines := splitWholeLines(raw)
	if len(lines) == 0 {
		return nil
	}
	splitIdx := keepSuffixIndex(lines, keepBytes)
	dropped := countDroppedLines(lines[:splitIdx])
	kept := lines[splitIdx:]
	at := now.UTC().Format(time.RFC3339Nano)
	notice := TruncatedLine{
		SchemaVersion: SchemaVersion,
		Phase:         PhaseTruncated,
		Repo:          repo,
		At:            at,
		KeptFrom:      firstLineTimestamp(kept[0], at),
		Dropped:       dropped,
	}
	header, err := marshalLine(&notice)
	if err != nil {
		return err
	}
	var out bytes.Buffer
	out.Write(header)
	for _, line := range kept {
		out.Write(line)
		out.WriteByte('\n')
	}
	if err := atomic.WriteFileMode(path, out.Bytes(), journalFileMode); err != nil {
		return wrapErr("rewrite truncated "+path, err)
	}
	return nil
}

func splitWholeLines(raw []byte) [][]byte {
	parts := bytes.Split(raw, []byte{'\n'})
	lines := make([][]byte, 0, len(parts))
	for _, part := range parts {
		if len(part) > 0 {
			lines = append(lines, part)
		}
	}
	return lines
}

// keepSuffixIndex returns the starting index of the longest trailing slice of
// whole lines whose total size (including newlines) fits within keepBytes.
// At least the final line is always kept.
func keepSuffixIndex(lines [][]byte, keepBytes int64) int {
	var total int64
	idx := len(lines)
	for i, line := range slices.Backward(lines) {
		lineBytes := int64(len(line)) + 1
		if idx < len(lines) && total+lineBytes > keepBytes {
			break
		}
		total += lineBytes
		idx = i
	}
	return idx
}

func countDroppedLines(droppedLines [][]byte) int {
	dropped := 0
	for _, line := range droppedLines {
		var probe struct {
			Phase   string `json:"phase"`
			Dropped int    `json:"dropped"`
		}
		if err := json.Unmarshal(line, &probe); err == nil && probe.Phase == PhaseTruncated && probe.Dropped > 0 {
			dropped += probe.Dropped
			continue
		}
		dropped++
	}
	return dropped
}

func firstLineTimestamp(line []byte, fallback string) string {
	var probe struct {
		StartedAt string `json:"started_at"`
		EndedAt   string `json:"ended_at"`
		At        string `json:"at"`
	}
	if err := json.Unmarshal(line, &probe); err != nil {
		return fallback
	}
	// `step` is the invocation-unique pairing key, not a timestamp, so it never
	// answers kept_from.
	for _, ts := range []string{probe.StartedAt, probe.EndedAt, probe.At} {
		if ts != "" {
			return ts
		}
	}
	return fallback
}
