package lsp

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

const (
	sideRight       = "RIGHT"
	sideLeft        = "LEFT"
	anchorExact     = "exact"
	anchorHunk      = "hunk"
	anchorUnmapped  = "unmapped"
	kindAdd         = "add"
	kindDel         = "del"
	kindContext     = "context"
	suggestionFence = "```"
)

type record struct {
	Verification struct {
		Quote string `json:"quote"`
	} `json:"verification"`
	Suggestion *string `json:"suggestion"`
	Sig        string  `json:"sig"`
	Status     string  `json:"status"`
	Path       string  `json:"path"`
	Side       string  `json:"side"`
	Body       string  `json:"body"`
	Severity   string  `json:"severity"`
	Rigor      string  `json:"rigor"`
	Lens       string  `json:"lens"`
	Category   string  `json:"category"`
	Locator    string  `json:"locator"`
	Line       int     `json:"line"`
	StartLine  int     `json:"start_line"`
	Rank       int     `json:"rank"`
}

type diffFile struct {
	newSide   map[int]string
	Path      string     `json:"path"`
	Hunks     []diffHunk `json:"hunks"`
	IsBinary  bool       `json:"is_binary"`
	IsDeleted bool       `json:"is_deleted"`
}

func (f *diffFile) indexNewSide() {
	f.newSide = map[int]string{}
	for i := range f.Hunks {
		for _, l := range f.Hunks[i].Lines {
			if l.NewNo > 0 {
				f.newSide[l.NewNo] = l.Text
			}
		}
	}
}

type diffHunk struct {
	Lines    []diffLine `json:"lines"`
	NewStart int        `json:"new_start"`
	NewCount int        `json:"new_count"`
}

type diffLine struct {
	Kind  string `json:"kind"`
	Text  string `json:"text"`
	OldNo int    `json:"old_no"`
	NewNo int    `json:"new_no"`
}

type finding struct {
	path          string
	side          string
	anchor        string
	hunkSHA256    string
	rec           record
	start         int
	line          int
	suggestion    bool
	truncated     bool
	afterDeletion bool
}

func joinFinding(rec *record, files map[string]diffFile) (finding, bool) {
	if rec.Path == "" || rec.Line <= 0 || confineRel(rec.Path) != nil {
		return finding{}, false
	}
	f := finding{
		rec: *rec, path: rec.Path, side: sideOf(rec.Side), anchor: anchorUnmapped,
		start: spanStart(rec), line: rec.Line,
	}
	if file, ok := files[rec.Path]; ok && !file.IsBinary && !file.IsDeleted {
		if f.side == sideRight {
			anchorRight(&f, &file)
		} else {
			anchorLeft(&f, &file)
		}
	}
	f.suggestion = suggestionEligible(&f)
	return f, true
}

func sideOf(side string) string {
	if strings.EqualFold(side, sideLeft) {
		return sideLeft
	}
	return sideRight
}

func spanStart(rec *record) int {
	if rec.StartLine > 0 && rec.StartLine <= rec.Line {
		return rec.StartLine
	}
	return rec.Line
}

func anchorRight(f *finding, file *diffFile) {
	if hash, ok := newSideHash(file, f.start, f.line); ok {
		f.anchor = anchorExact
		f.hunkSHA256 = hash
	}
}

func anchorLeft(f *finding, file *diffFile) {
	for i := range file.Hunks {
		h := &file.Hunks[i]
		if !deletes(h, f.line) {
			continue
		}
		start, end := hunkSpan(h)
		f.start, f.line, f.anchor = start, end, anchorHunk
		f.afterDeletion = h.NewCount == 0
		if hash, ok := newSideHash(file, start, end); ok {
			f.hunkSHA256 = hash
		}
		return
	}
}

// hunkSpan is the NEW-side line span a LEFT finding in h anchors to. A
// pure-deletion hunk (`+N,0`) has no NEW side, and git's N there is the line
// before the deletion, so the anchor is line N+1: the line now standing
// where the deleted code was (line 1 for a deletion at the top of a file,
// `+0,0`). A diff without context cannot say whether N was the file's last
// line; the file's own text can, so a diagnostic with the document in hand
// moves an anchor past the end back onto the last line (see diagnostic).
func hunkSpan(h *diffHunk) (int, int) {
	if h.NewCount == 0 {
		return h.NewStart + 1, h.NewStart + 1
	}
	start := max(h.NewStart, 1)
	return start, max(h.NewStart+h.NewCount-1, start)
}

func deletes(h *diffHunk, oldNo int) bool {
	for _, l := range h.Lines {
		if l.Kind == kindDel && l.OldNo == oldNo {
			return true
		}
	}
	return false
}

func newSideHash(file *diffFile, start, end int) (string, bool) {
	texts := make([]string, 0, end-start+1)
	for n := start; n <= end; n++ {
		text, ok := newSideLine(file, n)
		if !ok {
			return "", false
		}
		texts = append(texts, text)
	}
	return textHash(texts), true
}

func newSideLine(file *diffFile, n int) (string, bool) {
	text, ok := file.newSide[n]
	return text, ok
}

func textHash(lines []string) string {
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:])
}

func suggestionEligible(f *finding) bool {
	s := f.rec.Suggestion
	return s != nil && *s != "" && !strings.Contains(*s, suggestionFence) &&
		f.side == sideRight && f.anchor == anchorExact && f.hunkSHA256 != ""
}
