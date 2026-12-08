package childenv

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestSettle(t *testing.T) {
	// Absolute on whichever system runs the test.
	root := t.TempDir()
	own, account := filepath.Join(root, "own"), filepath.Join(root, "account")
	for _, tc := range []settleCase{
		{"an absolute HOME is kept", "linux", []string{"HOME=" + own, "A=1"}, []string{"HOME=" + own, "A=1"}},
		{"an unset HOME is the account's", "linux", []string{"A=1"}, []string{"A=1", "HOME=" + account}},
		{"an empty HOME is the account's", "darwin", []string{"HOME=", "A=1"}, []string{"A=1", "HOME=" + account}},
		{"a relative HOME is replaced", "linux", []string{"HOME=rel", "A=1"}, []string{"A=1", "HOME=" + account}},
		{"the last HOME decides", "linux", []string{"HOME=" + own, "HOME=."}, []string{"HOME=" + account}},
		{
			"relative XDG directories are dropped", "linux",
			[]string{
				"HOME=" + own, "XDG_CONFIG_HOME=.", "XDG_CACHE_HOME=c", "XDG_DATA_HOME=d", "XDG_STATE_HOME=s",
			},
			[]string{"HOME=" + own},
		},
		{
			"relative tool config and login directories are dropped", "linux",
			[]string{
				"HOME=" + own, "GH_CONFIG_DIR=.config/gh", "GLAB_CONFIG_DIR=g", "CODEX_HOME=.codex",
				"CLAUDE_CONFIG_DIR=c", "OPENCLAW_OAUTH_DIR=o", "GIT_CONFIG_GLOBAL=.gitconfig",
				"KUBECONFIG=" + own + string(filepath.ListSeparator) + "k", "A=rel",
			},
			[]string{"HOME=" + own, "A=rel"},
		},
		{
			"absolute tool config directories are kept", "linux",
			[]string{"HOME=" + own, "GH_CONFIG_DIR=" + own, "KUBECONFIG=" + own + string(filepath.ListSeparator) + account},
			[]string{"HOME=" + own, "GH_CONFIG_DIR=" + own, "KUBECONFIG=" + own + string(filepath.ListSeparator) + account},
		},
		{
			"absolute and empty XDG directories are kept", "linux",
			[]string{"HOME=" + own, "XDG_CONFIG_HOME=" + own, "XDG_CACHE_HOME="},
			[]string{"HOME=" + own, "XDG_CONFIG_HOME=" + own, "XDG_CACHE_HOME="},
		},
		{
			"Windows needs no HOME beside USERPROFILE", "windows",
			[]string{"UserProfile=" + own},
			[]string{"UserProfile=" + own},
		},
		{
			"Windows replaces a relative HOME", "windows",
			[]string{"Home=rel", "USERPROFILE=" + own},
			[]string{"USERPROFILE=" + own, "HOME=" + account},
		},
		{
			"Windows with a relative USERPROFILE", "windows",
			[]string{"USERPROFILE=rel"},
			[]string{"USERPROFILE=rel", "HOME=" + account},
		},
		{
			"USERPROFILE counts on Windows alone", "linux",
			[]string{"USERPROFILE=" + own},
			[]string{"USERPROFILE=" + own, "HOME=" + account},
		},
	} {
		t.Run(tc.name, func(t *testing.T) { assertSettles(t, &tc, account) })
	}
}

type settleCase struct {
	name, goos string
	env, want  []string
}

func assertSettles(t *testing.T, tc *settleCase, account string) {
	t.Helper()
	given := slices.Clone(tc.env)
	got, changed, err := settle(tc.env, tc.goos, func() string { return account })
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, tc.want) {
		t.Errorf("env = %q, want %q", got, tc.want)
	}
	if changed == slices.Equal(given, tc.want) {
		t.Errorf("changed = %v for %q -> %q", changed, given, got)
	}
	if !slices.Equal(tc.env, given) {
		t.Errorf("the caller's environment was edited: %q", tc.env)
	}
}

func TestSettleRefusesWithNoHomeToGive(t *testing.T) {
	const tail = ", and the user database names no home directory for this account, " +
		"so nothing is started: set HOME to your home directory"
	for _, tc := range []struct {
		account, want string
		env           []string
	}{
		{"", "HOME is unset" + tail, nil},
		{"", `HOME "rel" is not an absolute path` + tail, []string{"HOME=rel"}},
		{"relative", "HOME is unset" + tail, nil},
	} {
		_, _, err := settle(tc.env, "linux", func() string { return tc.account })
		if err == nil || err.Error() != tc.want {
			t.Errorf("settle(%q, account %q) error = %v, want %q", tc.env, tc.account, err, tc.want)
		}
	}
}
