package exclude

import (
	"slices"
	"strings"
	"testing"
)

func TestSecretSetWithholdsEveryDocumentedShape(t *testing.T) {
	tests := []struct {
		name, path string
		withheld   bool
	}{
		{"env at root", ".env", true},
		{"env nested", "app/.env", true},
		{"env value spelling", ".env.local", true},
		{"env nested value spelling", "app/.env.production", true},
		{"env template", ".env.example", false},
		{"env template nested", "app/.env.template", false},
		{"env defaults", ".env.defaults", false},
		{"credentials document", "credentials.json", true},
		{"nested credentials document", "secrets/credentials.json", true},
		{"kubeconfig", "kubeconfig", true},
		{"nested kubeconfig", "deploy/kubeconfig", true},
		{"netrc", ".netrc", true},
		{"npmrc", "pkg/.npmrc", true},
		{"pypirc", ".pypirc", true},
		{"envrc", ".envrc", true},
		{"pgpass", ".pgpass", true},
		{"htpasswd", "conf/.htpasswd", true},
		{"rsa key", "keys/id_rsa", true},
		{"ed25519 key", "id_ed25519", true},
		{"public rsa key", "keys/id_rsa.pub", false},
		{"pem", "certs/server.pem", true},
		{"key", "tls/client.key", true},
		{"p12", "certs/bundle.p12", true},
		{"pfx", "certs/bundle.pfx", true},
		{"jks", "certs/store.jks", true},
		{"ppk", "keys/putty.ppk", true},
		{"keystore", "certs/app.keystore", true},
		{"terraform state", "prod.tfstate", true},
		{"terraform state backup", "prod.tfstate.backup", true},
		{"terraform state at depth", "infra/prod.tfstate.20260101", true},
		{"state named like a template", "prod.tfstate.env.example", true},
		{"ordinary source", "internal/app.go", false},
		{"ordinary docs", "README.md", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertSecretMatch(t, tt.path, tt.withheld)
		})
	}
}

func assertSecretMatch(t *testing.T, path string, withheld bool) {
	t.Helper()
	rule, dropped := SecretRule(Secrets(), path, "")
	if dropped != withheld {
		t.Fatalf("SecretRule(%q) = %v/%v; want withheld=%v", path, rule, dropped, withheld)
	}
	if dropped && (rule.ID != SecretID || rule.Reason != SecretReason) {
		t.Fatalf("SecretRule(%q) = %+v; want %s/%s", path, rule, SecretID, SecretReason)
	}
}

func TestSecretRuleFoldsCaseAndCleansThePath(t *testing.T) {
	for _, path := range []string{
		".ENV", ".Env.local", "App/.ENV.PRODUCTION", "ID_RSA", "Keys/Id_Rsa",
		"Server.PEM", "private.KEY", "Credentials.json", "KUBECONFIG",
		"prod.TFSTATE", "PROD.TFSTATE.BACKUP", "certs/STORE.JKS", "conf/.HTPASSWD",
		"./.env", "app//.env", "keys/../keys/id_rsa", "pkg/./credentials.json",
	} {
		assertSecretMatch(t, path, true)
	}
	for _, path := range []string{
		".env.EXAMPLE", ".env.Example", "app/.ENV.SAMPLE", "id_rsa.pub", "README.MD",
	} {
		assertSecretMatch(t, path, false)
	}
}

func TestSecretRuleProbesBothSidesOfARename(t *testing.T) {
	tests := []struct{ name, path, old string }{
		{"out of a secret", "notes.txt", ".env"},
		{"onto a secret", ".ENV", "notes.txt"},
		{"template onto a secret", "app/.ENV.EXAMPLE", "app/.env"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rule, dropped := SecretRule(Secrets(), tt.path, tt.old)
			if !dropped || rule.ID != SecretID {
				t.Fatalf("SecretRule(%q, %q) = %+v/%v; want the secret rule", tt.path, tt.old, rule, dropped)
			}
		})
	}
	if _, dropped := SecretRule(Secrets(), "app/.env.example", "docs/.env.example"); dropped {
		t.Fatal("a template renamed onto a template was withheld; want kept")
	}
}

func TestSecretsHandsOutACopy(t *testing.T) {
	first := Secrets()
	if len(first) == 0 {
		t.Fatal("Secrets() is empty")
	}
	first[0].Pattern = "rewritten"
	first[0].Negate = !first[0].Negate
	second := Secrets()
	if second[0].Pattern == "rewritten" {
		t.Fatal("Secrets() shares its backing array with the caller")
	}
	if !slices.ContainsFunc(second, func(r Rule) bool { return r.ID == SecretID && r.Negate }) {
		t.Fatal("Secrets() has no template negation; want the documented exceptions")
	}
}

func TestSecretsOrderPutsNegationsLast(t *testing.T) {
	rules := Secrets()
	firstNegation := slices.IndexFunc(rules, func(r Rule) bool { return r.Negate })
	if firstNegation < 0 {
		t.Fatal("Secrets() has no negation")
	}
	if slices.ContainsFunc(rules[firstNegation:], func(r Rule) bool { return !r.Negate }) {
		t.Fatal("Secrets() puts an exclusion after a negation; the template would be lost")
	}
}

// The quick look before the rules must never miss what a rule matches.
func TestEverySecretRuleHasAMarkOfItsOwn(t *testing.T) {
	t.Parallel()
	for _, rule := range Secrets() {
		mark := strings.Trim(rule.Pattern, "*/")
		if mark == "" || strings.ContainsAny(mark, `*?[]\`) {
			t.Errorf("pattern %q has no plain text that every match contains", rule.Pattern)
		}
		path := strings.ToUpper(strings.ReplaceAll(rule.Pattern, "*", "a/b"))
		if got, _ := SecretRule(Secrets(), path, ""); got.ID != SecretID {
			t.Errorf("SecretRule(%q) = %+v, want a rule of the set", path, got)
		}
	}
}
