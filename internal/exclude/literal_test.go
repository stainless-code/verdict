package exclude

import "testing"

func TestLiteralPathMatchesExactlyThatPath(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, path, pattern, lookalike string
	}{
		{name: "class", path: "app/[id]/page.tsx", pattern: `app/\[id\]/page.tsx`, lookalike: "app/i/page.tsx"},
		{name: "star", path: "docs/*.md", pattern: `docs/\*.md`, lookalike: "docs/readme.md"},
		{name: "question", path: "a?b.txt", pattern: `a\?b.txt`, lookalike: "axb.txt"},
		{name: "backslash", path: `a\b.txt`, pattern: `a\\b.txt`, lookalike: "a/b.txt"},
		{name: "space", path: "my dir/a.go", pattern: "my dir/a.go", lookalike: "myxdir/a.go"},
		{name: "quote", path: "it's/a.go", pattern: "it's/a.go", lookalike: "itxa.go"},
		{name: "leading bang", path: "!notes.md", pattern: `\!notes.md`, lookalike: "notes.md"},
		{name: "leading hash", path: "#hash.txt", pattern: `\#hash.txt`, lookalike: "hash.txt"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertLiteralPath(t, tc.path, tc.pattern, tc.lookalike)
		})
	}
}

func assertLiteralPath(t *testing.T, path, pattern, lookalike string) {
	t.Helper()
	if got := LiteralPath(path); got != pattern {
		t.Fatalf("LiteralPath(%q) = %q, want %q", path, got, pattern)
	}
	if !Match(pattern, path) {
		t.Errorf("Match(%q, %q) = false; want the escaped pattern to hit its own path", pattern, path)
	}
	if Match(pattern, lookalike) {
		t.Errorf("Match(%q, %q) = true; want the escaped pattern to miss the lookalike", pattern, lookalike)
	}
}

func TestLiteralPathSurvivesParseIgnore(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"!notes.md", "#hash.txt"} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			assertIgnoreLineIsARule(t, path)
		})
	}
}

func assertIgnoreLineIsARule(t *testing.T, path string) {
	t.Helper()
	line := LiteralPath(path)
	rules, err := ParseIgnore([]byte(line+"\n"), "ignore")
	if err != nil {
		t.Fatalf("ParseIgnore refused the escaped line %q: %v", line, err)
	}
	if len(rules) != 1 || rules[0].Negate {
		t.Fatalf("rules from %q = %+v; want one non-negated rule", line, rules)
	}
	if _, excluded := Excluded(rules, path, ""); !excluded {
		t.Errorf("Excluded(%q) = false; want the escaped rule to exclude it", path)
	}
}
