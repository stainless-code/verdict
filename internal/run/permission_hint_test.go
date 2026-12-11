package run

import (
	"runtime"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/readcommon"
)

func TestNoPermissionHintInsideVerdictsSandbox(t *testing.T) {
	t.Parallel()
	for _, unsandboxed := range []bool{false, true} {
		ref := &core.RefusalError{Code: "no-review-artifact"}
		req := &readcommon.Request{Repo: "acme/app", Pr: "42"}
		addPermissionHint(ref, req, &flags{agent: "codex", unsandboxed: unsandboxed})
		want := unsandboxed || runtime.GOOS != "linux"
		if got := strings.Contains(ref.Message, "--sandbox workspace-write"); got != want {
			t.Errorf("unsandboxed %v: hint present = %v, want %v: %s", unsandboxed, got, want, ref.Message)
		}
	}
}
