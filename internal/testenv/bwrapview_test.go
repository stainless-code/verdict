package testenv

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestOwnViewKeepsOnlyWhatLiesAtOrBelowBase proves the rest of a rebuilt
// temporary directory is dropped, and nothing under base: an entry bound back
// there still fails an exact comparison.
func TestOwnViewKeepsOnlyWhatLiesAtOrBelowBase(t *testing.T) {
	t.Parallel()
	base := filepath.FromSlash("/t/x/home")
	argv := strings.Fields("bwrap --ro-bind / / --tmpfs /t --ro-bind-try /t/other /t/other --dir /t/x " +
		"--dir /t/x/home --ro-bind-try /t/x/home/left /t/x/home/left --dev /dev --tmpfs /tmp " +
		"--remount-ro /t --unshare-net --")
	for i := range argv {
		argv[i] = filepath.FromSlash(argv[i])
	}
	for _, tc := range []struct{ base, want string }{
		{base: base, want: "bwrap --ro-bind / / --tmpfs /t/x/home --ro-bind-try /t/x/home/left /t/x/home/left " +
			"--dev /dev --tmpfs /tmp --remount-ro /t/x/home --unshare-net --"},
		{base: "", want: "bwrap --ro-bind / / --dev /dev --tmpfs /tmp --unshare-net --"},
	} {
		want := strings.Fields(tc.want)
		for i := range want {
			want[i] = filepath.FromSlash(want[i])
		}
		if got := OwnView(argv, tc.base); !slices.Equal(got, want) {
			t.Errorf("OwnView(%q) = %q, want %q", tc.base, got, want)
		}
	}
}
