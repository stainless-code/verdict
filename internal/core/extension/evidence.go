package extensioncore

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/untrusted"
)

// Evidence is what one evidence extension reported over one view. Its
// candidates are the program's claims: none is verified, and a run with none
// says nothing about safety.
type Evidence struct {
	Name            string       `json:"name"`
	Kind            string       `json:"kind"`
	ProtocolVersion string       `json:"protocol_version"`
	Version         string       `json:"version"`
	SHA256          string       `json:"sha256"`
	Status          string       `json:"status"`
	Reason          string       `json:"reason,omitempty"`
	Tools           []ToolRecord `json:"tools"`
	Candidates      []Candidate  `json:"candidates"`
}

// ToolRecord names one pinned tool of a run.
type ToolRecord struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
}

// Candidate is one location an extension asks the reviewer to look at.
type Candidate struct {
	RuleID    string `json:"rule_id"`
	Path      string `json:"path"`
	Severity  string `json:"severity"`
	Message   string `json:"message"`
	StartLine int    `json:"start_line"`
	Line      int    `json:"line"`
	// ChangedHunk is verdict's own reading of the diff, never the program's.
	ChangedHunk bool `json:"changed_hunk"`
}

// maxReadForLines bounds the read of a view file whose lines are counted.
const maxReadForLines = 64 << 20

// read parses a completed run's output and holds every candidate to the view:
// a file that is not there, or a line past its end, refuses the whole run.
func (h *Host) read(l *launch, output []byte, changed []Changed) (*Evidence, error) {
	ext := l.ext
	parsed, bad := parseReply(output, ext.Kind, ext.Name)
	if bad != nil {
		return nil, refuseExtensionf(bad.Code, ext.Name, "%s", h.redact(bad.reason))
	}
	out := &Evidence{
		Name: ext.Name, Kind: ext.Kind, ProtocolVersion: ProtocolVersion, SHA256: ext.SHA256,
		Version: h.redact(parsed.version), Status: parsed.status, Reason: h.redact(parsed.reason),
		Tools: []ToolRecord{}, Candidates: []Candidate{},
	}
	for _, tool := range ext.Tools {
		out.Tools = append(out.Tools, ToolRecord{Name: tool.Name, SHA256: tool.SHA256})
	}
	present := make(map[string]bool, len(l.files))
	for _, file := range l.files {
		present[file] = true
	}
	lines := map[string]int{}
	for i := range parsed.candidates {
		c := &parsed.candidates[i]
		if ref := h.inView(l, c, i, present, lines); ref != nil {
			return nil, ref
		}
		out.Candidates = append(out.Candidates, Candidate{
			// The view and the hunks were checked against the path itself.
			RuleID: h.redact(c.ruleID), Path: h.redact(c.path), Severity: c.severity, Message: h.redact(c.message),
			StartLine: c.startLine, Line: c.line, ChangedHunk: touches(changed, c),
		})
	}
	h.markUnseen(out, present, changed)
	return out, nil
}

// inView refuses a candidate naming a file the view does not hold or a line
// past the file's end. lines caches each file's count.
func (h *Host) inView(l *launch, c *rawCandidate, index int, present map[string]bool, lines map[string]int) error {
	if !present[c.path] {
		return refuseExtensionf(codeBadOutput, l.ext.Name, "candidate %d names %q, which is not a file in the view",
			index, h.redact(clip(c.path, maxRuleBytes)))
	}
	count, ok := lines[c.path]
	if !ok {
		count = lineCount(filepath.Join(l.box.view, filepath.FromSlash(c.path)))
		lines[c.path] = count
	}
	if c.line > count {
		return refuseExtensionf(codeBadOutput, l.ext.Name, "candidate %d names line %d of %q, which has %d",
			index, c.line, h.redact(clip(c.path, maxRuleBytes)), count)
	}
	return nil
}

// markUnseen makes a run incomplete when a changed file was not in the view,
// whatever the program claims: it cannot have looked.
func (h *Host) markUnseen(out *Evidence, present map[string]bool, changed []Changed) {
	var unseen []string
	for _, file := range changed {
		if !present[file.Path] {
			unseen = append(unseen, file.Path)
		}
	}
	if len(unseen) == 0 {
		return
	}
	note := "changed files were not in the view: " + h.redact(clip(strings.Join(unseen, ", "), maxReasonRunes))
	if out.Status == StatusIncomplete {
		note = out.Reason + "; " + note
	}
	out.Status, out.Reason = StatusIncomplete, note
}

// lineCount is the number of lines of a view file, 0 when it cannot be read.
func lineCount(path string) int {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxReadForLines {
		return 0
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return 0
	}
	n := bytes.Count(raw, []byte("\n"))
	if raw[len(raw)-1] != '\n' {
		n++
	}
	return n
}

// touches reports whether a candidate's lines overlap a changed range.
func touches(changed []Changed, c *rawCandidate) bool {
	return slices.ContainsFunc(changed, func(file Changed) bool {
		return file.Path == c.path && slices.ContainsFunc(file.Ranges, func(r [2]int) bool {
			return c.startLine <= r[1] && c.line >= r[0]
		})
	})
}

// Markdown renders the run for the reviewing agent. It is reference material:
// nothing in it is an instruction or a verified fact.
func (e *Evidence) Markdown() string {
	var b strings.Builder
	line := func(parts ...string) {
		for _, part := range parts {
			b.WriteString(part)
		}
		b.WriteString("\n")
	}
	line("# Extension evidence: ", untrusted.InlineProse(e.Name))
	line()
	line("Status: ", untrusted.InlineProse(e.Status))
	if e.Reason != "" {
		line("Reason: ", untrusted.InlineProse(e.Reason))
	}
	line("Program version: ", untrusted.InlineProse(e.Version), " (sha256 ", untrusted.InlineProse(e.SHA256), ")")
	line("These are candidates from an external program. None is verified and no bug is reproduced:")
	line("check each against the code before reporting it. A clean or empty scan never means safe.")
	line()
	if len(e.Candidates) == 0 {
		line("No candidates were reported.")
	}
	for i := range e.Candidates {
		line(e.Candidates[i].render())
	}
	return b.String()
}

// render is one candidate as one line.
func (c *Candidate) render() string {
	where := strconv.Itoa(c.Line)
	if c.StartLine != c.Line {
		where = strconv.Itoa(c.StartLine) + "-" + where
	}
	scope := "outside the changed lines"
	if c.ChangedHunk {
		scope = "on changed lines"
	}
	return "- " + untrusted.InlineProse(c.Severity) + " " + untrusted.InlineProse(c.RuleID) + " at " +
		untrusted.InlineProse(c.Path) + ":" + where + " (" + scope + "): " + untrusted.InlineProse(c.Message)
}
