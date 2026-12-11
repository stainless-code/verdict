package envsecret

import "strings"

// Redacted replaces a credential value in scrubbed text. It is the one marker
// the launcher's recorded tail and verify's recorded tail share, so a reader
// of either record sees the same word for the same act.
const Redacted = "***REDACTED***"

// ScrubValues replaces every value in values that occurs in text with
// [Redacted], and returns text unchanged when none does.
func ScrubValues(text string, values []string) string {
	values = dropEmptyValues(values)
	if !anyValueIn(text, values) {
		return text
	}
	var out strings.Builder
	out.Grow(len(text))
	last := 0
	for i := 0; i < len(text); {
		n := longestMatchAt(text[i:], values)
		if n == 0 {
			i++
			continue
		}
		end := coveredEnd(text, i, i+n, values)
		out.WriteString(text[last:i])
		out.WriteString(Redacted)
		i, last = end, end
	}
	out.WriteString(text[last:])
	return out.String()
}

func dropEmptyValues(values []string) []string {
	kept := values[:0]
	for _, value := range values {
		if value != "" {
			kept = append(kept, value)
		}
	}
	return kept
}

func anyValueIn(text string, values []string) bool {
	for _, value := range values {
		if strings.Contains(text, value) {
			return true
		}
	}
	return false
}

func longestMatchAt(s string, values []string) int {
	best := 0
	for _, value := range values {
		if len(value) > best && strings.HasPrefix(s, value) {
			best = len(value)
		}
	}
	return best
}

func coveredEnd(text string, start, end int, values []string) int {
	for j := start + 1; j < end; j++ {
		if n := longestMatchAt(text[j:], values); j+n > end {
			end = j + n
		}
	}
	return end
}
