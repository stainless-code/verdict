package mdoracle

import (
	"reflect"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
)

// TestLiveReadsMarkdown pins the oracle on literals: a sweep proves nothing if
// the oracle cannot see what it looks for.
func TestLiveReadsMarkdown(t *testing.T) {
	t.Parallel()
	for in, wantLive := range map[string]bool{
		"<evil-tag>":                         true,
		"`<evil-tag>`":                       false,
		"\\<evil-tag>":                       false,
		"a ` b":                              true,
		"`` ` ``":                            false,
		"![evil](https://evil.test/i)":       true,
		"[x](https://evil.test/l)":           true,
		"[x](https://ok.test/l) @bob":        false,
		"[x](file:///a%20@evilbob#L3)":       false,
		"[x](u <evil-tag>)":                  true,
		"<https://evil.test/a>":              true,
		"hi @evilbob":                        true,
		"- [ev-1]: https://evil.test/d":      true,
		"[a [ev-1]: https://evil.test/d](u)": false,
		"[ev-1]: https://ok.test/@evil":      false,
		"- [a \\]: https://evil.test/d](u)":  false,
		"```\n<evil-tag>\n```":               false,
		"```\n``` `\n<evil-tag>\n```":        false,
		"```\n<evil-tag>\n```\n<evil-tag>":   true,
		"> ```\n> a\n<evil-tag>":             true,
		"- x\n  ```\n<evil-tag>":             true,
		"<!--\n<evil-tag>\n-->":              false,
		"<!--evil\n-->":                      true,
		"<!-- a -->\n<evil-tag>":             true,
		"<details>\n<summary>`<evil-tag>`":   true,
		"<details>\n\n`<evil-tag>`":          false,
		"a\n\n    <evil-tag>":                false,
		"- a\n\n    <evil-tag>":              true,
		"| a |\n|---|\n| `x|<evil-tag>` |":   true,
		"| a |\n|---|\n| `x\\|<evil-tag>` |": false,
		"1. `a` <evil-tag>":                  true,
		"# `<evil-tag>`":                     false,
	} {
		if got := Live(in) != ""; got != wantLive {
			t.Errorf("Live(%q) live = %v, want %v", in, got, wantLive)
		}
	}
}

func TestEveryPoisonIsLiveAsItIs(t *testing.T) {
	t.Parallel()
	for _, poison := range Poisons() {
		if !strings.Contains(poison, Marker) || Live(poison) == "" {
			t.Errorf("poison %q is not live when written as it is", poison)
		}
	}
}

func TestFillReachesEveryString(t *testing.T) {
	t.Parallel()
	type inner struct{ Name string }
	var in struct {
		Any    any
		Next   *inner
		Names  map[string]string
		Title  *string
		hidden string
		Items  []inner
	}
	Fill(&in, "x")
	if in.Any != "x" || in.Items[0].Name != "x" || in.Next.Name != "x" ||
		in.Names["x"] != "x" || *in.Title != "x" || in.hidden != "" {
		t.Errorf("Fill left %+v", in)
	}
}

// TestRecordHoldsEveryStoredField keeps a field added to the stored finding
// from being swept by nothing.
func TestRecordHoldsEveryStoredField(t *testing.T) {
	t.Parallel()
	record := Record(t, "x")
	for field := range reflect.TypeFor[core.FindingEntry]().Fields() {
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		if _, ok := record.Get(name); !ok {
			t.Errorf("Record has no %q", name)
		}
	}
}
