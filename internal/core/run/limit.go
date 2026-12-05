package run

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	verifycore "github.com/stainless-code/verdict/internal/core/verify"
)

// agentUsageLimited reads only the bounded diagnostic tail after a non-zero
// exit. Review prose and tool output can quote an HTTP status on stdout.
func agentUsageLimited(agent string, structured bool, res *core.Result) bool {
	stderr := res.StderrTail
	if stderr == "" {
		stderr = tailOf(res.Stderr, tailCap)
	}
	for line := range strings.SplitSeq(verifycore.SanitizeTail(stderr, nil), "\n") {
		if limitDiagnostic(agent, strings.TrimSuffix(line, "\r")) {
			return true
		}
	}
	if structured {
		return structuredLimit(agent, res.Stdout)
	}
	return agent == nameClaude && claudePrintLimit(res)
}

func claudePrintLimit(res *core.Result) bool {
	// Claude's text print result can carry the subscription error on stdout.
	// Require the entire result to be this one diagnostic line.
	if res.StdoutTruncated || len(res.Stdout) > tailCap {
		return false
	}
	line := strings.TrimSpace(verifycore.SanitizeTail(res.Stdout, nil))
	return !strings.ContainsRune(line, '\n') && claudeLimit(line)
}

func limitDiagnostic(agent, line string) bool {
	switch agent {
	case nameClaude:
		// Claude Code #24687 and the Claude API's 429 rate_limit_error.
		return claudeLimit(line)
	case nameCodex:
		message, ok := strings.CutPrefix(line, "ERROR: ")
		return ok && codexLimit(message)
	case nameOpenCode:
		message, ok := strings.CutPrefix(line, "Error: ")
		return ok && opencodeLimit(message)
	case "pi":
		// Pi's openai-codex-responses.ts builds the error printed by print-mode.ts.
		return strings.HasPrefix(line, "You have hit your ChatGPT usage limit.") ||
			strings.HasPrefix(line, "You have hit your ChatGPT usage limit (")
	case "gemini":
		return geminiLimit(line)
	case "agy":
		return agyLimit(line)
	}
	return false
}

func claudeLimit(line string) bool {
	if message, ok := strings.CutPrefix(line, "You've hit your "); ok {
		return strings.HasPrefix(strings.TrimPrefix(message, "session "), "limit · resets ")
	}
	return line == "API Error: 429" || strings.HasPrefix(line, "API Error: 429 ")
}

func codexLimit(message string) bool {
	// codex-rs/protocol/src/error.rs supplies the CLI's error text.
	message = strings.ReplaceAll(message, "’", "'")
	return strings.HasPrefix(message, "You've hit your usage limit.") ||
		strings.HasPrefix(message, "You've hit your usage limit for ") ||
		strings.HasPrefix(message, "unexpected status 429 Too Many Requests:") ||
		strings.HasPrefix(message, "rate limit exceeded: ") ||
		message == "Quota exceeded. Check your plan and billing details."
}

func opencodeLimit(message string) bool {
	// OpenCode v1.17.13 session/retry.ts and #40014.
	message = strings.ToLower(message)
	return message == "too many requests" || message == "rate limited" ||
		message == "429 too many requests" || strings.HasPrefix(message, "429 too many requests:")
}

func structuredLimit(agent, output string) bool {
	if len(output) > tailCap {
		// The first line may have lost its event header at the cut.
		_, output, _ = strings.Cut(tailOf(output, tailCap), "\n")
	}
	for line := range strings.SplitSeq(output, "\n") {
		if structuredLimitEvent(agent, line) {
			return true
		}
	}
	return false
}

func structuredLimitEvent(agent, line string) bool {
	// Only the CLI's error events carry these fields. Assistant text and tool
	// results are nested inside other event types, even when they quote JSON.
	var event struct {
		Type    string `json:"type"`
		Message string `json:"message"`
		Result  string `json:"result"`
		Error   struct {
			Message string `json:"message"`
			Data    struct {
				Message string `json:"message"`
			} `json:"data"`
		} `json:"error"`
		IsError bool `json:"is_error"`
	}
	if json.Unmarshal([]byte(line), &event) != nil {
		return false
	}
	switch agent {
	case nameClaude:
		return event.Type == "result" && event.IsError && claudeLimit(event.Result)
	case nameCodex:
		switch event.Type {
		case "error":
			return codexLimit(event.Message)
		case "turn.failed":
			return codexLimit(event.Error.Message)
		}
	case nameOpenCode:
		return event.Type == "error" && (opencodeLimit(event.Error.Message) || opencodeLimit(event.Error.Data.Message))
	}
	return false
}

func geminiLimit(line string) bool {
	// Gemini CLI renders the quota error's status in headless mode and its
	// class name in debug mode (cli/index.ts and utils/formatError.ts).
	if strings.HasPrefix(line, "TerminalQuotaError: ") {
		return true
	}
	message, ok := strings.CutPrefix(line, "An unexpected critical error occurred: ")
	return ok && (strings.HasSuffix(message, " (Status: 429)") ||
		strings.HasPrefix(message, "You have exhausted your daily quota on this model.") ||
		strings.HasPrefix(message, "You have exhausted your capacity on this model."))
}

func agyLimit(line string) bool {
	// Antigravity CLI #1018 records the headless diagnostic envelope.
	body, ok := strings.CutPrefix(line, "AGY_ERROR: ")
	if !ok {
		return false
	}
	var diagnostic struct {
		Status string `json:"status"`
		Code   int    `json:"error_code"`
	}
	return json.Unmarshal([]byte(body), &diagnostic) == nil &&
		diagnostic.Status == "RESOURCE_EXHAUSTED" && diagnostic.Code == http.StatusTooManyRequests
}
