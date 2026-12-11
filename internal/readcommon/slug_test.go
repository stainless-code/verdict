package readcommon_test

import (
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/readcommon"
)

func TestSlugify(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", 70)
	tests := []struct {
		name, in, want string
	}{
		{"words", "Hello, World!", "hello-world"},
		{"dash run collapses", "a.-b", "a-b"},
		{"dash after a slug byte", "a-b c", "a-b-c"},
		{"surrounding dashes trimmed", "--Foo--Bar--", "foo-bar"},
		{"underscore is not a slug byte", "a_b", "a-b"},
		{"range edges", "a0z9", "a0z9"},
		{"only separators", "--", ""},
		{"empty", "", ""},
		{"non-ASCII bytes do not lowercase", "Ünïcode", "n-code"},
		{"cap keeps 65 bytes", long, long[:65]},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := readcommon.Slugify(tc.in); got != tc.want {
				t.Errorf("Slugify(%q) = %q; want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestShortSHA(t *testing.T) {
	t.Parallel()
	tests := []struct{ name, in, want string }{
		{"full sha", "0123456789abcdef0123456789abcdef01234567", "0123456"},
		{"eight", "01234567", "0123456"},
		{"exactly seven", "0123456", "0123456"},
		{"short", "abc", "abc"},
		{"empty", "", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := readcommon.ShortSHA(tc.in); got != tc.want {
				t.Errorf("ShortSHA(%q) = %q; want %q", tc.in, got, tc.want)
			}
		})
	}
}
