package jq_test

import (
	"encoding/json"
	"strconv"
	"testing"

	"github.com/stainless-code/verdict/internal/jq"
)

func TestAltFalsey(t *testing.T) {
	if got := jq.Alt(nil, "b"); got != "b" {
		t.Errorf("Alt(nil) = %v; want b", got)
	}
	if got := jq.Alt(false, "b"); got != "b" {
		t.Errorf("Alt(false) = %v; want b (jq // is falsey for null AND false)", got)
	}
	if got := jq.Alt(0, "b"); got != 0 {
		t.Errorf("Alt(0) = %v; want 0 (zero is truthy in jq)", got)
	}
	if got := jq.Alt("", "b"); got != "" {
		t.Errorf("Alt(\"\") = %v; want empty (empty string is truthy in jq)", got)
	}
}

func TestStr(t *testing.T) {
	tests := []struct {
		name string
		give any
		want string
	}{
		{"null", nil, "null"},
		{"string", "x", "x"},
		{"true", true, "true"},
		{"false", false, "false"},
		{"int literal", jq.Number("2"), "2"},
		{"fraction literal", jq.Number("2.0"), "2.0"},
		{"untyped float", 1.5, "1.5"},
		{"untyped integral float", 2.0, "2"},
		{"object", map[string]any{"a": 1}, `{"a":1}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := jq.Str(tt.give); got != tt.want {
				t.Errorf("Str(%v) = %q; want %q", tt.give, got, tt.want)
			}
		})
	}
}

func TestInterpNull(t *testing.T) {
	if got := jq.Interp(nil); got != "" {
		t.Errorf("Interp(nil) = %q; want empty (interpolation stringifies null to nothing)", got)
	}
	if got := jq.Interp("x"); got != "x" {
		t.Errorf("Interp(x) = %q; want x", got)
	}
}

func TestCanonNumber(t *testing.T) {
	tests := []struct{ give, want string }{
		{"2", "2"},
		{"2.0", "2.0"},
		{"-0", "-0"},
		{"1.5", "1.5"},
		{"1.50", "1.50"},
		{"99999999999999999999", "99999999999999999999"},
		{"1e999", "1E+999"},
		{"1e7", "1E+7"},
		{"-1e7", "-1E+7"},
		{"abc", "abc"},
		{"9.2e18", "9.2E+18"},
		{"9.223372036854775807e18", "9223372036854775807"},
		{"9.223372036854775808e18", "9223372036854775808"},
		{"1e19", "1E+19"},
		{"-9.2e18", "-9.2E+18"},
		{"-9.223372036854775807e18", "-9223372036854775807"},
		{"-9.223372036854775808e18", "-9223372036854775808"},
		{"-1e19", "-1E+19"},
		{"1e-6", "0.000001"},
		{"1e-7", "1E-7"},
		{"0.0000010", "0.0000010"},
		{"123.4e2", "1.234E+4"},
		{"0.0", "0.0"},
		{"-0.0", "-0.0"},
		{"0e5", "0E+5"},
	}
	for _, tt := range tests {
		if got := jq.CanonNumber(tt.give); got != tt.want {
			t.Errorf("CanonNumber(%q) = %q; want %q", tt.give, got, tt.want)
		}
	}
}

func TestFloat(t *testing.T) {
	tests := []struct{ give, want string }{
		{"0.5", "0.5"},
		{"2", "2"},
		{"1e6", "1000000"},
		{"-1e6", "-1000000"},
		{"1e15", "1000000000000000"},
		{"1e16", "1e+16"},
		{"1e17", "1e+17"},
		{"123456789012345678", "123456789012345680"},
		{"9.223372036854775808e18", "9223372036854776000"},
		{"-9.223372036854775808e18", "-9223372036854776000"},
		{"1e21", "1e+21"},
		{"0.0001", "0.0001"},
		{"1e-5", "1e-05"},
		{"-1e-5", "-1e-05"},
		{"3e-5", "3e-05"},
		{"1.5e-7", "1.5e-07"},
		{"100.25", "100.25"},
		{"12345.678", "12345.678"},
		{"1e300", "1e+300"},
		{"1.7976931348623157e308", "1.7976931348623157e+308"},
		{"5e-324", "5e-324"},
	}
	for _, tt := range tests {
		f, err := strconv.ParseFloat(tt.give, 64)
		if err != nil {
			t.Fatal(err)
		}
		checkFloat(t, tt.give, f, tt.want)
	}
}

func checkFloat(t *testing.T, give string, f float64, want string) {
	t.Helper()
	renders := map[string]string{
		"Float": jq.Float(f), "Str": jq.Str(f), "R": jq.R(f), "Interp": jq.Interp(f),
	}
	for name, got := range renders {
		if got != want {
			t.Errorf("%s(%s) = %q; want %q", name, give, got, want)
		}
	}
}

func TestNumberRaw(t *testing.T) {
	o := jq.NewObj("pr", jq.Number("47"), "nested", jq.NewObj("n", jq.Number("3")))
	if got := o.MarshalCompact(); got != `{"pr":47,"nested":{"n":3}}` {
		t.Errorf("MarshalCompact() = %s; want raw numbers", got)
	}
	if got := o.MarshalPretty(); got != "{\n  \"pr\": 47,\n  \"nested\": {\n    \"n\": 3\n  }\n}" {
		t.Errorf("MarshalPretty() =\n%s\nwant raw numbers", got)
	}
	if got := jq.Compact(jq.Number("47")); got != "47" {
		t.Errorf("Compact(Number) = %q; want 47", got)
	}
}

func TestR(t *testing.T) {
	if got := jq.R(map[string]any{"a": 1}); got != "{\n  \"a\": 1\n}" {
		t.Errorf("R(object) = %q; want pretty", got)
	}
	if got := jq.R("x"); got != "x" {
		t.Errorf("R(x) = %q; want x", got)
	}
	if got := jq.R(nil); got != "null" {
		t.Errorf("R(nil) = %q; want null", got)
	}
	if got := jq.R(jq.Number("2.0")); got != "2.0" {
		t.Errorf("R(2.0) = %q; want 2", got)
	}
	if got := jq.R(1.5); got != "1.5" {
		t.Errorf("R(1.5) = %q; want 1.5", got)
	}
}

func TestElementsObjectOrder(t *testing.T) {
	o := jq.NewObj("b", 1, "a", 2)
	got := jq.Elements(o)
	if len(got) != 2 || got[0] != 1 || got[1] != 2 {
		t.Errorf("Elements(obj) = %v; want [1 2] in insertion order", got)
	}
	if got := jq.Elements(5); got != nil {
		t.Errorf("Elements(5) = %v; want nil", got)
	}
}

func TestOrderedRoundTrip(t *testing.T) {
	doc, err := jq.DecodeOrdered([]byte(`{"b":1,"a":[1,{"z":null}],"c":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	o, ok := doc.(*jq.Obj)
	if !ok {
		t.Fatalf("DecodeOrdered root = %T; want *Obj", doc)
	}
	if o.Keys[0] != "b" || o.Keys[1] != "a" || o.Keys[2] != "c" {
		t.Errorf("key order = %v; want [b a c]", o.Keys)
	}
	want := "{\n  \"b\": 1,\n  \"a\": [\n    1,\n    {\n      \"z\": null\n    }\n  ],\n  \"c\": \"x\"\n}"
	if got := o.MarshalPretty(); got != want {
		t.Errorf("MarshalPretty() =\n%s\nwant\n%s", got, want)
	}
}

type intParsingCase struct {
	name string
	lit  string
	want int
	ok   bool
}

func intParsingCases() []intParsingCase {
	maxInt := int(^uint(0) >> 1)
	return []intParsingCase{
		{"empty", "", 0, false},
		{"zero", "0", 0, true},
		{"leading zeros", "007", 7, true},
		{"negative", "-3", 0, false},
		{"plus sign", "+3", 0, false},
		{"fraction", "1.5", 0, false},
		{"exponent", "1e3", 0, false},
		{"trailing junk", "12abc", 0, false},
		{"max int", strconv.Itoa(maxInt), maxInt, true},
		{"max int64 plus one", "9223372036854775808", 0, false},
		{"20 digits", "99999999999999999999", 0, false},
	}
}

func TestDigits(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		in   string
		want bool
	}{
		{"empty", "", false},
		{"zero", "0", true},
		{"leading zeros", "007", true},
		{"negative", "-3", false},
		{"plus sign", "+3", false},
		{"fraction", "1.5", false},
		{"exponent", "1e3", false},
		{"trailing junk", "12abc", false},
		{"20 digits", "99999999999999999999", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := jq.Digits(tc.in); got != tc.want {
				t.Errorf("Digits(%q) = %v; want %v", tc.in, got, tc.want)
			}
		})
	}
}

func TestIntOf(t *testing.T) {
	t.Parallel()
	for _, tc := range intParsingCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			checkIntOf(t, tc)
		})
	}
}

func checkIntOf(t *testing.T, tc intParsingCase) {
	t.Helper()
	for _, v := range []any{jq.Number(tc.lit), json.Number(tc.lit)} {
		got, ok := jq.IntOf(v)
		if got != tc.want || ok != tc.ok {
			t.Errorf("IntOf(%T %q) = %d, %v; want %d, %v", v, tc.lit, got, ok, tc.want, tc.ok)
		}
	}
}

func TestPrefixInt(t *testing.T) {
	t.Parallel()
	maxInt := int(^uint(0) >> 1)
	for _, tc := range []struct {
		name string
		in   string
		want int
		ok   bool
	}{
		{"empty", "", 0, true},
		{"zero", "0", 0, true},
		{"leading zeros", "007", 7, true},
		{"negative", "-3", 0, true},
		{"plus sign", "+3", 0, true},
		{"fraction", "1.5", 1, true},
		{"exponent", "1e3", 1, true},
		{"trailing junk", "12abc", 12, true},
		{"max int", strconv.Itoa(maxInt), maxInt, true},
		{"max int64 plus one", "9223372036854775808", 0, false},
		{"20 digits", "99999999999999999999", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := jq.PrefixInt(tc.in)
			if got != tc.want || ok != tc.ok {
				t.Errorf("PrefixInt(%q) = %d, %v; want %d, %v", tc.in, got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestSignedPrefixInt(t *testing.T) {
	t.Parallel()
	minInt := -int(^uint(0)>>1) - 1
	maxInt := int(^uint(0) >> 1)
	for _, tc := range []struct {
		name string
		in   string
		want int
		ok   bool
	}{
		{"empty", "", 0, true},
		{"lone minus", "-", 0, true},
		{"zero", "0", 0, true},
		{"leading zeros", "007", 7, true},
		{"negative", "-3", -3, true},
		{"negative leading zeros", "-007", -7, true},
		{"plus sign", "+3", 0, true},
		{"fraction", "1.5", 1, true},
		{"exponent", "1e3", 1, true},
		{"trailing junk", "12abc", 12, true},
		{"negative trailing junk", "-12abc", -12, true},
		{"max int", strconv.Itoa(maxInt), maxInt, true},
		{"min int", strconv.Itoa(minInt), minInt, true},
		{"max int64 plus one", "9223372036854775808", 0, false},
		{"20 digits", "99999999999999999999", 0, false},
		{"negative 20 digits", "-99999999999999999999", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := jq.SignedPrefixInt(tc.in)
			if got != tc.want || ok != tc.ok {
				t.Errorf("SignedPrefixInt(%q) = %d, %v; want %d, %v", tc.in, got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestDecodeOrderedRefusesStrayCloser(t *testing.T) {
	for _, in := range []string{`{"a":1}}`, `[1]]`, `{"a":1}` + "\n" + `]`, `}`, `{"a":1} {"b":2}}`} {
		if v, err := jq.DecodeOrdered([]byte(in)); err == nil {
			t.Errorf("DecodeOrdered(%q) = %v, want refusal", in, v)
		}
		if v, err := jq.DecodeJSONLOrdered([]byte(in)); err == nil {
			t.Errorf("DecodeJSONLOrdered(%q) = %v, want refusal", in, v)
		}
	}
}

func TestObjSetDeleteOrder(t *testing.T) {
	o := jq.NewObj("a", 1, "b", 2, "c", 3)
	o.Set("a", 10)
	if got := o.MarshalCompact(); got != `{"a":10,"b":2,"c":3}` {
		t.Errorf("Set(existing) = %s; want {\"a\":10,\"b\":2,\"c\":3} (position kept)", got)
	}
	o.Delete("b")
	o.Delete("absent")
	if got := o.Keys; len(got) != 2 || got[0] != "a" || got[1] != "c" {
		t.Errorf("Keys after Delete(b) = %v; want [a c]", got)
	}
	if _, ok := o.Get("b"); ok || o.Has("b") {
		t.Error("Delete(b) left the field readable")
	}
}

func TestNewObjOddPairs(t *testing.T) {
	o := jq.NewObj("a", 1, "dangling")
	if got := o.MarshalCompact(); got != `{"a":1}` {
		t.Errorf("NewObj(a,1,dangling) = %s; want {\"a\":1}", got)
	}
	if o.Has("dangling") {
		t.Error("the value-less key was stored")
	}
}

func TestPrettySortedKeys(t *testing.T) {
	want := "{\n  \"a\": \"<&>\",\n  \"b\": 2,\n  \"c\": [\n    1,\n    null\n  ]\n}\n"
	got := jq.Pretty(map[string]any{"c": []any{1, nil}, "b": json.Number("2"), "a": "<&>"})
	if got != want {
		t.Errorf("Pretty() =\n%q\nwant\n%q", got, want)
	}
	if got := jq.Compact(map[string]any{"a": "<&>"}); got != `{"a":"<&>"}` {
		t.Errorf("Compact() = %s; want {\"a\":\"<&>\"}", got)
	}
}
