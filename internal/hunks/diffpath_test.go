package hunks_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/stainless-code/verdict/internal/hunks"
)

func TestSectionNamesOfAHeader(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		header   string
		old, new string
	}{
		{"plain", "diff --git a/x.txt b/x.txt", "x.txt", "x.txt"},
		{"rename", "diff --git a/old.go b/new.go", "old.go", "new.go"},
		{"unquoted spaces", "diff --git a/my file.txt b/my file.txt", "my file.txt", "my file.txt"},
		{"quoted spaces", `diff --git "a/my old.txt" "b/my new.txt"`, "my old.txt", "my new.txt"},
		{"quoted unicode octal", `diff --git "a/h\303\251llo.txt" "b/h\303\251llo.txt"`, "héllo.txt", "héllo.txt"},
		{"quoted escaped quote", `diff --git "a/say\"hi.txt" "b/say\"hi.txt"`, `say"hi.txt`, `say"hi.txt`},
		{"quoted backslash", `diff --git "a/c\\temp" "b/c\\temp"`, `c\temp`, `c\temp`},
		{"tab separator", "diff --git \"a/x y\"\t\"b/x y\"", "x y", "x y"},
		{"deleted to dev null", "diff --git a/gone.txt b/gone.txt", "gone.txt", "gone.txt"},
		{"a folder that ends in b", "diff --git a/plan b/x.txt b/plan b/x.txt", "plan b/x.txt", "plan b/x.txt"},
		{"only the new name quoted", `diff --git a/plain b.txt "b/h\303\251"`, "plain b.txt", "hé"},
		{"only the old name quoted", `diff --git "a/h\303\251" b/plain b/x.txt`, "hé", "plain b/x.txt"},
		{"greedy b-side", "diff --git a/aa b/bb b/b", "aa b/bb", "b"},
		{"single unquoted token", "diff --git a/x", "x", ""},
		{"empty quoted b-side", `diff --git "a/x" ""`, "x", ""},
		{"not a header", "--- a/x", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			names := hunks.SectionNames(tt.header)
			oldPath, newPath := names.Old, names.New
			if oldPath != tt.old || newPath != tt.new {
				t.Errorf("SectionNames(%q) = %q, %q; want %q, %q", tt.header, oldPath, newPath, tt.old, tt.new)
			}
		})
	}
}

// Nothing but its own lines says where the name of a renamed file ends.
func TestSectionNamesReadsTheLinesBelowTheHeader(t *testing.T) {
	t.Parallel()
	const header = "diff --git a/plan b/x.txt b/plan b/y.txt\nindex 1..2\n"
	const from, to = "plan b/x.txt", "plan b/y.txt"
	guesses := []string{"y.txt", "plan b/x.txt b/plan", "plan", "x.txt b/plan b/y.txt", from, to}
	for name, tc := range map[string]*struct {
		section, old, new string
		all               []string
	}{
		"rename":           {section: header + "rename from plan b/x.txt\nrename to plan b/y.txt\n", old: from, new: to},
		"copy":             {section: header + "copy from plan b/x.txt\ncopy to plan b/y.txt\n--- a/plan b/x.txt\t\n", old: from, new: to},
		"its sides":        {section: header + "--- a/plan b/x.txt\t\n+++ b/plan b/y.txt\t\n@@ -1 +1 @@\n", old: from, new: to},
		"quoted":           {section: header + "rename from \"h\\303\\251\"\nrename to z\n@@ -1 +1 @@\n", old: "hé", new: "z"},
		"edited":           {section: "diff --git a/x b/x\nindex 1..2\n--- a/x\n+++ b/x\n@@ -1 +1 @@\nrename to evil\n", old: "x", new: "x"},
		"deleted":          {section: "diff --git a/x b/x\ndeleted file mode 100644\n--- a/x\n+++ /dev/null\n@@ -1 +0,0 @@\n", old: "x", new: "x"},
		"nothing says it":  {section: header, old: "plan b/x.txt b/plan", new: "y.txt", all: guesses},
		"only in the text": {section: header + "@@ -1 +1 @@\n+++ b/evil\n", old: "plan b/x.txt b/plan", new: "y.txt", all: guesses},
		"nothing":          {},
	} {
		names := hunks.SectionNames(tc.section)
		if names.Old != tc.old || names.New != tc.new || tc.all == nil && names.Also != nil || !sameSet(names.All(), tc.all) {
			t.Errorf("%s: %+v, want %q and %q, all of %q", name, names, tc.old, tc.new, tc.all)
		}
		requireFilesAgree(t, tc.section, names)
	}
}

func requireFilesAgree(t *testing.T, section string, names hunks.Names) {
	t.Helper()
	files, want := hunks.Files(section), 1
	if section == "" {
		want = 0
	}
	if len(files) != want {
		t.Errorf("%d files, want %d, in\n%s", len(files), want, section)
	}
	for i := range files {
		file := &files[i]
		if got := (hunks.Names{Old: file.OldPath, New: file.Path, Also: file.Also}); !reflect.DeepEqual(got, names) {
			t.Errorf("Files says %+v, and SectionNames %+v of\n%s", got, names, section)
		}
	}
}

// sameSet compares with the names that a case spells out.
func sameSet(got, want []string) bool {
	if want == nil {
		return true
	}
	got, want = slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(want))
	return slices.Equal(got, want)
}

func TestParseQuotedPaths(t *testing.T) {
	t.Parallel()
	diff := "diff --git \"a/h\\303\\251llo.txt\" \"b/h\\303\\251llo.txt\"\n" +
		"--- \"a/h\\303\\251llo.txt\"\n" +
		"+++ \"b/h\\303\\251llo.txt\"\n" +
		"@@ -1,2 +1,2 @@\n" +
		"-old\n" +
		"+new\n"
	got := hunks.Parse(diff)
	if len(got) != 2 {
		t.Fatalf("hunks = %v, want two rows", got)
	}
	for _, h := range got {
		if h.File != "héllo.txt" {
			t.Errorf("row file = %q, want the unquoted path", h.File)
		}
	}
	if !hunks.Indexed(got, "héllo.txt") {
		t.Error("quoted path is not indexed by its unquoted name")
	}
}

func TestUnquotePath(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ in, want string }{
		{"plain.txt", "plain.txt"},
		{`"spaced name.txt"`, "spaced name.txt"},
		{`"h\303\251llo"`, "héllo"},
		{`"bad\q"`, `bad\q`},
		{`""`, ""},
		{`"`, `"`},
	} {
		if got := hunks.UnquotePath(tt.in); got != tt.want {
			t.Errorf("UnquotePath(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}
