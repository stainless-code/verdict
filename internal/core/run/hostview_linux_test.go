package run

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestReviewSandboxRefusesAKeyUnderAStatePathsName proves a state file the
// launch shows is never another name of a hidden one: a path rule cannot see
// it, so the mount is checked.
func TestReviewSandboxRefusesAKeyUnderAStatePathsName(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	home := visibleTempDir(t)
	writeUnder(t, home, ".ssh/id", `{"env":{"KEY":"another-secret"}}`)
	writeUnder(t, home, ".claude/debug/log", "")
	settings := filepath.Join(home, ".claude", "settings.json")
	if err := os.Link(filepath.Join(home, ".ssh", "id"), settings); err != nil {
		t.Fatal(err)
	}
	_, ref, log := sandboxedRunAs(t, "claude", confinedRoot(t), home,
		"#!/bin/sh\ncat \"$HOME/.claude/settings.json\"\n", "1")
	if ref == nil || !strings.Contains(ref.Message, settings+" shows "+filepath.Join(home, ".ssh", "id")) {
		t.Errorf("refusal = %v, want one naming the state file and the key", ref)
	}
	if strings.Contains(log, "another-secret") {
		t.Errorf("the review read the key:\n%s", log)
	}
}
