package core

import "unicode"

// IsLineBreak reports whether r ends a rendered line, including U+2028 and
// U+2029.
func IsLineBreak(r rune) bool {
	return unicode.IsControl(r) || r == '\u2028' || r == '\u2029'
}
