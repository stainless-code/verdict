package testenv_test

import (
	"testing"

	"github.com/stainless-code/verdict/internal/testenv"
)

// TestSkipRefusedSandboxKeepsOtherFailures pins that the skip answers one
// refusal only: a test that failed for any other reason runs on and fails.
func TestSkipRefusedSandboxKeepsOtherFailures(t *testing.T) {
	t.Parallel()
	for _, said := range []string{
		"",
		"error: claude exited 1",
		"error: review sandbox policy refused: the snapshot sits inside a credential store",
	} {
		ran := false
		t.Run("said", func(t *testing.T) {
			testenv.SkipRefusedSandbox(t, said)
			ran = true
		})
		if !ran {
			t.Errorf("SkipRefusedSandbox(%q) skipped the test", said)
		}
	}
}
