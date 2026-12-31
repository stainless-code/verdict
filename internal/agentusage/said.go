package agentusage

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/agentcatalog"
)

const (
	codexTurnFailed = "turn.failed"
	errorEvent      = "error"
	maxPlainBytes   = 64 << 10
)

// Spoke reports whether the process wrote anything in its machine format, whole
// or cut short. A program that refused its options never gets that far.
func (t *Tap) Spoke() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.flush()
	return t.spoke
}

// Said is what the agent's stdout tells a person: the lines that are no JSON,
// the agent's own text, and the failure its stream names. A record that is cut
// short or not in the documented shape is left out: its escapes would hide a
// secret from redaction.
func Said(t *Tap) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.flush()
	parts := slices.Concat(t.plain, []string{t.text()}, failures(t.format, t.lines), []string{t.detail})
	var out []string
	for _, part := range parts {
		if part = strings.TrimRight(part, "\n"); part != "" && !slices.Contains(out, part) {
			out = append(out, part)
		}
	}
	return strings.Join(out, "\n")
}

func (t *Tap) text() (text string) {
	switch t.format {
	case agentcatalog.UsageClaudeJSON:
		if len(t.lines) > 0 {
			text, _ = claudeText(t.lines[len(t.lines)-1])
		}
	case agentcatalog.UsageCodexJSONL:
		text, _ = codexText(t.lines)
	case agentcatalog.UsageOpenCodeJSONL:
		text, _ = openCodeText(t.lines)
	case agentcatalog.UsagePiJSON:
		text, _ = piText(t.lines)
	}
	return text
}

// keepPlain holds the last lines that are no JSON, whole ones only, so that a
// secret is never cut where a pattern would no longer know it.
func (t *Tap) keepPlain(line []byte) {
	t.plain = append(t.plain, string(line))
	t.plainBytes += len(line)
	for len(t.plain) > 1 && t.plainBytes > maxPlainBytes {
		t.plainBytes -= len(t.plain[0])
		t.plain = t.plain[1:]
	}
}

// isRecord is true of a line in a machine format, whole or cut short.
func isRecord(line []byte) bool {
	return line[0] == '{' || bytes.HasPrefix(line, []byte("[{")) || line[0] == '[' && json.Valid(line)
}

func failures(format string, lines [][]byte) []string {
	var out []string
	for _, obj := range objects(lines) {
		switch format {
		case agentcatalog.UsageClaudeJSON:
			out = append(out, claudeErrors(obj)...)
		case agentcatalog.UsageCodexJSONL, agentcatalog.UsageOpenCodeJSONL:
			out = append(out, eventError(obj))
		}
	}
	return out
}

func claudeErrors(obj map[string]json.RawMessage) []string {
	var errs []string
	if json.Unmarshal(obj["errors"], &errs) != nil {
		return nil
	}
	return errs
}

// eventError reads the message of codex's error and turn.failed events, and of
// opencode's error event.
func eventError(obj map[string]json.RawMessage) string {
	kind, _ := str(obj, "type")
	if kind != errorEvent && kind != codexTurnFailed {
		return ""
	}
	if message, ok := str(obj, piFieldMessage); ok {
		return message
	}
	inner, _ := child(obj, errorEvent)
	if message, ok := str(inner, piFieldMessage); ok {
		return message
	}
	data, _ := child(inner, "data")
	message, _ := str(data, piFieldMessage)
	return message
}

func isEventError(line []byte) bool {
	if !bytes.Contains(line, []byte(`"`+errorEvent+`"`)) && !bytes.Contains(line, []byte(codexTurnFailed)) {
		return false
	}
	obj, ok := object(line)
	return ok && eventError(obj) != ""
}
