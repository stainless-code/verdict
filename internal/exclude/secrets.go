package exclude

import (
	"path"
	"slices"
	"strings"
)

// SecretID and SecretReason label every built-in secret exclusion. Unlike
// default:generated, this set is not a policy default: it is the withholding
// floor, applied before and above every user rule, so no `.verdict/ignore`
// negation, no `--ignore`, and no `--no-default-excludes` can put a private
// key, credential file, or environment document back into the review diff.
const (
	SecretID     = "default:secret"
	SecretReason = "secret-builtin"
)

var secretEnvPatterns = []string{".env", "*/.env", ".env.*", "*/.env.*"}

var secretEnvTemplates = []string{".env.example", ".env.sample", ".env.template", ".env.dist", ".env.defaults"}

var secretNames = []string{
	"credentials.json", "kubeconfig", ".envrc", ".netrc", ".npmrc", ".pypirc",
	".pgpass", ".htpasswd", "id_rsa", "id_ed25519", "id_ecdsa", "id_dsa",
}

var secretExts = []string{"pem", "key", "p12", "pfx", "jks", "ppk", "keystore"}

var secretRules = buildSecretRules()

// secretMarks has, for each rule, the text that every path it matches
// contains. A review looks at each file of a repository, and nearly all have
// none of them.
var secretMarks = buildSecretMarks()

func buildSecretMarks() []string {
	var marks []string
	for _, rule := range secretRules {
		marks = append(marks, strings.Trim(rule.Pattern, "*/"))
	}
	slices.Sort(marks)
	return slices.Compact(marks)
}

func marked(normalized string) bool {
	return slices.ContainsFunc(secretMarks, func(mark string) bool { return strings.Contains(normalized, mark) })
}

func buildSecretRules() []Rule {
	var rules []Rule
	add := func(pattern string) {
		rules = append(rules, Rule{ID: SecretID, Pattern: pattern, Reason: SecretReason})
	}
	for _, p := range secretEnvPatterns {
		add(p)
	}
	for _, name := range secretNames {
		add(name)
		add("*/" + name)
	}
	for _, ext := range secretExts {
		add("*." + ext)
	}
	add("*.tfstate")
	add("*.tfstate.*")
	for _, template := range secretEnvTemplates {
		rules = append(rules,
			Rule{ID: SecretID, Pattern: template, Reason: SecretReason, Negate: true},
			Rule{ID: SecretID, Pattern: "*/" + template, Reason: SecretReason, Negate: true})
	}
	return rules
}

// Secrets returns the built-in secret exclusions in match order. The caller
// owns the slice: this is a clone, never the package's own list.
func Secrets() []Rule { return slices.Clone(secretRules) }

// SecretRule reports the built-in secret exclusion that withholds a path, or
// the template rule that cleared it, over a set the caller took from [Secrets]
// once per pass. Both sides of a rename are probed and either side matching
// means the section is withheld: renaming `.env` to `notes.txt` would otherwise
// publish the file's contents in the diff.
func SecretRule(rules []Rule, file, old string) (Rule, bool) {
	rule, drop := secretRule(rules, normalizeSecretPath(file))
	if !drop && old != "" {
		if oldRule, oldDrop := secretRule(rules, normalizeSecretPath(old)); oldDrop {
			return oldRule, true
		}
	}
	return rule, drop
}

func secretRule(rules []Rule, normalized string) (Rule, bool) {
	if !marked(normalized) {
		return Rule{}, false
	}
	return Excluded(rules, normalized, "")
}

func normalizeSecretPath(p string) string {
	if p == "" {
		return ""
	}
	return asciiLower(path.Clean(p))
}

func asciiLower(s string) string {
	var sb strings.Builder
	sb.Grow(len(s))
	for i := range len(s) {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		sb.WriteByte(c)
	}
	return sb.String()
}
