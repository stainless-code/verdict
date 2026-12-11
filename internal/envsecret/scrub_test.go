package envsecret_test

import (
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/envsecret"
)

func TestScrubValuesOverlaps(t *testing.T) {
	t.Parallel()
	redacted := envsecret.Redacted
	cases := []struct {
		name   string
		text   string
		want   string
		values []string
	}{
		{
			name:   "overlap-tail-into-head",
			text:   "token=secretvalueEXTRA",
			values: []string{"secretvalue", "valueEXTRA"},
			want:   "token=" + redacted,
		},
		{
			name:   "overlap-head-into-tail",
			text:   "token=a1b2c3d4e5f6",
			values: []string{"a1b2c3d4", "b2c3d4e5f6"},
			want:   "token=" + redacted,
		},
		{
			name:   "prefix",
			text:   "token=secretvalueEXTRA",
			values: []string{"secretvalue", "secretvalueEXTRA"},
			want:   "token=" + redacted,
		},
		{
			name:   "prefix-reverse-order",
			text:   "token=secretvalueEXTRA",
			values: []string{"valueEXTRA", "secretvalue", "secretvalueEXTRA"},
			want:   "token=" + redacted,
		},
		{
			name:   "three-deep-chain",
			text:   "token=abcdefghijkl",
			values: []string{"abcdefgh", "cdefghij", "efghijkl"},
			want:   "token=" + redacted,
		},
		{
			name:   "same-value-twice",
			text:   "a=secretvalue b=secretvalue",
			values: []string{"secretvalue", "secretvalue"},
			want:   "a=" + redacted + " b=" + redacted,
		},
		{
			name:   "single-byte-against-longer",
			text:   "a=ab b=a",
			values: []string{"a", "ab"},
			want:   redacted + "=" + redacted + " b=" + redacted,
		},
		{
			name:   "empty-value",
			text:   "exit=0",
			values: []string{""},
			want:   "exit=0",
		},
		{
			name:   "adjacent-regions",
			text:   "a=secretvalue b=othersecret ok",
			values: []string{"secretvalue", "othersecret"},
			want:   "a=" + redacted + " b=" + redacted + " ok",
		},
		{
			name:   "no-value-present",
			text:   "exit=0\nok\n",
			values: []string{"secretvalue"},
			want:   "exit=0\nok\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := envsecret.ScrubValues(tc.text, tc.values); got != tc.want {
				t.Errorf("ScrubValues(%q, %q) = %q, want %q", tc.text, tc.values, got, tc.want)
			}
		})
	}
}

func TestScrubValuesLeavesNoOverlappingByte(t *testing.T) {
	t.Parallel()
	shorter, longer := "secretvalue", "valueEXTRA"
	got := envsecret.ScrubValues("token=secretvalueEXTRA", []string{shorter, longer})
	if got != "token="+envsecret.Redacted {
		t.Fatalf("ScrubValues = %q, want only the marker", got)
	}
	for _, leaked := range []string{"value", "VALUE", "EXTRA"} {
		if strings.Contains(got, leaked) {
			t.Errorf("ScrubValues leaked %q: %q", leaked, got)
		}
	}
}

func TestScrubValuesTouchesNothingElse(t *testing.T) {
	t.Parallel()
	in := "line one\nleak=supersecretvalue line two\n"
	got := envsecret.ScrubValues(in, []string{"supersecretvalue"})
	want := "line one\nleak=" + envsecret.Redacted + " line two\n"
	if got != want {
		t.Fatalf("ScrubValues = %q, want %q", got, want)
	}
}
