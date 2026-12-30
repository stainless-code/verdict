package untrusted

import (
	"bytes"
	"io"
	"slices"
	"sync"
	"unicode/utf8"

	"github.com/stainless-code/verdict/internal/core"
)

const (
	c1Lead          = 0xc2
	arabicLead      = 0xd8
	punctuationLead = 0xe2
)

func folds(r rune) bool {
	return core.IsLineBreak(r) || core.IsBidiControl(r)
}

// Inert folds every rune [folds] names to a space, except the newline and
// tab a message lays itself out with: an ESC, BEL, CR, C1, or bidi byte a
// stranger put in a path or a spec item cannot start a terminal sequence or
// reorder a line. It is Flatten's rule for a stream a person reads, where a
// tab still separates columns.
func Inert(s string) string {
	out, changed := fold([]byte(s))
	if !changed {
		return s
	}
	return string(out)
}

// InertWriter applies Inert to every write before it reaches w, so a
// diagnostic stream stays plain text whoever writes to it: a warning, a gate
// check line quoting a spec item, a split candidate naming a diff path, or a
// line a future caller adds. It also breaks a CI runner's command in the
// middle of a line; see [InertWriter.breakCommands].
type InertWriter struct {
	w           io.Writer
	passThrough func() bool
	tail        []byte
	last        []byte
	keepCode    bool
	mu          sync.Mutex
}

// NewInertWriter wraps w. Wrapping an InertWriter returns it unchanged.
func NewInertWriter(w io.Writer) *InertWriter {
	if iw, ok := w.(*InertWriter); ok {
		return iw
	}
	return &InertWriter{w: w}
}

// NewInertWriterUnless wraps w like [NewInertWriter] but consults machine on
// every write and folds nothing while it reports true. The runner's stdout
// uses it: the same stream carries human text, which must be inert, and one
// JSON envelope under --json, which must keep every value. Only the bracket of
// a runner's command is written as its JSON escape there. Asking at write time
// keeps the answer right however late the output mode settles.
func NewInertWriterUnless(w io.Writer, machine func() bool) *InertWriter {
	return &InertWriter{w: w, passThrough: machine}
}

// Write folds p and writes it, reporting len(p) on success, whatever the fold
// and the break made of it: the caller wrote p. A rune
// whose first bytes end p waits in the writer until the next write (or
// [InertWriter.Flush]) completes it, because U+202E cut in two would pass
// both halves unfolded.
func (iw *InertWriter) Write(p []byte) (int, error) {
	iw.mu.Lock()
	defer iw.mu.Unlock()
	data := p
	if len(iw.tail) > 0 {
		data = slices.Concat(iw.tail, p)
		iw.tail = nil
	}
	if iw.passThrough != nil && iw.passThrough() {
		return iw.send(iw.breakCommands(data, jsonBracket), len(p))
	}
	if cut := incompleteTail(data); cut < len(data) {
		iw.tail = bytes.Clone(data[cut:])
		data = data[:cut]
	}
	out, _ := fold(data)
	if !iw.keepCode {
		out = iw.breakCommands(out, spacedBracket)
	}
	return iw.send(out, len(p))
}

// KeepCode leaves `##[` as it is in text a person or an agent copies code from:
// `${x##[0-9]}` is plain bash. Machine output is still escaped.
func (iw *InertWriter) KeepCode() { iw.keepCode = true }

// opensCommand reports whether a bracket after before opens a command.
func opensCommand(before []byte) bool {
	return bytes.HasSuffix(before, []byte(azureCommand[:2])) ||
		len(before) >= len(azureCommand) && bytes.EqualFold(before[len(before)-len(azureCommand):], []byte(azureCommand))
}

// breakCommands puts with in the place of the bracket of `##[` and `##vso[`.
// GitHub's runner and Azure Pipelines take those for a command anywhere in a
// line, so quoted text could set a variable or hide words of the log. The start
// of one may have come with an earlier write.
func (iw *InertWriter) breakCommands(p []byte, with string) []byte {
	seen := slices.Concat(iw.last, p)
	out := make([]byte, 0, len(p))
	for i := len(iw.last); i < len(seen); i++ {
		if seen[i] == '[' && opensCommand(seen[:i]) {
			out = append(out, with...)
			continue
		}
		out = append(out, seen[i])
	}
	iw.last = seen[max(0, len(seen)-len(azureCommand)):]
	return out
}

const (
	azureCommand  = "##vso"
	spacedBracket = " ["
	jsonBracket   = `\u005b`
)

// BreakCommands is what the writer does to `##[` and `##vso[`, for a line that
// goes around it.
func BreakCommands(s string) string {
	return string((&InertWriter{}).breakCommands([]byte(s), spacedBracket))
}

func (iw *InertWriter) send(out []byte, n int) (int, error) {
	if len(out) == 0 {
		return n, nil
	}
	if _, err := iw.w.Write(out); err != nil {
		return 0, err //nolint:wrapcheck // a pass-through writer reports the destination's error as is
	}
	return n, nil
}

// Flush writes the bytes a cut-short rune left waiting. They are an
// incomplete UTF-8 sequence, so no fold applies; call it when the stream ends.
func (iw *InertWriter) Flush() error {
	iw.mu.Lock()
	defer iw.mu.Unlock()
	tail := iw.tail
	iw.tail = nil
	if len(tail) == 0 {
		return nil
	}
	_, err := iw.w.Write(tail)
	return err //nolint:wrapcheck // a pass-through writer reports the destination's error as is
}

func incompleteTail(p []byte) int {
	i := lastRuneStart(p)
	if i < len(p) && heldLead(p[i]) && !utf8.FullRune(p[i:]) {
		return i
	}
	return len(p)
}

func lastRuneStart(p []byte) int {
	for back := 1; back < utf8.UTFMax && back <= len(p); back++ {
		if i := len(p) - back; utf8.RuneStart(p[i]) {
			return i
		}
	}
	return len(p)
}

func heldLead(b byte) bool {
	return b == c1Lead || b == arabicLead || b == punctuationLead
}

// Raw is the writer under an InertWriter, for bytes verdict composed itself
// (its own color codes) or a trusted child streams (the operator's package
// manager during upgrade). Any other writer is returned as is.
func Raw(w io.Writer) io.Writer {
	if iw, ok := w.(*InertWriter); ok {
		return iw.w
	}
	return w
}

func fold(p []byte) ([]byte, bool) {
	i := firstControl(p)
	if i < 0 {
		return p, false
	}
	out := append(make([]byte, 0, len(p)), p[:i]...)
	for i < len(p) {
		if width := controlWidth(p, i); width > 0 {
			out = append(out, ' ')
			i += width
			continue
		}
		out = append(out, p[i])
		i++
	}
	return out, true
}

func firstControl(p []byte) int {
	for i := range p {
		if controlWidth(p, i) > 0 {
			return i
		}
	}
	return -1
}

func controlWidth(p []byte, i int) int {
	if b := p[i]; b < utf8.RuneSelf {
		return asciiControlWidth(b)
	}
	return multiByteControlWidth(p[i:])
}

func asciiControlWidth(b byte) int {
	if b != '\n' && b != '\t' && folds(rune(b)) {
		return 1
	}
	return 0
}

func multiByteControlWidth(p []byte) int {
	r, size := utf8.DecodeRune(p)
	if r == utf8.RuneError || !folds(r) {
		return 0
	}
	return size
}
