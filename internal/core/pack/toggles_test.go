package pack

import (
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stainless-code/verdict/internal/core"
)

func toggleFixture(t *testing.T) []Origin {
	t.Helper()
	return []Origin{
		{Layer: LayerBuiltin, Source: "builtin", Pack: loadFixture(t, ruleFixture("verdict/builtin", "", "core body\n"))},
		{Layer: LayerBuiltin, Source: "builtin:go", Pack: togglePack(t, "verdict/go", "go", "go-rule")},
		{Layer: LayerBuiltin, Source: "builtin:rust", Pack: togglePack(t, "verdict/rust", "rust", "rust-rule")},
		{Layer: LayerRepo, Source: RepoPacksDir + "/acme", Pack: togglePack(t, "acme/repo", "go", "go-rule")},
	}
}

func TestApplyTogglesMergeBuiltinOff(t *testing.T) {
	t.Parallel()
	off := false
	got := ApplyToggles(toggleFixture(t), Toggles{MergeBuiltin: &off})
	if names := originNames(got.Origins); !slices.Equal(names, []string{"acme/repo"}) {
		t.Fatalf("origins = %v, want the repo pack alone", names)
	}
	if !slices.Equal(got.Applied, []string{"builtin:off"}) {
		t.Errorf("applied = %v, want [builtin:off]", got.Applied)
	}
}

func TestApplyTogglesPackNamesAndSlugs(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"verdict/go", "go"} {
		got := ApplyToggles(toggleFixture(t), Toggles{DisablePacks: []string{id}})
		if names := originNames(got.Origins); !slices.Equal(names, []string{"verdict/builtin", "verdict/rust", "acme/repo"}) {
			t.Errorf("disable %q origins = %v", id, names)
		}
		if !slices.Equal(got.Applied, []string{"pack:verdict/go"}) {
			t.Errorf("disable %q applied = %v", id, got.Applied)
		}
	}
}

func TestApplyTogglesLensAndRule(t *testing.T) {
	t.Parallel()
	lensOff := ApplyToggles(toggleFixture(t), Toggles{DisableLenses: []string{"go"}})
	if got := lensIDsOfOrigin(lensOff.Origins, "verdict/go"); len(got) != 0 {
		t.Errorf("go lenses = %v, want none", got)
	}
	if got := ruleIDsOfOrigin(lensOff.Origins, "verdict/go"); !slices.Equal(got, []string{"go-rule"}) {
		t.Errorf("go rules = %v, want the rule kept", got)
	}
	ruleOff := ApplyToggles(toggleFixture(t), Toggles{DisableRules: []string{"rust-rule"}})
	if got := ruleIDsOfOrigin(ruleOff.Origins, "verdict/rust"); len(got) != 0 {
		t.Errorf("rust rules = %v, want none", got)
	}
	if !slices.Equal(ruleOff.Applied, []string{"rule:rust-rule"}) {
		t.Errorf("applied = %v, want [rule:rust-rule]", ruleOff.Applied)
	}
}

func TestApplyTogglesDropsEmptiedPack(t *testing.T) {
	t.Parallel()
	origins := []Origin{{Layer: LayerBuiltin, Source: "builtin:sql", Pack: togglePack(t, "verdict/sql", "sql", "")}}
	got := ApplyToggles(origins, Toggles{DisableLenses: []string{"sql"}})
	if len(got.Origins) != 0 {
		t.Fatalf("origins = %v, want the emptied pack dropped", originNames(got.Origins))
	}
}

func TestApplyTogglesWarnsOnUnknownIDs(t *testing.T) {
	t.Parallel()
	got := ApplyToggles(toggleFixture(t), Toggles{
		DisablePacks:  []string{"verdict/absent"},
		DisableRules:  []string{"absent-rule"},
		DisableLenses: []string{"absent-lens"},
	})
	if len(got.Applied) != 0 {
		t.Errorf("applied = %v, want nothing", got.Applied)
	}
	want := []string{
		`pack toggle "absent-lens" names no builtin lens — ignored`,
		`pack toggle "verdict/absent" names no builtin pack — ignored`,
		`pack toggle "absent-rule" names no builtin rule — ignored`,
	}
	if !slices.Equal(got.Warnings, want) {
		t.Errorf("warnings = %v, want %v", got.Warnings, want)
	}
}

func TestApplyTogglesCopiesTheLoadedTree(t *testing.T) {
	t.Parallel()
	origins := toggleFixture(t)
	ApplyToggles(origins, Toggles{DisablePacks: []string{"verdict/go", "go"}})
	if got := ruleIDsOfOrigin(origins, "verdict/go"); !slices.Equal(got, []string{"go-rule"}) {
		t.Errorf("input rules = %v, want the input untouched", got)
	}
}

func TestTogglesFromConfig(t *testing.T) {
	t.Parallel()
	if got := TogglesFromConfig(nil); got.MergeBuiltin != nil || len(got.DisablePacks) != 0 {
		t.Errorf("nil config toggles = %+v, want zero", got)
	}
	cfg := &core.Config{Packs: &core.ConfigPacks{
		DisablePacks: []string{"verdict/shell"}, DisableLenses: []string{"go"}, DisableRules: []string{"sec-ssrf"},
	}}
	got := TogglesFromConfig(cfg)
	if !slices.Equal(got.DisablePacks, []string{"verdict/shell"}) ||
		!slices.Equal(got.DisableLenses, []string{"go"}) ||
		!slices.Equal(got.DisableRules, []string{"sec-ssrf"}) {
		t.Errorf("toggles = %+v", got)
	}
}

func togglePack(t *testing.T, name, lens, rule string) *Pack {
	t.Helper()
	manifest := `{"schema_version":"1","name":"` + name + `","version":"1.0.0",` +
		`"severity":{"important":"important"},"lenses":[{"id":"` + lens + `"}]`
	files := fstest.MapFS{
		"lenses/" + lens + ".md": {Data: []byte("body\n")},
	}
	if rule != "" {
		manifest += `,"rules":[{"id":"` + rule + `","severity":"important","globs":["**/*` + lens + `"]}]`
		files["rules/"+rule+".md"] = &fstest.MapFile{Data: []byte("rule body\n")}
	}
	files["pack.json"] = &fstest.MapFile{Data: []byte(manifest + "}")}
	return loadFixture(t, files)
}

func originNames(origins []Origin) []string {
	out := make([]string, 0, len(origins))
	for _, origin := range origins {
		if origin.Pack != nil {
			out = append(out, origin.Pack.Name)
		}
	}
	return out
}

func packNamed(origins []Origin, name string) *Pack {
	for _, origin := range origins {
		if origin.Pack != nil && origin.Pack.Name == name {
			return origin.Pack
		}
	}
	return nil
}

func lensIDsOfOrigin(origins []Origin, name string) []string {
	p := packNamed(origins, name)
	if p == nil {
		return nil
	}
	return lensIDsOf(p)
}

func ruleIDsOfOrigin(origins []Origin, name string) []string {
	p := packNamed(origins, name)
	if p == nil {
		return nil
	}
	return ruleIDsOf(p)
}

func TestUnmatchedToggleWarningHasNoTypo(t *testing.T) {
	t.Parallel()
	got := ApplyToggles(toggleFixture(t), Toggles{DisablePacks: []string{"verdict/nope"}})
	if len(got.Warnings) != 1 || !strings.Contains(got.Warnings[0], `"verdict/nope" names no builtin pack`) {
		t.Fatalf("warnings = %v", got.Warnings)
	}
}
