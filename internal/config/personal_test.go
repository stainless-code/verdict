package config

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func checkPersonalRefusal(t *testing.T, give, code, fragment string) {
	t.Helper()
	_, ref := ParsePersonal([]byte(give))
	requireRefusal(t, ref, code, fragment)
}

func TestParsePersonal(t *testing.T) {
	give := `{"review":{"panel":["m"],"max_bytes":100,"effort":"deep"},
		"spend":{"budget_usd":3.0,"require_known_estimate":true},
		"privacy":{"exclusions":["hr/**"]}}`
	got, ref := ParsePersonal([]byte(give))
	if ref != nil {
		t.Fatalf("ParsePersonal: %v", ref)
	}
	if len(got.Review.Panel) != 1 || got.Review.BudgetUSD != nil {
		t.Fatalf("review = %+v", got.Review)
	}
	if got.Spend.BudgetUSD == nil || *got.Spend.BudgetUSD != 3.0 || !got.Spend.RequireKnownEstimate {
		t.Fatalf("spend = %+v", got.Spend)
	}
	if len(got.Privacy.Exclusions) != 1 {
		t.Fatalf("privacy = %+v", got.Privacy)
	}
}

func TestRegistryPathUsesSettingsDirectory(t *testing.T) {
	shared, home := "/Shared Config", "/home/alice"
	if runtime.GOOS == "windows" {
		shared, home = "C:/Shared Config", "C:/Users/Alice"
	}
	tests := []struct {
		name string
		home string
		xdg  string
		want string
	}{
		{name: "default", home: filepath.FromSlash(home), want: home + `/.config/verdict/projects.json`},
		{name: "xdg with space", home: `~`, xdg: filepath.FromSlash(shared), want: shared + `/verdict/projects.json`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := RegistryPath(tt.home, tt.xdg); filepath.ToSlash(got) != tt.want {
				t.Errorf("RegistryPath(%q, %q) = %q, want %q", tt.home, tt.xdg, got, tt.want)
			}
		})
	}
}

func TestParsePersonalPrefsKeys(t *testing.T) {
	give := `{"layout":{"compact":true},"output":{"format":"json"},"color":{"mode":"auto"},"publish":{"footer":true},
		"review":{"panel":["m"]}}`
	got, ref := ParsePersonal([]byte(give))
	if ref != nil {
		t.Fatalf("ParsePersonal: %v", ref)
	}
	if len(got.Review.Panel) != 1 {
		t.Fatalf("review = %+v, want the typed section parsed beside the prefs keys", got.Review)
	}
}

func TestParsePersonalMisplacedBudget(t *testing.T) {
	checkPersonalRefusal(t, `{"review":{"budget_usd":5.0}}`, CodeBadConfig, "misplaced")
}

func TestParsePersonalCredentials(t *testing.T) {
	checkPersonalRefusal(t, `{"bogus":1,"api_key":"x"}`, CodeBadCredentials, "api_key")
	checkPersonalRefusal(t, `{"bogus":1}`, CodeBadConfig, "bogus")
}

func TestParsePersonalReachesNestedDefaults(t *testing.T) {
	checkPersonalRefusal(t, `{"review":{"kb_policy":{"minjudged":3}}}`, CodeBadConfig, "kb_policy")
	checkPersonalRefusal(t, `{"review":{"kb_policy":{"max_fp_rate":"half"}}}`, CodeBadConfig, "max_fp_rate")
	good := `{"review":{"kb_policy":{"min_judged":3,"max_fp_rate":0.3}}}`
	got, ref := ParsePersonal([]byte(good))
	if ref != nil {
		t.Fatalf("ParsePersonal: %v", ref)
	}
	if got.Review.KBMinJudged == nil || *got.Review.KBMinJudged != 3 {
		t.Fatalf("review.kb_policy = %+v", got.Review)
	}
	if got.Review.KBMaxFPRate == nil || *got.Review.KBMaxFPRate != 0.3 {
		t.Fatalf("review.kb_policy rate = %+v", got.Review)
	}
}

func TestParsePersonalSemantics(t *testing.T) {
	checkPersonalRefusal(t, `{"privacy":{"exclusions":[]}}`, CodeBadConfig, "exclusions")
	checkPersonalRefusal(t, `{"privacy":{"exclusions":["/abs"]}}`, CodeBadConfig, "exclusions")
	checkPersonalRefusal(t, `{"spend":{"budget_usd":0}}`, CodeBadConfig, "budget_usd")
}

func TestParsePersonalPacks(t *testing.T) {
	got, ref := ParsePersonal([]byte(`{"packs":["org/security","/abs/team"]}`))
	if ref != nil {
		t.Fatalf("ParsePersonal: %v", ref)
	}
	if len(got.Packs) != 2 || got.Packs[0] != "org/security" || got.Packs[1] != "/abs/team" {
		t.Fatalf("packs = %v, want [org/security /abs/team]", got.Packs)
	}
	checkPersonalRefusal(t, `{"packs":"org"}`, CodeBadConfig, "packs")
	checkPersonalRefusal(t, `{"packs":[""]}`, CodeBadConfig, "packs[0]")
	checkPersonalRefusal(t, `{"packs":[1]}`, CodeBadConfig, "packs[0]")
}

func TestLoadPersonalRefusalNamesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte(`[]`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, ref := LoadPersonal(path)
	want := "settings file " + path + ": $: want a JSON object, got array"
	if ref == nil || ref.Code != CodeBadConfig || ref.Message != want {
		t.Fatalf("LoadPersonal = %v, want bad-config: %q", ref, want)
	}
}

func TestLoadPersonalAbsent(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "settings.json")
	got, ref := LoadPersonal(missing)
	if ref != nil {
		t.Fatalf("LoadPersonal: %v", ref)
	}
	if got == nil || len(got.Privacy.Exclusions) != 0 || got.Spend.BudgetUSD != nil {
		t.Fatalf("personal = %+v", got)
	}
	entries, err := filepath.Glob(missing)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("LoadPersonal created %v", entries)
	}
}
