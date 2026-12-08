package fixcore

import "testing"

// TestSafePatchPathColonIsAStreamOnWindows pins the one spelling whose meaning
// depends on the platform: `a:b` names a stream of `a` on Windows and a plain
// file elsewhere. Both are checked here, whatever runs the test.
func TestSafePatchPathColonIsAStreamOnWindows(t *testing.T) {
	t.Parallel()
	if ref := safePatchPath("notes.txt:hidden", true); ref == nil || ref.Code != CodePatchUnsafe {
		t.Errorf("on windows = %v, want %s", ref, CodePatchUnsafe)
	}
	if ref := safePatchPath("notes.txt:hidden", false); ref != nil {
		t.Errorf("elsewhere = %v, want none", ref)
	}
}
