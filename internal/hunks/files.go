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
	Also         []string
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

// Cut returns the diff without the sections that drop picks. The bytes that
// stay are the diff's own.
func Cut(diffText string, drop func(f *File, section string) bool) string {
	lines := strings.SplitAfter(diffText, newline)
	var kept strings.Builder
	cursor := 0
	files := Files(diffText)
	for i := range files {
		start, end := files[i].StartLine-1, min(files[i].EndLine, len(lines))
		kept.WriteString(strings.Join(lines[cursor:start], ""))
		if section := strings.Join(lines[start:end], ""); !drop(&files[i], section) {
			kept.WriteString(section)
		}
		cursor = end
	}
	kept.WriteString(strings.Join(lines[cursor:], ""))
	return kept.String()
}

type fileScan struct {
	files  []File
	names  nameScan
	lineNo int
	cur    int
}

// Names are what the section calls its file.
func (f *File) Names() []string {
	names := Names{Old: f.OldPath, New: f.Path, Also: f.Also}
	return names.All()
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
	s.files = append(s.files, File{Header: ln, StartLine: s.lineNo, Size: int64(len(ln)) + 1})
	s.cur = len(s.files) - 1
	s.names = nameScan{}
	s.name(ln)
}

// name reads a line above the section's first hunk.
func (s *fileScan) name(ln string) {
	f := &s.files[s.cur]
	if f.HunkMarks > 0 || !s.names.read(ln) {
		return
	}
	names := s.names.names()
	f.OldPath, f.Path, f.Also = names.Old, names.New, names.Also
	f.PreviousPath = previousPath(names.Old, names.New)
}

func (s *fileScan) count(ln string) {
	s.name(ln)
	f := &s.files[s.cur]
	switch {
	case strings.HasPrefix(ln, hunkHeader):
		f.HunkCount++
		f.HunkMarks++
		f.Hunks = append(f.Hunks, hunkRows(f.Path, ln)...)
	case strings.HasPrefix(ln, "@@"):
		f.HunkMarks++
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
	devNullPath   = "/dev/null"
	newline       = "\n"
)
