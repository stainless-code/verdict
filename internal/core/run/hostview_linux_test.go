package run

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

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
	if ref == nil || !strings.Contains(ref.Message, strconv.Quote(settings)+" shows "+filepath.Join(home, ".ssh", "id")) {
		t.Errorf("refusal = %v, want one naming the state file and the key", ref)
	}
	if strings.Contains(log, "another-secret") {
		t.Errorf("the review read the key:\n%s", log)
	}
}
