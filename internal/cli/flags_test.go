package cli_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/cli"
)

func TestStripGlobalToggles(t *testing.T) {
	rest, g := mustStrip(t, []string{
		"--compact", "--no-footer", "--overview",
		"--no-diagram-structural", "--diagram-anchored", "--logo", "--no-json",
		"--no-attribution", "--fix-prompt", "record", "acme/app", "local-x",
	})
	if len(rest) != 3 || rest[0] != "record" {
		t.Fatalf("rest = %v", rest)
	}
	checkForce(t, "compact", g.CompactForce, cli.FlagOn)
	checkForce(t, "footer", g.PublishFooterForce, cli.FlagOff)
	checkForce(t, "overview", g.PublishOverviewForce, cli.FlagOn)
	checkForce(t, "structural", g.DiagramsStructuralForce, cli.FlagOff)
	checkForce(t, "anchored", g.DiagramsAnchoredForce, cli.FlagOn)
	checkForce(t, "logo", g.PublishLogoForce, cli.FlagOn)
	checkForce(t, "output", g.OutputForce, "text")
	checkForce(t, "attribution", g.PublishAttributionForce, "off")
	checkForce(t, "fix prompt", g.PublishFixPromptForce, cli.FlagOn)
}

func TestStripGlobalLeavesLoopsFixPrompt(t *testing.T) {
	rest, g := mustStrip(t, []string{"--compact", "loop", "acme/app", "--agent", "claude", "--fix-prompt", "fix.md"})
	want := []string{"loop", "acme/app", "--agent", "claude", "--fix-prompt", "fix.md"}
	if strings.Join(rest, " ") != strings.Join(want, " ") {
		t.Fatalf("rest = %q, want %q", rest, want)
	}
	checkForce(t, "fix prompt", g.PublishFixPromptForce, "")
	checkForce(t, "compact", g.CompactForce, cli.FlagOn)
	rest, g = mustStrip(t, []string{"record", "acme/app", "local-x", "--fix-prompt"})
	if len(rest) != 3 {
		t.Fatalf("record rest = %q, want the toggle stripped", rest)
	}
	checkForce(t, "record fix prompt", g.PublishFixPromptForce, cli.FlagOn)
}

func checkForce(t *testing.T, name, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %q; want %q", name, got, want)
	}
}

func TestStripGlobalValues(t *testing.T) {
	rest, g := mustStrip(t, []string{
		"--color", "never", "--attribution=full", "--logo-url", "https://x/y.png",
		"--attribution-text", "hi", "--copyright=c", "record",
	})
	if len(rest) != 1 || rest[0] != "record" {
		t.Fatalf("rest = %v", rest)
	}
	checkForce(t, "color", g.ColorForce, "never")
	checkForce(t, "attribution", g.PublishAttributionForce, "full")
	checkSetValue(t, "logo-url", g.PublishLogoURLForce, g.PublishLogoURLSet, "https://x/y.png")
	checkSetValue(t, "attribution-text", g.PublishAttributionText, g.PublishAttributionTextSet, "hi")
	checkSetValue(t, "copyright", g.PublishCopyright, g.PublishCopyrightSet, "c")
}

func checkSetValue(t *testing.T, name, got string, set bool, want string) {
	t.Helper()
	if got != want || !set {
		t.Errorf("%s = %q %v; want %q true", name, got, set, want)
	}
}

func mustStrip(t *testing.T, args []string) ([]string, *cli.GlobalForces) {
	t.Helper()
	rest, g, uerr, ref := cli.StripGlobal(args)
	if uerr != nil || ref != nil {
		t.Fatalf("unexpected error: %v %v", uerr, ref)
	}
	return rest, g
}

func TestStripGlobalBareAttribution(t *testing.T) {
	_, g, uerr, ref := cli.StripGlobal([]string{"--attribution", "record"})
	if uerr != nil || ref != nil {
		t.Fatalf("unexpected error: %v %v", uerr, ref)
	}
	if g.PublishAttributionForce != "product" {
		t.Errorf("attribution = %q", g.PublishAttributionForce)
	}
	_, g, uerr, ref = cli.StripGlobal([]string{"--attribution"})
	if uerr != nil || ref != nil {
		t.Fatalf("unexpected error: %v %v", uerr, ref)
	}
	if g.PublishAttributionForce != "product" {
		t.Errorf("attribution = %q", g.PublishAttributionForce)
	}
}

func TestStripGlobalMissingValue(t *testing.T) {
	cases := []struct {
		name string
		want string
		flag string
	}{
		{"color", "--color needs a value (want auto|always|never)", "--color"},
		{"logo-url", "--logo-url needs a value (want <url>)", "--logo-url"},
		{"attribution-text", "--attribution-text needs a value (want <text>)", "--attribution-text"},
		{"copyright", "--copyright needs a value (want <text>)", "--copyright"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			checkMissingValue(t, tc.flag, tc.want)
		})
	}
}

func checkMissingValue(t *testing.T, flag, want string) {
	t.Helper()
	_, _, uerr, ref := cli.StripGlobal([]string{"record", flag})
	if ref != nil {
		t.Fatalf("%s: refusal %v; want a usage error", flag, ref)
	}
	if uerr == nil {
		t.Fatalf("%s: no usage error", flag)
	}
	if uerr.Message != want {
		t.Errorf("%s = %q; want %q", flag, uerr.Message, want)
	}
	if strings.Contains(uerr.Message, "unknown flag") {
		t.Errorf("%s: a known flag must not read as unknown: %q", flag, uerr.Message)
	}
}

func TestMissingValue(t *testing.T) {
	for _, tc := range []struct{ name, flag, want, wantMsg string }{
		{"bare", "--version", "", "--version needs a value"},
		{"with hint", "--format", "md or json", "--format needs a value (want md or json)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := cli.MissingValue(tc.flag, tc.want).Message; got != tc.wantMsg {
				t.Errorf("MissingValue(%q, %q) = %q; want %q", tc.flag, tc.want, got, tc.wantMsg)
			}
		})
	}
}

func TestStripGlobalErrors(t *testing.T) {
	if _, _, uerr, ref := cli.StripGlobal([]string{"--color", "bogus"}); ref == nil || uerr != nil {
		t.Errorf("bad --color value should be a refusal, got %v %v", uerr, ref)
	}
	if _, _, uerr, ref := cli.StripGlobal([]string{"--attribution=nope"}); ref == nil || uerr != nil {
		t.Errorf("bad --attribution value should be a refusal, got %v %v", uerr, ref)
	}
}

func TestStripGlobalDashDash(t *testing.T) {
	rest, g, uerr, ref := cli.StripGlobal([]string{"--", "--compact"})
	if uerr != nil || ref != nil {
		t.Fatalf("unexpected error: %v %v", uerr, ref)
	}
	if len(rest) != 2 || rest[1] != "--compact" {
		t.Fatalf("rest = %v", rest)
	}
	if g.CompactForce != "" {
		t.Errorf("compact should not be set, got %q", g.CompactForce)
	}
}

func TestStripGlobalJSONToggle(t *testing.T) {
	cases := []struct {
		name string
		want string
		args []string
	}{
		{name: "json", want: "json", args: []string{"--json", "record"}},
		{name: "json after verb", want: "json", args: []string{"record", "--json"}},
		{name: "json then no-json", want: "text", args: []string{"--json", "--no-json", "record"}},
		{name: "no-json then json", want: "json", args: []string{"--no-json", "--json", "record"}},
	}
	for _, tc := range cases {
		rest, g := mustStrip(t, tc.args)
		if g.OutputForce != tc.want {
			t.Errorf("%s: output = %q; want %q", tc.name, g.OutputForce, tc.want)
		}
		if len(rest) != 1 || rest[0] != "record" {
			t.Errorf("%s: rest = %v", tc.name, rest)
		}
	}
}

func TestStripGlobalJSONAfterDashDash(t *testing.T) {
	rest, g, uerr, ref := cli.StripGlobal([]string{"--", "--json"})
	if uerr != nil || ref != nil {
		t.Fatalf("unexpected error: %v %v", uerr, ref)
	}
	if len(rest) != 2 || rest[1] != "--json" {
		t.Fatalf("rest = %v", rest)
	}
	if g.OutputForce != "" {
		t.Errorf("output should not be set, got %q", g.OutputForce)
	}
}

func TestApplyGlobalForcesJSONMode(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want bool
	}{
		{"json", []string{"--json"}, true},
		{"json then no-json", []string{"--json", "--no-json"}, false},
		{"no-json then json", []string{"--no-json", "--json"}, true},
		{"neither", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkApplyJSONMode(t, tc.args, tc.want)
		})
	}
}

func checkApplyJSONMode(t *testing.T, args []string, want bool) {
	t.Helper()
	_, g, uerr, ref := cli.StripGlobal(args)
	if uerr != nil || ref != nil {
		t.Fatalf("unexpected error: %v %v", uerr, ref)
	}
	r := &cli.Runner{}
	if err := cli.ApplyGlobalForces(r, g, false); err != nil {
		t.Fatalf("ApplyGlobalForces: %v", err)
	}
	if r.JSONMode != want {
		t.Errorf("JSONMode = %v; want %v", r.JSONMode, want)
	}
}

func TestApplyGlobalForcesKitchenSink(t *testing.T) {
	r := &cli.Runner{}
	g := &cli.GlobalForces{
		OutputForce:               "json",
		CompactForce:              cli.FlagOn,
		ColorForce:                "never",
		PublishFooterForce:        cli.FlagOff,
		PublishAttributionForce:   "full",
		PublishAttributionText:    "kept {model}",
		PublishAttributionTextSet: true,
		PublishCopyright:          "© 2026 acme",
		PublishCopyrightSet:       true,
		PublishLogoForce:          cli.FlagOff,
		PublishLogoURLForce:       "https://x/y.png",
		PublishLogoURLSet:         true,
		PublishOverviewForce:      cli.FlagOff,
		DiagramsStructuralForce:   cli.FlagOff,
		DiagramsAnchoredForce:     cli.FlagOn,
		PublishFixPromptForce:     cli.FlagOff,
	}
	if err := cli.ApplyGlobalForces(r, g, false); err != nil {
		t.Fatalf("ApplyGlobalForces: %v", err)
	}
	eff := r.Effective
	for _, tc := range []struct{ name, got, want string }{
		{"compact", eff.Compact, cli.FlagOn},
		{"color", eff.Color, "never"},
		{"footer", eff.PublishFooter, cli.FlagOff},
		{"attribution", eff.PublishAttribution, "full"},
		{"attribution text", eff.PublishAttributionText, "kept {model}"},
		{"copyright", eff.PublishCopyright, "© 2026 acme"},
		{"logo", eff.PublishLogo, cli.FlagOff},
		{"logo url", eff.PublishLogoURL, "https://x/y.png"},
		{"overview", eff.PublishOverview, cli.FlagOff},
		{"structural", eff.DiagramsStructural, cli.FlagOff},
		{"anchored", eff.DiagramsAnchored, cli.FlagOn},
		{"fix prompt", eff.PublishFixPrompt, cli.FlagOff},
		{"output", r.Output, "json"},
	} {
		if tc.got != tc.want {
			t.Errorf("%s = %q; want %q", tc.name, tc.got, tc.want)
		}
	}
	if !r.JSONMode {
		t.Error("JSONMode = false; want true with --json")
	}
}

func TestSettingsPacksKeyAccepted(t *testing.T) {
	t.Parallel()
	env := map[string]string{"HOME": t.TempDir()}
	body := []byte(`{"packs":["org/security"]}`)
	_, err := cli.ResolvePrefs(&cli.Runner{}, env, func(string) ([]byte, error) {
		return body, nil
	})
	if err != nil {
		t.Fatalf("ResolvePrefs refused packs: %v", err)
	}
}

func TestApplyGlobalForcesPlaceholders(t *testing.T) {
	ok := &cli.Runner{}
	if err := cli.ApplyGlobalForces(ok, &cli.GlobalForces{
		PublishAttributionText: "reviewed with {model} for {attribution}", PublishAttributionTextSet: true,
	}, false); err != nil {
		t.Fatalf("inventory text refused: %v", err)
	}
	if ok.Effective.PublishAttributionText != "reviewed with {model} for {attribution}" {
		t.Errorf("text = %q; want the set value", ok.Effective.PublishAttributionText)
	}
	bad := &cli.Runner{}
	err := cli.ApplyGlobalForces(bad, &cli.GlobalForces{
		PublishAttributionText: "reviewed by {bogus}", PublishAttributionTextSet: true,
	}, false)
	if err == nil {
		t.Fatal("unknown placeholder {bogus} was accepted")
	}
	var ref *cli.RefusalError
	if !errors.As(err, &ref) {
		t.Fatalf("err = %T; want a typed refusal", err)
	}
	if ref.Code != "bad-settings" {
		t.Errorf("code = %q; want bad-settings", ref.Code)
	}
	if !strings.Contains(ref.Message, "{bogus}") || !strings.Contains(ref.Message, "publish.attribution_text") {
		t.Errorf("message = %q; want it to name the placeholder and the source", ref.Message)
	}
}

func TestApplyGlobalForcesNoColor(t *testing.T) {
	for _, tc := range []noColorCase{
		{"no --no-color leaves auto", "", "", "auto", false, false},
		{"--no-color alone picks never", "", "", "never", false, true},
		{"--color always outranks", "always", "", "always", false, true},
		{"REVIEW_COLOR outranks", "", "always", "auto", false, true},
		{"stored preference outranks", "", "", "auto", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) { checkNoColorRule(t, tc) })
	}
}

type noColorCase struct {
	name     string
	color    string
	env      string
	wantMode string
	pref     bool
	noColor  bool
}

func checkNoColorRule(t *testing.T, tc noColorCase) {
	t.Helper()
	r := &cli.Runner{EnvReviewColorMode: tc.env, PrefColorSet: tc.pref}
	r.Effective = cli.Defaults()
	if err := cli.ApplyGlobalForces(r, &cli.GlobalForces{ColorForce: tc.color}, tc.noColor); err != nil {
		t.Fatalf("ApplyGlobalForces: %v", err)
	}
	if got := r.Effective.Color; got != tc.wantMode {
		t.Errorf("color = %q; want %q", got, tc.wantMode)
	}
}

func TestBoolFlagTableUncoveredHalf(t *testing.T) {
	for _, tc := range []boolFlagCase{
		{func(g *cli.GlobalForces) string { return g.CompactForce }, "--no-compact", cli.FlagOff},
		{func(g *cli.GlobalForces) string { return g.PublishFooterForce }, "--footer", cli.FlagOn},
		{func(g *cli.GlobalForces) string { return g.PublishOverviewForce }, "--no-overview", cli.FlagOff},
		{func(g *cli.GlobalForces) string { return g.PublishFixPromptForce }, "--no-fix-prompt", cli.FlagOff},
		{func(g *cli.GlobalForces) string { return g.DiagramsStructuralForce }, "--diagram-structural", cli.FlagOn},
		{func(g *cli.GlobalForces) string { return g.DiagramsAnchoredForce }, "--no-diagram-anchored", cli.FlagOff},
		{func(g *cli.GlobalForces) string { return g.PublishLogoForce }, "--no-logo", cli.FlagOff},
	} {
		t.Run(tc.flag, func(t *testing.T) { checkBoolFlag(t, tc) })
	}
}

type boolFlagCase struct {
	field func(*cli.GlobalForces) string
	flag  string
	want  string
}

func checkBoolFlag(t *testing.T, tc boolFlagCase) {
	t.Helper()
	rest, g := mustStrip(t, []string{"record", tc.flag})
	if len(rest) != 1 {
		t.Fatalf("rest = %v; want the verb alone", rest)
	}
	if got := tc.field(g); got != tc.want {
		t.Errorf("%s = %q; want %q", tc.flag, got, tc.want)
	}
}

func TestStripEqForms(t *testing.T) {
	rest, g := mustStrip(t, []string{"--color=always", "--logo-url=https://x/y.png", "--attribution-text=hi", "record"})
	if len(rest) != 1 || rest[0] != "record" {
		t.Fatalf("rest = %v", rest)
	}
	checkForce(t, "color=", g.ColorForce, "always")
	checkSetValue(t, "logo-url=", g.PublishLogoURLForce, g.PublishLogoURLSet, "https://x/y.png")
	checkSetValue(t, "attribution-text=", g.PublishAttributionText, g.PublishAttributionTextSet, "hi")
	passed, pg := mustStrip(t, []string{"--compac=1", "record"})
	if len(passed) != 2 || passed[0] != "--compac=1" {
		t.Errorf("rest = %v; want the unknown flag kept as a positional", passed)
	}
	if pg.OutputForce != "" || pg.CompactForce != "" || pg.ColorForce != "" {
		t.Errorf("unknown --name=value set a force: %+v", pg)
	}
}

func TestStripAttributionTier(t *testing.T) {
	rest, g := mustStrip(t, []string{"--attribution", "full", "record"})
	if len(rest) != 1 || rest[0] != "record" {
		t.Fatalf("rest = %v; want [record] (the tier is consumed)", rest)
	}
	checkForce(t, "attribution", g.PublishAttributionForce, "full")
	rest, g = mustStrip(t, []string{"--attribution", "record"})
	if len(rest) != 1 || rest[0] != "record" {
		t.Fatalf("rest = %v; want [record] (bare form)", rest)
	}
	checkForce(t, "attribution", g.PublishAttributionForce, "product")
}

func TestFlagValue(t *testing.T) {
	args := []string{"--color", "never", "record"}
	if got, next, uerr := cli.FlagValue(args, 0, "--color", "auto|always|never"); uerr != nil || got != "never" || next != 1 {
		t.Errorf("FlagValue = %q, %d, %v; want \"never\", 1, nil", got, next, uerr)
	}
	if got, next, uerr := cli.FlagValue(args, 2, "--format", "md"); uerr == nil {
		t.Errorf("FlagValue(last) = %q, %d, nil; want the missing-value usage error", got, next)
	} else if want := "--format needs a value (want md)"; uerr.Message != want {
		t.Errorf("FlagValue(last) message = %q; want %q", uerr.Message, want)
	}
}

func TestPeekJSON(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want bool
	}{
		{"leading", []string{"--json", "record"}, true},
		{"trailing", []string{"record", "acme/app", "--json"}, true},
		{"after separator", []string{"--", "--json"}, false},
		{"absent", []string{"record", "acme/app"}, false},
		{"no-json only", []string{"--no-json", "record"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := cli.PeekJSON(tc.args); got != tc.want {
				t.Errorf("PeekJSON(%v) = %v; want %v", tc.args, got, tc.want)
			}
		})
	}
}
