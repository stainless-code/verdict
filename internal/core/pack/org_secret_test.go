package pack

import (
	"context"
	"strings"
	"testing"
)

func containsSecret(msg, orig string) bool {
	if strings.Contains(orig, "ghp_") || strings.Contains(orig, "SECRET") {
		return strings.Contains(msg, "ghp_") || strings.Contains(msg, "SECRET")
	}
	at := strings.Index(orig, "@")
	if at > 0 && strings.Contains(orig[:at], ":") {
		parts := strings.SplitN(orig, "@", 2)
		return strings.Contains(msg, parts[0])
	}
	return false
}

func TestSyncRejectsCredentialURL(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	sha := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	cases := []string{
		"https://oauth2:ghp_SECRET123@host/packs.git",
		"http://example.com/packs.git",
		"file:///etc/packs",
	}
	for _, tc := range cases {
		pin := &OrgPin{Repo: tc, Ref: sha, Path: "."}
		_, ref := RunSync(context.Background(), &SyncRequest{OrgPin: pin})
		if ref == nil {
			t.Fatalf("repo %s: expected refusal, got nil", tc)
		}
		if ref.Code != CodeBadPackSource {
			t.Fatalf("repo %s: code = %s, want %s", tc, ref.Code, CodeBadPackSource)
		}
		if containsSecret(ref.Message, tc) {
			t.Fatalf("repo %s: refusal echoed secret: %s", tc, ref.Message)
		}
	}
	_ = repo
}
