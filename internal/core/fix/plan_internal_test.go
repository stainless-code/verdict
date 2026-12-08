package fixcore

import (
	"strings"
	"testing"
)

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

// TestParsePatchRefusesAWindowsAliasTwice pins the names Windows folds onto one
// file: two sections for it would edit it twice from the same base.
func TestParsePatchRefusesAWindowsAliasTwice(t *testing.T) {
	t.Parallel()
	section := func(name string) string {
		return "diff --git a/" + name + " b/" + name + "\n" +
			"index 5626abf0f72e58d7a153368ba57db4c673c0e171..f719efd430d52bcfc8566a43b2eb655688d38871 100644\n" +
			"--- a/" + name + "\n+++ b/" + name + "\n@@ -1 +1 @@\n-one\n+two\n"
	}
	for _, alias := range [][2]string{
		{"a.txt", "a.txt."},
		{"a.txt", "A.TXT.."},
		{"dir/a.txt", "dir./a.txt"},
	} {
		patch := section(alias[0]) + section(alias[1])
		if _, ref := parsePatch(patch, true); ref == nil || ref.Code != CodePatchUnsafe ||
			!strings.Contains(ref.Message, "twice") {
			t.Errorf("%q on windows = %v, want %s naming it twice", alias, ref, CodePatchUnsafe)
		}
		if files, ref := parsePatch(patch, false); ref != nil || len(files) != 2 {
			t.Errorf("%q elsewhere = %d files, %v, want two", alias, len(files), ref)
		}
	}
}
