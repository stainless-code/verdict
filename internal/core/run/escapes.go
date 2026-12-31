package run

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
)

var escapeRun = regexp.MustCompile(`(?:\\(?:u[0-9a-fA-F]{4}|["\\/bfnrt]))+`)

const maxEscapeDepth = 4

// throughEscapes redacts text, and once more as it reads with its JSON escapes
// decoded: in a quoted string a token stands right behind a literal \n, and a
// password that holds a quote is written another way, so neither is known by
// its pattern. The decoded text is what is returned only when it hid something.
func throughEscapes(text string, redact func(string) string) string {
	clean := redact(text)
	for decoded, depth := clean, 0; depth < maxEscapeDepth; depth++ {
		next := escapeRun.ReplaceAllStringFunc(decoded, unescaped)
		if next == decoded {
			break
		}
		if decoded = redact(next); decoded != next {
			clean = decoded
		}
	}
	return clean
}

func unescaped(run string) string {
	var text string
	if json.Unmarshal([]byte(`"`+run+`"`), &text) != nil {
		return run
	}
	return text
}

// longestUnknown is more than a token or a header takes that redaction knows
// by its beginning only.
const longestUnknown = 4 << 10

// afterCut drops the start of a text that was cut anywhere: the rest of a
// secret the cut went through, which redaction would not know, and the rest of
// that line. Of a text that is one long line it keeps the end.
func afterCut(text string, secrets []string) string {
	rest := 0
	for _, secret := range secrets {
		for _, written := range append(jsonForms(secret), secret) {
			rest = max(rest, overlap(written, text))
		}
	}
	text = text[rest:]
	if _, lines, ok := strings.Cut(text, newline); ok {
		return lines
	}
	return text[min(len(text), longestUnknown):]
}

// overlap is the length of the longest end of secret that text begins with.
func overlap(secret, text string) int {
	for n := min(len(secret), len(text)); n > 0; n-- {
		if strings.HasPrefix(text, secret[len(secret)-n:]) {
			return n
		}
	}
	return 0
}

// jsonForms is how a JSON string can hold secret, with "<" and its like
// escaped or not.
func jsonForms(secret string) []string {
	var forms []string
	for _, html := range []bool{true, false} {
		var out bytes.Buffer
		enc := json.NewEncoder(&out)
		enc.SetEscapeHTML(html)
		if enc.Encode(secret) == nil {
			forms = append(forms, strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(out.String()), `"`), `"`))
		}
	}
	return forms
}
