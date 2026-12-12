// Package argvshape redacts argv slices for audit records (the launcher's
// launcher.json and the bundle journal's journal.jsonl) using one shared
// credential rule so recorded command lines and scrubbed output tails never
// disagree about what a credential is.
package argvshape

import (
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/envsecret"
)

const (
	// PromptPlaceholder stands in for a non-empty prompt body in the recorded
	// argv: it is tool-generated prose of a few hundred bytes, identical for
	// every run of the same bundle, and not what an audit record exists to
	// explain.
	PromptPlaceholder = "<prompt>"
	// RedactedValue replaces a secret-shaped argument. It is the same marker
	// every scrubber in the binary writes, so an argv redaction and a tail
	// redaction are never distinguishable in the record.
	RedactedValue = envsecret.Redacted
	secretMinLen  = 8
	envSeparator  = "="
)

// Record records argv without a non-empty prompt body and without secrets: an
// element matching prompt becomes [PromptPlaceholder], the operand after a
// secret-shaped flag is replaced (both `--flag value` and `--flag=value`), the
// value of a secret-named NAME=value token is replaced wherever it appears (a
// positional assignment or one set inside a recorded command string), and so
// is any argument that equals a value the operator's environment holds under a
// secret name. Over-redaction is acceptable in an audit record; a leaked
// credential is not.
func Record(argv []string, prompt string, environ []string) (shape, secrets []string) {
	known := SecretValues(environ)
	shape = make([]string, 0, len(argv))
	operandOfSecretFlag := false
	for i, arg := range argv {
		redactedSeparate := operandOfSecretFlag
		operandOfSecretFlag = !operandOfSecretFlag && namesSecret(arg) && nextIsOperand(argv, i)
		rendered, hid := recordArg(arg, prompt, known, redactedSeparate)
		shape = append(shape, rendered)
		secrets = append(secrets, hid...)
	}
	return shape, secrets
}

func recordArg(arg, prompt string, known []string, redactedSeparate bool) (rendered string, secrets []string) {
	if prompt != "" && arg == prompt {
		return PromptPlaceholder, nil
	}
	if redactedSeparate || IsSecretValue(arg, known) {
		return RedactedValue, []string{arg}
	}
	return maskAssignments(arg)
}

// SecretValues collects the environment values that live under a secret name
// and meet the minimum length floor.
func SecretValues(environ []string) []string {
	var values []string
	for _, kv := range environ {
		name, value, ok := strings.Cut(kv, envSeparator)
		if !ok || len(value) < secretMinLen || !envsecret.IsSecret(name) {
			continue
		}
		values = append(values, value)
	}
	return values
}

// IsSecretValue reports whether arg is one of the collected secret values.
func IsSecretValue(arg string, secrets []string) bool {
	return slices.Contains(secrets, arg)
}

func nextIsOperand(argv []string, i int) bool {
	return i+1 < len(argv) && !strings.HasPrefix(argv[i+1], "-")
}

func namesSecret(arg string) bool {
	if !strings.HasPrefix(arg, "-") {
		return false
	}
	name, _, _ := strings.Cut(arg, envSeparator)
	return envsecret.IsSecret(strings.TrimLeft(name, "-"))
}

func maskAssignments(arg string) (string, []string) {
	var (
		out     strings.Builder
		secrets []string
	)
	for i := 0; i < len(arg); {
		masked, secret, next := assignmentMask(arg, i)
		if next == i {
			out.WriteByte(arg[i])
			i++
			continue
		}
		out.WriteString(masked)
		secrets = append(secrets, secret)
		i = next
	}
	return out.String(), secrets
}

func assignmentMask(arg string, i int) (masked, secret string, next int) {
	name, valueAt, ok := assignmentAt(arg, i)
	if !ok {
		return "", "", i
	}
	value, quote, closed, end := assignmentValue(arg, valueAt)
	if !envsecret.IsSecret(name) || value == "" {
		return "", "", i
	}
	return redactedAssignment(arg[i:valueAt], quote, closed), value, end
}

func redactedAssignment(prefix string, quote byte, closed bool) string {
	if quote == 0 {
		return prefix + RedactedValue
	}
	if closed {
		return prefix + string(quote) + RedactedValue + string(quote)
	}
	return prefix + string(quote) + RedactedValue
}

func assignmentAt(s string, i int) (name string, valueAt int, ok bool) {
	if i > 0 && isNameByte(s[i-1]) {
		return "", 0, false
	}
	end := i
	for end < len(s) && isNameByte(s[end]) {
		end++
	}
	name = s[i:end]
	if name == "" || end >= len(s) || s[end] != '=' || !isNameLead(name[0]) {
		return "", 0, false
	}
	return name, end + 1, true
}

func assignmentValue(s string, valueAt int) (value string, quote byte, closed bool, end int) {
	if valueAt >= len(s) {
		return "", 0, false, valueAt
	}
	if s[valueAt] == '"' || s[valueAt] == '\'' {
		return quotedValue(s, valueAt)
	}
	return unquotedValue(s, valueAt)
}

func quotedValue(s string, quoteAt int) (value string, quote byte, closed bool, end int) {
	quote = s[quoteAt]
	for end = quoteAt + 1; end < len(s); end++ {
		if s[end] == '\\' && quote == '"' {
			end++
			continue
		}
		if s[end] == quote {
			return s[quoteAt+1 : end], quote, true, end + 1
		}
	}
	return s[quoteAt+1:], quote, false, len(s)
}

func unquotedValue(s string, valueAt int) (value string, quote byte, closed bool, end int) {
	end = valueAt
	for end < len(s) && !isSpaceByte(s[end]) {
		end++
	}
	return s[valueAt:end], 0, false, end
}

func isNameLead(b byte) bool {
	return b == '_' || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isNameByte(b byte) bool { return isNameLead(b) || (b >= '0' && b <= '9') }

func isSpaceByte(b byte) bool { return b == ' ' || b == '\t' || b == '\n' || b == '\r' }
