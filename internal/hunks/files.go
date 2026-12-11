package hunks

import (
	"strconv"
	"strings"
)

// File is one `diff --git` section of a unified diff. One scan fills every
// derived value the report and fetch layers need, so each of them reads the
// diff once instead of rescanning it per file or per query. The slices and
// strings come first so the GC scans the fewest pointer bytes (govet
// fieldalignment), and consumers iterate the slice by index because the
// struct is larger than a register pair.
type File struct {
	Header       string
	OldPath      string
	Path         string
	PreviousPath string
	Hunks        []Hunk
	AddedLines   []string
	Size         int64
	Additions    int
	Deletions    int
	HunkCount    int
	HunkMarks    int
	StartLine    int
	EndLine      int
}

// Files scans diffText once into one File per `diff --git` header. Content
// stats, hunk markers, and added lines belong to the section that carries
// them; lines before the first header contribute nothing.
func Files(diffText string) []File {
	if diffText == "" {
		return nil
	}
	s := &fileScan{cur: -1}
	for ln := range strings.SplitSeq(strings.TrimSuffix(diffText, newline), newline) {
		s.visit(ln)
	}
	s.finish()
	return s.files
}

type fileScan struct {
	name   string
	files  []File
	lineNo int
	cur    int
}

func (s *fileScan) visit(ln string) {
	s.lineNo++
	if strings.HasPrefix(ln, diffGitPrefix) {
		s.open(ln)
		return
	}
	if s.cur < 0 {
		return
	}
	s.files[s.cur].Size += int64(len(ln)) + 1
	s.count(ln)
}

func (s *fileScan) open(ln string) {
	if s.cur >= 0 {
		s.files[s.cur].EndLine = s.lineNo - 1
	}
	oldPath, newPath := HeaderPaths(ln)
	s.files = append(s.files, File{
		Header:       ln,
		OldPath:      oldPath,
		Path:         newPath,
		PreviousPath: previousPath(oldPath, newPath),
		StartLine:    s.lineNo,
		Size:         int64(len(ln)) + 1,
	})
	s.cur = len(s.files) - 1
	s.name = newPath
}

func (s *fileScan) count(ln string) {
	f := &s.files[s.cur]
	switch {
	case strings.HasPrefix(ln, hunkHeader):
		f.HunkCount++
		f.HunkMarks++
		f.Hunks = append(f.Hunks, hunkRows(s.name, ln)...)
	case strings.HasPrefix(ln, "@@"):
		f.HunkMarks++
	case strings.HasPrefix(ln, renameFrom):
		f.PreviousPath = UnquotePath(strings.TrimPrefix(ln, renameFrom))
	case strings.HasPrefix(ln, renameTo):
		s.name = UnquotePath(strings.TrimPrefix(ln, renameTo))
	case addedContent(ln):
		f.Additions++
		f.AddedLines = append(f.AddedLines, ln[1:])
	case removedContent(ln):
		f.Deletions++
	}
}

func (s *fileScan) finish() {
	if s.cur >= 0 {
		s.files[s.cur].EndLine = s.lineNo
	}
}

// HeaderIndex renders the `grep -n "^diff --git"` toc line for the section.
func (f *File) HeaderIndex() string { return strconv.Itoa(f.StartLine) + ":" + f.Header }

func previousPath(oldPath, newPath string) string {
	if oldPath == "" || oldPath == newPath || oldPath == devNullPath {
		return ""
	}
	return oldPath
}

func addedContent(ln string) bool {
	return strings.HasPrefix(ln, "+") && !strings.HasPrefix(ln, "+++")
}

func removedContent(ln string) bool {
	return strings.HasPrefix(ln, "-") && !strings.HasPrefix(ln, "---")
}

const (
	diffGitPrefix = "diff --git "
	hunkHeader    = "@@ "
	renameTo      = "rename to "
	renameFrom    = "rename from "
	devNullPath   = "/dev/null"
	newline       = "\n"
)
