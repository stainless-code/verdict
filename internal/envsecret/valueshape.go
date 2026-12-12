package envsecret

import "regexp"

type valueShape struct {
	re   *regexp.Regexp
	name string
}

var valueShapes = []valueShape{
	{re: regexp.MustCompile(`-----BEGIN (RSA |EC |DSA |OPENSSH |ENCRYPTED )?PRIVATE KEY-----`), name: "private-key"},
	{re: regexp.MustCompile(`(AKIA|ASIA)[A-Za-z0-9]{16}`), name: "aws-access-key-id"},
	{re: regexp.MustCompile(`gh[pousr]_[A-Za-z0-9]{36,}`), name: "github-token"},
	{re: regexp.MustCompile(`xox[baprs]-[A-Za-z0-9-]{10,}`), name: "slack-token"},
	{re: regexp.MustCompile(`AIza[A-Za-z0-9_-]{35}`), name: "google-api-key"},
	{re: regexp.MustCompile(`(sk|rk)_(live|test)_[A-Za-z0-9]{16,}`), name: "stripe-key"},
	{re: regexp.MustCompile(`sk-ant-[A-Za-z0-9_-]{20,}`), name: "anthropic-api-key"},
	{re: regexp.MustCompile(`sk-(proj|svcacct|admin)-[A-Za-z0-9]{20,}`), name: "openai-scoped-key"},
	{re: regexp.MustCompile(`sk-[A-Za-z0-9]{40}`), name: "openai-api-key"},
}

// SecretValueShapes reports the names of the secret value shapes text carries,
// in table order and each once; nil when it carries none. A caller that has to
// say where a credential sits names the shape and the location, never the
// value: the shape alone tells an operator what to rotate.
func SecretValueShapes(text string) []string {
	var out []string
	for _, shape := range valueShapes {
		if shape.re.MatchString(text) {
			out = append(out, shape.name)
		}
	}
	return out
}

// HasSecretValue reports whether text carries any secret-shaped value. It is
// [SecretValueShapes] without the names, for the callers that only gate.
func HasSecretValue(text string) bool {
	for _, shape := range valueShapes {
		if shape.re.MatchString(text) {
			return true
		}
	}
	return false
}

const privateKeyKinds = `(?:RSA |EC |DSA |OPENSSH |ENCRYPTED )?PRIVATE KEY-----`

var privateKeyBlock = regexp.MustCompile(`(?s)-----BEGIN ` + privateKeyKinds + `.*?(?:-----END ` + privateKeyKinds + `|$)`)

// ScrubShapes replaces credential-shaped values using the shared scan table.
func ScrubShapes(text string) string {
	text = privateKeyBlock.ReplaceAllString(text, Redacted)
	for _, shape := range valueShapes {
		text = shape.re.ReplaceAllString(text, Redacted)
	}
	return text
}
