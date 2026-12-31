package run

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	verifycore "github.com/stainless-code/verdict/internal/core/verify"
)

func codexJSON(argv []string) bool {
	if end := slices.Index(argv, "--"); end >= 0 {
		argv = argv[:end]
	}
	return slices.Contains(argv, "--json")
}

func agentUsageLimited(agent string, structured bool, res *core.Result) bool {
	stderr := res.StderrTail
	if stderr == "" {
		stderr = tailOf(res.Stderr, tailCap)
	}
	if res.StderrTailCut {
		_, stderr, _ = strings.Cut(stderr, newline)
	}
	if limitDiagnostic(agent, finalDiagnostic(agent, verifycore.SanitizeTail(stderr, nil))) {
		return true
	}
	return structured && structuredLimit(agent, untrimmed(res)) || agent == nameClaude && claudePrintLimit(res)
}

func untrimmed(res *core.Result) string {
	if res.StdoutTruncated {
		return coreexec.TrimTailNotice(res.Stdout, coreexec.VerifyOutputCap)
	}
	return res.Stdout
}

func finalDiagnostic(agent, stderr string) string {
	var last string
	for line := range strings.SplitSeq(stderr, "\n") {
		line = strings.TrimRight(line, " \t\r")
		if line != "" && (agent != nameCodex || !codexErrorMetadata(line)) {
			last = line
		}
	}
	return last
}

func codexErrorMetadata(line string) bool {
	// Codex appends transport metadata after the error, even after retries.
	// https://github.com/openai/codex/issues/26050
	return strings.HasPrefix(line, "request id: ") || strings.HasPrefix(line, "url: ") || strings.HasPrefix(line, "cf-ray: ")
}

func claudePrintLimit(res *core.Result) bool {
	// Claude's text print result can carry the subscription error on stdout.
	if res.StdoutTruncated || len(res.Stdout) > tailCap {
		return false
	}
	line := strings.TrimSpace(verifycore.SanitizeTail(res.Stdout, nil))
	return !strings.ContainsRune(line, '\n') && claudeLimit(line)
}

func limitDiagnostic(agent, line string) bool {
	switch agent {
	case nameClaude:
		return claudeLimit(line)
	case nameCodex:
		// Codex exec labels its stderr errors in event_processor_with_human_output.rs.
		// https://github.com/openai/codex/tree/main/codex-rs/exec/src
		message, ok := strings.CutPrefix(line, "ERROR: ")
		return ok && codexLimit(message)
	case nameOpenCode:
		// OpenCode run renders UI.error on stderr with this prefix.
		// https://github.com/anomalyco/opencode/blob/v1.17.13/packages/opencode/src/cli/ui.ts
		message, ok := strings.CutPrefix(line, "Error: ")
		return ok && opencodeLimit(message)
	case "pi":
		// Pi formats the provider's limit as a plan-specific or unqualified message.
		// https://github.com/earendil-works/pi/blob/main/packages/ai/src/api/openai-codex-responses.ts#L1620-L1643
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
		name, _, _ := strings.Cut(message, " · ")
		return claudeLimitName(name)
	}
	// Claude Code 2.1.337 embeds the "API Error: <status>" prefix in the
	// executable. The API documents the rate_limit_error type for HTTP 429.
	// https://platform.claude.com/docs/en/api/errors
	// https://github.com/anthropics/claude-code/issues/66149
	return strings.HasPrefix(strings.TrimPrefix(line, "API "), "Error: 429 ") && strings.Contains(line, "rate_limit_error")
}

// claudeLimitName reports whether name is what Claude Code says was hit: a
// window ("weekly limit", "5-hour limit"), a model ("Opus limit") or a budget
// ("org's monthly spend limit", "team's shared budget"). It goes by the shape,
// since the names change with the plans. At most three words may stand in
// front, so a sentence that happens to end this way is none.
// https://code.claude.com/docs/en/errors
// https://github.com/anthropics/claude-code/issues/24687
func claudeLimitName(name string) bool {
	const mostBefore = 3
	words := strings.Split(name, " ")
	last := len(words) - 1
	if last > mostBefore || words[last] != "limit" && !strings.HasSuffix(name, " shared budget") {
		return false
	}
	return !slices.ContainsFunc(words, func(word string) bool {
		return word == "" || strings.ContainsAny(word, ",;:!?\"`()")
	})
}

func codexLimit(message string) bool {
	// Codex renders the usage, quota, upstream rate limit, and HTTP status here.
	// https://github.com/openai/codex/blob/main/codex-rs/protocol/src/error.rs
	// https://github.com/openai/codex/issues/26050
	message = strings.ReplaceAll(message, "’", "'")
	const retryLimit429 = "exceeded retry limit, last status: 429 Too Many Requests"
	return strings.HasPrefix(message, "You've hit your usage limit.") ||
		strings.HasPrefix(message, "You've hit your usage limit for ") ||
		strings.HasPrefix(message, "unexpected status 429 Too Many Requests:") ||
		message == retryLimit429 || strings.HasPrefix(message, retryLimit429+", request id: ") ||
		strings.HasPrefix(message, "rate limit exceeded: ") ||
		message == "Quota exceeded. Check your plan and billing details."
}

func opencodeLimit(message string) bool {
	// OpenCode normalizes provider errors to these messages before rendering.
	// https://github.com/anomalyco/opencode/blob/v1.17.13/packages/opencode/src/session/retry.ts
	// https://github.com/anomalyco/opencode/issues/40014
	message = strings.ToLower(message)
	return message == "too many requests" || message == "rate limited" || message == "429 too many requests"
}

func structuredLimit(agent, output string) bool {
	if cut := len(output) - tailCap; cut > 0 {
		startsLine := output[cut-1] == '\n'
		output = output[cut:]
		if !startsLine {
			_, output, _ = strings.Cut(output, "\n")
		}
	}
	var last string
	for line := range strings.SplitSeq(output, "\n") {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "{") {
			last = line
		}
	}
	return last != "" && structuredLimitEvent(agent, last)
}

func structuredLimitEvent(agent, line string) bool {
	// Only the CLI's error events carry these fields. Assistant text and tool
	// results are nested inside other event types, even when they quote JSON.
	// https://code.claude.com/docs/en/headless
	// https://github.com/openai/codex/blob/main/codex-rs/exec/src/exec_events.rs
	// https://github.com/anomalyco/opencode/blob/dev/packages/cli-rs/crates/cli/src/commands/run.rs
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
	// Gemini CLI reports quota exhaustion by error class or message and status.
	// https://github.com/google-gemini/gemini-cli/issues/23665
	// https://github.com/google-gemini/gemini-cli/blob/main/packages/core/src/utils/googleQuotaErrors.ts
	// https://github.com/google-gemini/gemini-cli/blob/main/packages/cli/src/utils/formatError.ts
	if strings.HasPrefix(line, "TerminalQuotaError: ") {
		return true
	}
	message, ok := strings.CutPrefix(line, "An unexpected critical error occurred: ")
	return ok && (strings.HasSuffix(message, " (Status: 429)") ||
		strings.HasPrefix(message, "You have exhausted your daily quota on this model.") ||
		strings.HasPrefix(message, "You have exhausted your capacity on this model."))
}

func agyLimit(line string) bool {
	// Antigravity emits a structured error on stderr for a headless quota failure.
	// https://github.com/google-antigravity/antigravity-cli/issues/1018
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
