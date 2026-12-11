package envsecret_test

import (
	"testing"

	"github.com/stainless-code/verdict/internal/envsecret"
)

func TestIsSecret(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		want bool
	}{
		{"GITHUB_TOKEN", true},
		{"gh_token", true},
		{"ANTHROPIC_API_KEY", true},
		{"AWS_SECRET_ACCESS_KEY", true},
		{"AWS_ACCESS_KEY_ID", true},
		{"SSH_AUTH_SOCK", true},
		{"SSH_AGENT_PID", true},
		{"DB_PASSWORD", true},
		{"SIGNING_PASSPHRASE", true},
		{"GITHUB_PAT", true},
		{"NPM_PASS", true},
		{"ADMIN_PWD", true},
		{"GOOGLE_APPLICATION_CREDENTIALS", true},
		{"NPMTOKEN", true},
		{"APIKEY", true},
		{"VERDICT_TOKEN_2", true},
		{"VERDICT_TOKEN_2_", true},
		{"API_KEY_10", true},
		{"API_KEY_9", true},
		{"API_KEY_0", true},
		{"TOKEN_", true},
		{"PATH", false},
		{"HOME", false},
		{"LANG", false},
		{"MAX_TOKENS", false},
		{"KEYBOARD", false},
		{"SECRETARY", false},
		{"TOKEN2X", false},
		{"", false},
		{"_", false},
		{"12345", false},
		{"EDITOR_2", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := envsecret.IsSecret(tc.name); got != tc.want {
				t.Fatalf("IsSecret(%q) = %v, want %v", tc.name, got, tc.want)
			}
		})
	}
}
