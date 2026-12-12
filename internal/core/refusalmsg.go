package core

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Msgf builds a refusal message. The format keeps its line breaks; every
// argument's formatted text is folded by [FoldLine]. A [Trusted] argument
// passes through unfolded. The %w verb and a `*` width or precision do not
// work.
func Msgf(format string, args ...any) string {
	for i, arg := range args {
		if _, trusted := arg.(Trusted); !trusted {
			args[i] = lineArg{arg}
		}
	}
	return fmt.Sprintf(format, args...)
}

// Trusted marks a [Msgf] argument that verdict composed itself and that may
// span lines.
type Trusted string

type lineArg struct{ v any }

// Format implements [fmt.Formatter].
func (a lineArg) Format(f fmt.State, verb rune) {
	fmt.Fprint(f, FoldLine(fmt.Sprintf(fmt.FormatString(f, verb), a.v)))
}

// FoldLine replaces every line break ([IsLineBreak]) and every bidirectional
// formatting control ([IsBidiControl]) with a space. A tab stays. Bytes that
// are not valid UTF-8 pass through unchanged.
func FoldLine(s string) string {
	i := firstLineFold(s)
	if i < 0 {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s))
	sb.WriteString(s[:i])
	for i < len(s) {
		r, size := utf8.DecodeRuneInString(s[i:])
		if foldsInLine(r) {
			sb.WriteByte(' ')
		} else {
			sb.WriteString(s[i : i+size])
		}
		i += size
	}
	return sb.String()
}

func firstLineFold(s string) int {
	for i, r := range s {
		if foldsInLine(r) {
			return i
		}
	}
	return -1
}

func foldsInLine(r rune) bool {
	return r != '\t' && (IsLineBreak(r) || IsBidiControl(r))
}

// IsBidiControl reports whether r is a bidirectional formatting control.
func IsBidiControl(r rune) bool {
	if r >= bidiEmbedFirst && r <= bidiEmbedLast {
		return true
	}
	if r >= bidiIsolateFirst && r <= bidiIsolateLast {
		return true
	}
	return r == bidiLRM || r == bidiRLM || r == bidiALM
}

const (
	bidiEmbedFirst   = 0x202a
	bidiEmbedLast    = 0x202e
	bidiIsolateFirst = 0x2066
	bidiIsolateLast  = 0x2069
	bidiLRM          = 0x200e
	bidiRLM          = 0x200f
	bidiALM          = 0x061c
)
