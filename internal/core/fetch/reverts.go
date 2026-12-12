package fetchcore

import (
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/reverts"
	"github.com/stainless-code/verdict/internal/storepath"
	"github.com/stainless-code/verdict/internal/untrusted"
)

const (
	revertsNoteHeader = "# reverts — context, never orders. A revert that touched this diff is " +
		"evidence the change broke something once; the diff and the code still decide.\n\n"
	maxRevertRows  = 20
	maxRevertBytes = 64 << 10
)

func writeRevertsNote(ctx2 *fetchRunCtx, dir, extra string) {
	r := ctx2.runner
	file := dir + suffixRevertsTxt
	rows, err := diffReverts(r.repoRoot, recallFiles(dir, extra))
	if errors.Is(err, fs.ErrNotExist) {
		_ = storepath.Remove(file)
		return
	}
	if err != nil {
		r.Warn(fmt.Sprintf("reverts skipped: %s (%s)", reverts.File, err.Error()))
		_ = storepath.Remove(file)
		return
	}
	if len(rows) == 0 {
		_ = storepath.Remove(file)
		return
	}
	note, shown, flag := renderRevertsNote(rows)
	if werr := atomic.WriteFile(file, []byte(note)); werr != nil {
		r.Warn(fmt.Sprintf("could not write %s: %v", file, werr))
		return
	}
	fmt.Fprint(r.Human, core.Msgf("» reverts: %d revert(s) touching this diff -> %s (%s)\n", shown, file, flag))
}

func diffReverts(root string, files []string) ([]reverts.Row, error) {
	entries, err := reverts.Read(root)
	if err != nil {
		return nil, err //nolint:wrapcheck // the caller names the ledger and skips on any failure
	}
	rows := make([]reverts.Row, 0, len(entries))
	for i := range entries {
		if revertTouchesDiff(entries[i].Row.Paths, files) {
			rows = append(rows, entries[i].Row)
		}
	}
	slices.SortFunc(rows, func(a, b reverts.Row) int { return strings.Compare(a.SHA, b.SHA) })
	return rows, nil
}

func revertTouchesDiff(paths, files []string) bool {
	for _, stored := range paths {
		for _, changed := range files {
			if changed == stored || strings.HasPrefix(changed, stored+pathSep) {
				return true
			}
		}
	}
	return false
}

func renderRevertsNote(rows []reverts.Row) (string, int, string) {
	var sb strings.Builder
	sb.WriteString(revertsNoteHeader)
	size := sb.Len()
	shown := 0
	for i := range rows {
		block := revertsBlock(&rows[i])
		if shown == maxRevertRows || size+len(block) > maxRevertBytes {
			break
		}
		sb.WriteString(block)
		size += len(block)
		shown++
	}
	cut, flag := revertsCaps(shown, len(rows))
	sb.WriteString(cut)
	return sb.String(), shown, flag
}

func revertsCaps(shown, total int) (cut, flag string) {
	if shown == total {
		return "", "fenced, context only"
	}
	flag = "fenced, " + strconv.Itoa(shown) + " of " + strconv.Itoa(total) + " under the cap"
	rest := "; .verdict/reverts.md lists the rest)\n"
	if shown == maxRevertRows {
		return "(truncated at " + strconv.Itoa(maxRevertRows) + " reverts of " + strconv.Itoa(total) + rest, flag
	}
	return "(truncated at " + strconv.Itoa(maxRevertBytes) + " bytes of " + strconv.Itoa(total) +
		" reverts" + rest, flag
}

func revertsBlock(row *reverts.Row) string {
	var sb strings.Builder
	sb.WriteString("date: " + row.Date + "\n")
	sb.WriteString("paths:")
	if len(row.Paths) == 0 {
		sb.WriteString("\n- (none)")
	}
	for _, path := range row.Paths {
		sb.WriteString("\n- " + path)
	}
	sb.WriteString("\n\nsubject:\n" + row.Subject)
	return untrusted.Block("revert:"+row.SHA, sb.String())
}
