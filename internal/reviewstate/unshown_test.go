package reviewstate_test

import (
	"slices"
	"testing"

	"github.com/stainless-code/verdict/internal/reviewstate"
)

func TestUnshownIn(t *testing.T) {
	const (
		pointer = "version https://git-lfs.github.com/spec/v1\n"
		head    = "diff --git a/deploy.sh b/deploy.sh\nindex 1..2 100644\n--- a/deploy.sh\n+++ b/deploy.sh\n"
		text    = "diff --git a/a.go b/a.go\nindex 1..2 100644\n--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-a\n+b\n"
	)
	for name, tc := range map[string]struct {
		diff string
		want []string
	}{
		"text":                {diff: text},
		"a new pointer":       {diff: text + head + "@@ -0,0 +1,3 @@\n+" + pointer + "+oid sha256:1\n+size 1\n", want: []string{"deploy.sh"}},
		"a changed pointer":   {diff: head + "@@ -1,3 +1,3 @@\n " + pointer + "-oid sha256:1\n+oid sha256:2\n size 1\n", want: []string{"deploy.sh"}},
		"text made a pointer": {diff: head + "@@ -1 +1,3 @@\n-rm x\n+" + pointer + "+oid sha256:1\n+size 1\n", want: []string{"deploy.sh"}},
		"a pointer made text": {diff: head + "@@ -1,3 +1 @@\n-" + pointer + "-oid sha256:1\n-size 1\n+rm x\n"},
		"text about pointers": {diff: head + "@@ -1 +1,2 @@\n # Pointers\n+" + pointer},
		"text about binaries": {diff: head + "@@ -1 +1,2 @@\n # Files\n+Binary files a and b differ\n"},
		"binary files": {
			diff: "diff --git a/z.png b/z.png\nnew file mode 100644\nindex 0..1\nBinary files /dev/null and b/z.png differ\n" +
				"diff --git a/b.png b/b.png\nindex 1..2 100644\nGIT binary patch\nliteral 1\n",
			want: []string{"b.png", "z.png"},
		},
	} {
		if got := reviewstate.UnshownIn(tc.diff); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}
