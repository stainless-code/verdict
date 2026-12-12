//go:build !windows

package postcore

import (
	"context"
	"testing"
)

func TestSiblingBundleNameCannotForgeErrorLine(t *testing.T) {
	t.Chdir(t.TempDir())
	patchGuardBundleAt(t, forged, patchGuardPatch, "git-patch-id",
		"cccccccccccccccccccccccccccccccccccccccc", patchGuardDiff, "https://github.com/acme/app/pull/1647", true)
	patchGuardBundle(t, "1648", patchGuardPatch, "git-patch-id",
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", patchGuardDiff, false)
	var warnings []string
	st := patchGuardState(Flags{}, &warnings)
	assertOneErrorLine(t, st.patchGuard(context.Background()), "state/x error: forged at head")
}
