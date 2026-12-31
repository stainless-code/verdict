package run

import (
	"encoding/json"
	"regexp"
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
