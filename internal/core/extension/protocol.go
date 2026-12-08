// Package extensioncore runs the external programs the operator allowlisted
// ("extensions"): it checks each program against its recorded digest, puts it
// in the OS sandbox with the network denied and a read-only view of the
// reviewed content, bounds its time, CPU, memory and output, and reads what it
// prints as untrusted data in the versioned protocol docs/extensions.md
// specifies.
package extensioncore

import (
	"bytes"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/strictjson"
)

// ProtocolVersion is the one protocol version this build speaks.
const ProtocolVersion = "1"

// The caps on what an extension may print. Over any of them refuses; nothing
// is cut to fit.
const (
	MaxOutputBytes  = 1 << 20
	MaxCandidates   = 200
	maxMessageRunes = 500
	maxReasonRunes  = 500
	maxRuleBytes    = 200
	maxPathBytes    = 4096
	maxVersionBytes = 100
)

// The status of a completed run.
const (
	StatusComplete   = "complete"
	StatusIncomplete = "incomplete"
)

const (
	typeHello   = "hello"
	typeRequest = "request"
	typeResult  = "result"
	typeError   = "error"

	methodScan = "scan"

	// unsupportedProtocol is the error code a program answers when it speaks
	// none of the offered versions.
	unsupportedProtocol = "unsupported-protocol"

	keyType            = "type"
	keyStatus          = "status"
	keyReason          = "reason"
	keyCandidates      = "candidates"
	keyProtocolVersion = "protocol_version"
	keyKind            = "kind"
	keyName            = "name"
	keyVersion         = "version"
	keyMethods         = "methods"
	keyCode            = "code"
	keyMessage         = "message"
	keyRuleID          = "rule_id"
	keyPath            = "path"
	keyStartLine       = "start_line"
	keyLine            = "line"
	keySeverity        = "severity"
)

// severities is the closed vocabulary a candidate may use.
var severities = []string{"critical", "important", "informational"}

// Changed names one changed file and its changed line ranges on the new side.
type Changed struct {
	Path   string   `json:"path"`
	Ranges [][2]int `json:"ranges"`
}

type hostHello struct {
	Type             string     `json:"type"`
	Kind             string     `json:"kind"`
	Name             string     `json:"name"`
	ProtocolVersions []string   `json:"protocol_versions"`
	Limits           wireLimits `json:"limits"`
}

type wireLimits struct {
	TimeoutSeconds int `json:"timeout_seconds"`
	CPUSeconds     int `json:"cpu_seconds"`
	MemoryMiB      int `json:"memory_mib"`
	MaxOutputBytes int `json:"max_output_bytes"`
	MaxCandidates  int `json:"max_candidates"`
}

type scanRequest struct {
	Type   string     `json:"type"`
	Method string     `json:"method"`
	Params scanParams `json:"params"`
}

type scanParams struct {
	Tools   map[string]string `json:"tools"`
	View    string            `json:"view"`
	Changed []Changed         `json:"changed"`
}

// requestLines is verdict's whole input to an extension: its hello, then the
// one request, one JSON object a line.
func requestLines(hello *hostHello, request *scanRequest) ([]byte, error) {
	return jsonLines(hello, request)
}

// jsonLines encodes one JSON object a line.
func jsonLines(messages ...any) ([]byte, error) {
	var out bytes.Buffer
	for _, message := range messages {
		raw, err := jq.Marshal(message)
		if err != nil {
			return nil, jq.Sealed("encode the extension request", err)
		}
		out.Write(raw)
		out.WriteByte('\n')
	}
	return out.Bytes(), nil
}

// rawCandidate is one candidate as the program printed it.
type rawCandidate struct {
	ruleID, path, severity, message string
	startLine, line                 int
}

// reply is a program's parsed output.
type reply struct {
	version, status, reason string
	candidates              []rawCandidate
}

// outputError is why a program's output was refused: the refusal code and the
// reason.
type outputError struct{ Code, reason string }

func badOutput(format string, args ...any) *outputError {
	return &outputError{Code: codeBadOutput, reason: core.Msgf(format, args...)}
}

func mismatch(format string, args ...any) *outputError {
	return &outputError{Code: codeProtocolMismatch, reason: core.Msgf(format, args...)}
}

func overLimit(format string, args ...any) *outputError {
	return &outputError{Code: codeLimit, reason: core.Msgf(format, args...)}
}

// parseReply reads a program's whole output: a hello, then one result or one
// error, and nothing else.
func parseReply(output []byte, kind, name string) (reply, *outputError) {
	if !utf8.Valid(output) {
		return reply{}, badOutput("the output is not UTF-8")
	}
	lines := bytes.Split(bytes.TrimSuffix(output, []byte("\n")), []byte("\n"))
	first, bad := object(lines[0], 1)
	if bad != nil {
		return reply{}, bad
	}
	if first[keyType] == typeError {
		return reply{}, programError(first, len(lines) == 1)
	}
	version, bad := parseHello(first, kind, name)
	if bad != nil {
		return reply{}, bad
	}
	if len(lines) != 2 {
		return reply{}, badOutput("the output has %d lines, want the hello and one result", len(lines))
	}
	second, bad := object(lines[1], 2)
	if bad != nil {
		return reply{}, bad
	}
	switch second[keyType] {
	case typeResult:
		out, bad := parseResult(second)
		out.version = version
		return out, bad
	case typeError:
		return reply{}, programError(second, true)
	}
	return reply{}, badOutput("line 2 is neither a result nor an error")
}

// object parses one line as a JSON object with no duplicate key.
func object(line []byte, number int) (map[string]any, *outputError) {
	doc, err := strictjson.Decode(line)
	if err != nil {
		return nil, badOutput("line %d is not one JSON value: %s", number, err.Error())
	}
	obj, ok := doc.(map[string]any)
	if !ok {
		return nil, badOutput("line %d is not a JSON object", number)
	}
	return obj, nil
}

func onlyKeys(obj map[string]any, where string, allowed ...string) *outputError {
	for key := range obj {
		if !slices.Contains(allowed, key) {
			return badOutput("%s has the unknown key %q", where, clip(key, maxRuleBytes))
		}
	}
	return nil
}

// programError turns the program's own error message into a refusal.
func programError(obj map[string]any, last bool) *outputError {
	if bad := onlyKeys(obj, "the error", keyType, keyCode, keyMessage); bad != nil {
		return bad
	}
	code, codeOK := obj[keyCode].(string)
	message, messageOK := obj[keyMessage].(string)
	if !codeOK || !messageOK || !last {
		return badOutput("an error is a code and a message, and the last line")
	}
	if code == unsupportedProtocol {
		return mismatch("the program speaks none of protocol version %s: %s", ProtocolVersion, clip(message, maxReasonRunes))
	}
	return &outputError{Code: codeFailed, reason: core.Msgf("the program reported %s: %s",
		clip(code, maxRuleBytes), clip(message, maxReasonRunes))}
}

// parseHello checks the program's handshake. The version is read before
// anything else, so a program of a later protocol reads as a mismatch rather
// than as malformed output.
func parseHello(obj map[string]any, kind, name string) (string, *outputError) {
	if obj[keyType] != typeHello {
		return "", badOutput("line 1 is not a hello")
	}
	if spoken, ok := obj[keyProtocolVersion].(string); !ok || spoken != ProtocolVersion {
		return "", mismatch("the program answered protocol version %q, and this verdict speaks %q",
			clip(scalar(obj[keyProtocolVersion]), maxVersionBytes), ProtocolVersion)
	}
	if bad := onlyKeys(obj, "the hello", keyType, keyProtocolVersion, keyKind, keyName, keyVersion, keyMethods); bad != nil {
		return "", bad
	}
	if bad := checkIdentity(obj, kind, name); bad != nil {
		return "", bad
	}
	return helloVersion(obj)
}

// checkIdentity holds the hello to the program the settings name.
func checkIdentity(obj map[string]any, kind, name string) *outputError {
	if obj[keyKind] != kind || obj[keyName] != name {
		return mismatch("the program is the %q extension %q, and the settings name the %q extension %q",
			clip(scalar(obj[keyKind]), maxRuleBytes), clip(scalar(obj[keyName]), maxRuleBytes), kind, name)
	}
	methods, ok := obj[keyMethods].([]any)
	if !ok {
		return badOutput("the hello has no list of methods")
	}
	if !slices.Contains(methods, any(methodScan)) {
		return mismatch("the program does not offer the %q method", methodScan)
	}
	return nil
}

func helloVersion(obj map[string]any) (string, *outputError) {
	version, ok := obj[keyVersion].(string)
	if !ok || version == "" || len(version) > maxVersionBytes || strings.ContainsFunc(version, unicode.IsControl) {
		return "", badOutput("the hello's version is not 1 to %d bytes of text", maxVersionBytes)
	}
	return version, nil
}

func parseResult(obj map[string]any) (reply, *outputError) {
	var out reply
	if bad := onlyKeys(obj, "the result", keyType, keyStatus, keyReason, keyCandidates); bad != nil {
		return out, bad
	}
	var bad *outputError
	if out.status, bad = parseStatus(obj); bad != nil {
		return out, bad
	}
	if out.reason, bad = parseReason(obj, out.status); bad != nil {
		return out, bad
	}
	out.candidates, bad = parseCandidates(obj[keyCandidates])
	return out, bad
}

func parseStatus(obj map[string]any) (string, *outputError) {
	status, ok := obj[keyStatus].(string)
	if !ok || status != StatusComplete && status != StatusIncomplete {
		return "", badOutput("the result's status is neither %q nor %q", StatusComplete, StatusIncomplete)
	}
	return status, nil
}

func parseReason(obj map[string]any, status string) (string, *outputError) {
	var reason string
	if raw, present := obj[keyReason]; present {
		var ok bool
		if reason, ok = raw.(string); !ok {
			return "", badOutput("the result's reason is not a string")
		}
	}
	if utf8.RuneCountInString(reason) > maxReasonRunes {
		return "", overLimit("the result's reason is over %d characters", maxReasonRunes)
	}
	if status == StatusIncomplete && strings.TrimSpace(reason) == "" {
		return "", badOutput("an incomplete result has no reason")
	}
	return reason, nil
}

func parseCandidates(raw any) ([]rawCandidate, *outputError) {
	items, ok := raw.([]any)
	if !ok {
		return nil, badOutput("the result has no list of candidates")
	}
	if len(items) > MaxCandidates {
		return nil, overLimit("the result has %d candidates, over the cap of %d", len(items), MaxCandidates)
	}
	var out []rawCandidate
	for i, item := range items {
		candidate, bad := parseCandidate(item, i)
		if bad != nil {
			return nil, bad
		}
		out = append(out, candidate)
	}
	return out, nil
}

func parseCandidate(item any, index int) (rawCandidate, *outputError) {
	var out rawCandidate
	where := "candidate " + strconv.Itoa(index)
	obj, ok := item.(map[string]any)
	if !ok {
		return out, badOutput("%s is not an object", where)
	}
	if bad := onlyKeys(obj, where, keyRuleID, keyPath, keyStartLine, keyLine, keySeverity, keyMessage); bad != nil {
		return out, bad
	}
	if bad := candidateText(&out, obj, where); bad != nil {
		return out, bad
	}
	return out, lineNumbers(&out, obj, where)
}

// candidateText reads a candidate's strings, each present and within its cap.
func candidateText(out *rawCandidate, obj map[string]any, where string) *outputError {
	for _, field := range []struct {
		dst      *string
		key      string
		maxBytes int
	}{
		{&out.ruleID, keyRuleID, maxRuleBytes},
		{&out.path, keyPath, maxPathBytes},
		{&out.severity, keySeverity, maxRuleBytes},
		{&out.message, keyMessage, maxMessageRunes * utf8.UTFMax},
	} {
		value, ok := obj[field.key].(string)
		if !ok || value == "" {
			return badOutput("%s has no %s", where, field.key)
		}
		if len(value) > field.maxBytes {
			return overLimit("%s's %s is over %d bytes", where, field.key, field.maxBytes)
		}
		*field.dst = value
	}
	return candidateWords(out, where)
}

// candidateWords bounds the message and holds the severity to its vocabulary.
func candidateWords(out *rawCandidate, where string) *outputError {
	if utf8.RuneCountInString(out.message) > maxMessageRunes {
		return overLimit("%s's message is over %d characters", where, maxMessageRunes)
	}
	if !slices.Contains(severities, out.severity) {
		return badOutput("%s's severity is not one of %s", where, strings.Join(severities, ", "))
	}
	return nil
}

func lineNumbers(out *rawCandidate, obj map[string]any, where string) *outputError {
	line, ok := positive(obj[keyLine])
	if !ok {
		return badOutput("%s has no line of 1 or more", where)
	}
	out.line, out.startLine = line, line
	if raw, present := obj[keyStartLine]; present {
		start, ok := positive(raw)
		if !ok || start > line {
			return badOutput("%s's start_line is not between 1 and its line", where)
		}
		out.startLine = start
	}
	return nil
}

// positive reads a JSON integer of 1 or more.
func positive(v any) (int, bool) {
	number, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(number.String())
	return n, err == nil && n > 0
}

// scalar renders a handshake value for a refusal.
func scalar(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case json.Number:
		return t.String()
	}
	return strictjson.Kind(v)
}

// clip bounds text from a program before a refusal quotes it.
func clip(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	for maxBytes > 0 && !utf8.RuneStart(s[maxBytes]) {
		maxBytes--
	}
	return s[:maxBytes] + "…"
}
