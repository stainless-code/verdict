package pack

import (
	"slices"
	"strings"
	"testing"

	skillfs "github.com/stainless-code/verdict"
)

var shippedLanguagePacks = []string{
	"verdict/builtin", "verdict/dockerfile", "verdict/github-workflows",
	"verdict/go", "verdict/java", "verdict/python", "verdict/react",
	"verdict/rust", "verdict/security", "verdict/shell", "verdict/sql",
	"verdict/terraform", "verdict/ts-js",
}

func TestBuiltinOriginsShipsCoreAndLanguagePacks(t *testing.T) {
	t.Parallel()
	origins, ref := BuiltinOrigins(skillfs.FS)
	if ref != nil {
		t.Fatalf("BuiltinOrigins: %s: %s", ref.Code, ref.Message)
	}
	names := make([]string, 0, len(origins))
	for _, origin := range origins {
		if origin.Layer != LayerBuiltin {
			t.Errorf("%s loaded at layer %q, want builtin", origin.Pack.Name, origin.Layer)
		}
		names = append(names, origin.Pack.Name)
	}
	if !slices.Equal(names, shippedLanguagePacks) {
		t.Fatalf("builtin packs = %v, want %v", names, shippedLanguagePacks)
	}
	if got, want := origins[0].Source, "builtin"; got != want {
		t.Errorf("core source = %q, want %q", got, want)
	}
	if got, want := origins[1].Source, "builtin:dockerfile"; got != want {
		t.Errorf("language source = %q, want %q", got, want)
	}
}

func TestShippedPacksDispatchRepresentativeFiles(t *testing.T) {
	t.Parallel()
	set := shippedSet(t)
	cases := []struct {
		path  string
		lens  string
		rules []string
	}{
		{"cmd/verdict/main.go", "go", []string{"go-context-lifecycle", "go-shared-state"}},
		{"apps/web/src/App.tsx", "react", []string{"react-effect-cleanup", "react-dangerous-html"}},
		{"apps/web/src/api/client.ts", "ts-js", []string{"ts-js-floating-async"}},
		{"services/api/worker.py", "python", []string{"python-mutable-default"}},
		{"crates/core/src/lib.rs", "rust", []string{"rust-lock-across-await"}},
		{"src/main/java/acme/Service.java", "java", []string{"java-shared-state"}},
		{"db/migrations/001_init.sql", "sql", []string{"sql-destructive-ddl"}},
		{"infra/main.tf", "terraform", []string{"tf-wildcard-iam"}},
		{".github/workflows/ci.yml", "github-workflows", []string{"gha-script-injection"}},
		{"Dockerfile", "dockerfile", []string{"docker-root-runtime"}},
		{"scripts/deploy.sh", "shell", []string{"sh-unquoted-expansion"}},
		{"services/api/auth/session.go", "security", []string{"sec-broken-authz", "sec-ssrf"}},
	}
	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			t.Parallel()
			requireOffered(t, set, tc.path, tc.lens)
			requireRules(t, set, tc.path, tc.rules)
		})
	}
}

func TestShippedPacksStayOutOfUnrelatedDiffs(t *testing.T) {
	t.Parallel()
	set := shippedSet(t)
	if got, want := offeredIDs(set, "docs/guide.md"), "api-contract,perf,test"; got != want {
		t.Errorf("docs lenses = %q, want %q", got, want)
	}
	if got := set.RulesFor([]string{"docs/guide.md"}); len(got) != 0 {
		t.Errorf("docs rules = %v, want none", ruleIDs(got))
	}
	if got, want := offeredIDs(set, "Dockerfile"), "api-contract,dockerfile,perf,test"; got != want {
		t.Errorf("Dockerfile lenses = %q, want %q", got, want)
	}
	requireReactScoped(t, set)
}

func requireReactScoped(t *testing.T, set *Set) {
	t.Helper()
	if got, want := offeredIDs(set, "src/api/client.ts"), "api-contract,perf,security,test,ts-js"; got != want {
		t.Errorf("TypeScript lenses = %q, want %q", got, want)
	}
	if got, want := offeredIDs(set, "src/App.tsx"), "api-contract,perf,react,security,test,ts-js"; got != want {
		t.Errorf("TSX lenses = %q, want %q", got, want)
	}
	for _, id := range ruleIDs(set.RulesFor([]string{"src/api/client.ts"})) {
		if strings.HasPrefix(id, "react-") {
			t.Errorf("React rule %s reached a backend TypeScript path", id)
		}
	}
}

func TestSetNoteForCarriesOnlyOfferedLenses(t *testing.T) {
	t.Parallel()
	set := shippedSet(t)
	note := set.NoteFor([]string{"cmd/verdict/main.go"})
	for _, want := range []string{"# lens api-contract", "# lens go", "# lens security"} {
		if !strings.Contains(note, want) {
			t.Errorf("NoteFor lacks %q for a Go diff:\n%s", want, note)
		}
	}
	for _, unwanted := range []string{"# lens rust", "# lens python", "# lens react", "# lens terraform", "verdict/rust@"} {
		if strings.Contains(note, unwanted) {
			t.Errorf("NoteFor carried %q for a Go-only diff", unwanted)
		}
	}
	if !strings.Contains(set.Note(), "# lens rust") {
		t.Error("Note() no longer renders every loaded lens")
	}
}

func TestNoteForAnEmptyFileListKeepsOnlyAlwaysOfferedLenses(t *testing.T) {
	t.Parallel()
	set := shippedSet(t)
	for _, files := range [][]string{nil, {}} {
		requireOnlyCoreLenses(t, set.NoteFor(files))
	}
}

func requireOnlyCoreLenses(t *testing.T, note string) {
	t.Helper()
	for _, want := range []string{"# lens api-contract", "# lens perf", "# lens test"} {
		if !strings.Contains(note, want) {
			t.Errorf("note lacks the always-offered %q: %s", want, note)
		}
	}
	for _, unwanted := range []string{"# lens go", "# lens rust", "# lens security", "verdict/go@"} {
		if strings.Contains(note, unwanted) {
			t.Errorf("note carried %q for an empty diff", unwanted)
		}
	}
}

func shippedSet(t *testing.T) *Set {
	t.Helper()
	origins, ref := BuiltinOrigins(skillfs.FS)
	if ref != nil {
		t.Fatalf("BuiltinOrigins: %s: %s", ref.Code, ref.Message)
	}
	set, ref := Merge(origins)
	if ref != nil {
		t.Fatalf("Merge: %s: %s", ref.Code, ref.Message)
	}
	return set
}

func requireOffered(t *testing.T, set *Set, path, lens string) {
	t.Helper()
	offered := set.Offered([]string{path})
	for i := range offered {
		if offered[i].ID != lens {
			continue
		}
		if want := "verdict/" + lens; offered[i].Pack != want {
			t.Errorf("lens %s won by %q, want %q", lens, offered[i].Pack, want)
		}
		return
	}
	t.Errorf("no %s lens offered for %s (offered %s)", lens, path, offeredIDs(set, path))
}

func requireRules(t *testing.T, set *Set, path string, want []string) {
	t.Helper()
	got := ruleIDs(set.RulesFor([]string{path}))
	for _, id := range want {
		if !slices.Contains(got, id) {
			t.Errorf("rule %s not selected for %s (selected %v)", id, path, got)
		}
	}
}

func offeredIDs(set *Set, path string) string {
	offered := set.Offered([]string{path})
	ids := make([]string, len(offered))
	for i := range offered {
		ids[i] = offered[i].ID
	}
	return strings.Join(ids, ",")
}

func ruleIDs(rules []Rule) []string {
	ids := make([]string, len(rules))
	for i := range rules {
		ids[i] = rules[i].ID
	}
	return ids
}
