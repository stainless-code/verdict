package config

import (
	"path/filepath"
	"testing"
)

const bundleNameMsg = "bundle name must be one path element (a PR number or fetch-local name), not a path"

func TestBundleDirRefusesNonElementNames(t *testing.T) {
	for _, name := range []string{
		"",
		".",
		"..",
		"../escaped",
		"a/b",
		`a\b`,
		"7/",
		"./7",
		"7/.",
		"a\x00b",
		"a\nb",
		"a\x7fb",
		"a:b",
		"C:x",
		"C:",
		"7.",
		"7 ",
		".. ",
		"NUL",
		"CON",
		"PRN",
		"AUX",
		"COM1",
		"LPT9",
		"nul.txt",
		"Com1",
		"CON.",
	} {
		t.Run(name, func(t *testing.T) { assertBundleDirRefused(t, name) })
	}
}

func assertBundleDirRefused(t *testing.T, name string) {
	t.Helper()
	dir, ref := BundleDir("", name)
	if dir != "" {
		t.Fatalf("BundleDir(%q) = %q; want no directory beside a refusal", name, dir)
	}
	if ref == nil {
		t.Fatalf("BundleDir(%q) answered; want a refusal", name)
	}
	if ref.Code != CodeBadBundleName || ref.Message != bundleNameMsg {
		t.Fatalf("BundleDir(%q) refused %s: %q; want %s: %q",
			name, ref.Code, ref.Message, CodeBadBundleName, bundleNameMsg)
	}
}

func TestBundleDirResolvesElementNames(t *testing.T) {
	for _, tc := range []struct{ name, bundle, root, want string }{
		{name: "pr number", bundle: "7", want: ".verdict/state/7"},
		{name: "fetch-local slug", bundle: "local-tidy", want: ".verdict/state/local-tidy"},
		{name: "corpus slug", bundle: "corpus-1", want: ".verdict/state/corpus-1"},
		{name: "backtest run", bundle: "bt-2-tidy", want: ".verdict/state/bt-2-tidy"},
		{name: "bare slug", bundle: "tidy-fix", want: ".verdict/state/tidy-fix"},
		{name: "rooted", bundle: "7", root: "/repo", want: "/repo/.verdict/state/7"},
	} {
		t.Run(tc.name, func(t *testing.T) { assertBundleDirResolves(t, tc.root, tc.bundle, tc.want) })
	}
}

func assertBundleDirResolves(t *testing.T, root, bundle, want string) {
	t.Helper()
	dir, ref := BundleDir(root, bundle)
	if ref != nil {
		t.Fatalf("BundleDir(%q, %q) refused: %v", root, bundle, ref)
	}
	if got := filepath.ToSlash(dir); got != want {
		t.Fatalf("BundleDir(%q, %q) = %q; want %q", root, bundle, got, want)
	}
}
