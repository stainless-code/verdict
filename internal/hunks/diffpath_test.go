package hunks_test

import (
	"testing"

	"github.com/stainless-code/verdict/internal/hunks"
)

func TestHeaderPaths(t *testing.T) {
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
		{"greedy b-side", "diff --git a/aa b/bb b/b", "aa b/bb", "b"},
		{"single unquoted token", "diff --git a/x", "x", ""},
		{"empty quoted b-side", `diff --git "a/x" ""`, "x", ""},
		{"not a header", "--- a/x", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			oldPath, newPath := hunks.HeaderPaths(tt.header)
			if oldPath != tt.old || newPath != tt.new {
				t.Errorf("HeaderPaths(%q) = %q, %q; want %q, %q", tt.header, oldPath, newPath, tt.old, tt.new)
			}
		})
	}
}

func TestSectionPathsReadsARenameFromItsOwnLines(t *testing.T) {
	t.Parallel()
	const header = "diff --git a/plan b/x.txt b/plan b/y.txt\nsimilarity index 90%\n"
	for name, tc := range map[string]struct{ section, old, new string }{
		"rename":  {header + "rename from plan b/x.txt\nrename to plan b/y.txt\n", "plan b/x.txt", "plan b/y.txt"},
		"copy":    {header + "copy from plan b/x.txt\ncopy to plan b/y.txt\n--- a/plan b/x.txt\t\n", "plan b/x.txt", "plan b/y.txt"},
		"quoted":  {header + "rename from \"h\\303\\251\"\nrename to z\n@@ -1 +1 @@\n", "hé", "z"},
		"edited":  {"diff --git a/x b/x\nindex 1..2\n--- a/x\n+++ b/x\n@@ -1 +1 @@\nrename to evil\n", "x", "x"},
		"nothing": {"", "", ""},
	} {
		if from, to := hunks.SectionPaths(tc.section); from != tc.old || to != tc.new {
			t.Errorf("%s: %q, %q; want %q, %q", name, from, to, tc.old, tc.new)
		}
	}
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
