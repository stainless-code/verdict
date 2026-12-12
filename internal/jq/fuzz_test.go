package jq_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/stainless-code/verdict/internal/jq"
)

func seedFixtures(f *testing.F, globs ...string) {
	f.Helper()
	for _, g := range globs {
		paths, err := filepath.Glob(g)
		if err != nil {
			f.Fatal(err)
		}
		for _, p := range paths {
			addFixture(f, p)
		}
	}
}

func addFixture(f *testing.F, path string) {
	f.Helper()
	if b, err := os.ReadFile(path); err == nil && len(b) < 1<<16 {
		f.Add(b)
	}
}

func stdlibDecode(data []byte) (any, bool) {
	if !json.Valid(data) {
		return nil, false
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, false
	}
	return v, true
}

func plain(t *testing.T, v any) (any, string) {
	t.Helper()
	rendered := renderOrdered(v)
	got, ok := stdlibDecode([]byte(rendered))
	if !ok {
		t.Fatalf("DecodeOrdered value renders as invalid JSON: %q", rendered)
	}
	return got, rendered
}

func renderOrdered(v any) string {
	if o, ok := v.(*jq.Obj); ok {
		return o.MarshalCompact()
	}
	return jq.PrettyOrdered(v)
}

func FuzzDecodeOrdered(f *testing.F) {
	for _, s := range []string{
		`{}`, `[]`, `null`, `"x"`, `1e999`, `{"b":1,"a":[1,2,{"z":null}],"b":2}`,
		`{"a":1} {"b":2}`, `[1,]`, `{"a"}`, `[1 2]`, "{\"k\":\"\xff\"}", ` `, ``,
		`{"a":{"a":{"a":{}}}}`, `-0.0e-0`, `[1,2`, `{"a":1}}`,
	} {
		f.Add([]byte(s))
	}
	seedFixtures(f, "../../examples/python-client/fixtures/bundle/*/*.json",
		"../../bench/corpus/*/agents/*.json", "../../evals/fixtures/*/*.json", "../../schemas/*.json")
	f.Fuzz(checkDecodeOrdered)
}

func checkDecodeOrdered(t *testing.T, data []byte) {
	want, valid := stdlibDecode(data)
	got, err := jq.DecodeOrdered(data)
	if (err == nil) != valid {
		t.Fatalf("DecodeOrdered err=%v but json.Valid=%v for %q", err, valid, data)
	}
	if err != nil {
		if got != nil {
			t.Fatalf("refusal returned partial value %#v", got)
		}
		return
	}
	back, rendered := plain(t, got)
	if !reflect.DeepEqual(back, want) {
		t.Fatalf("meaning changed: %q decodes to %#v, re-render %q to %#v", data, want, rendered, back)
	}
	again, err := jq.DecodeOrdered([]byte(rendered))
	if err != nil {
		t.Fatalf("re-render %q does not decode: %v", rendered, err)
	}
	if second := renderOrdered(again); second != rendered {
		t.Fatalf("render unstable: %q then %q", rendered, second)
	}
	assertObjShape(t, got)
}

func assertObjShape(t *testing.T, v any) {
	t.Helper()
	switch x := v.(type) {
	case *jq.Obj:
		assertObjKeys(t, x)
	case []any:
		for _, e := range x {
			assertObjShape(t, e)
		}
	}
}

func assertObjKeys(t *testing.T, x *jq.Obj) {
	t.Helper()
	seen := map[string]bool{}
	for _, k := range x.Keys {
		if seen[k] {
			t.Fatalf("Obj.Keys repeats %q: %v", k, x.Keys)
		}
		seen[k] = true
		assertObjShape(t, x.Fields[k])
	}
	if len(x.Keys) != len(x.Fields) {
		t.Fatalf("Obj has %d keys but %d fields", len(x.Keys), len(x.Fields))
	}
}

func FuzzDecodeJSONLOrdered(f *testing.F) {
	for _, s := range []string{
		"{\"a\":1}\n{\"b\":2}\n", `{"a":1}`, "", "[1]", "{\"a\":1}\n3", "{\"a\":", "{}{}{}", "\n\n",
	} {
		f.Add([]byte(s))
	}
	seedFixtures(f, "../../evals/fixtures/bench-corpus/*.jsonl", "../../internal/mcp/testdata/*.jsonl",
		"../../examples/usage-adapters/*/fixtures/*.jsonl")
	f.Fuzz(checkDecodeJSONL)
}

func checkDecodeJSONL(t *testing.T, data []byte) {
	wantN, wantOK := stdlibObjectStream(data)
	got, err := jq.DecodeJSONLOrdered(data)
	if (err == nil) != wantOK {
		t.Fatalf("DecodeJSONLOrdered err=%v, oracle ok=%v for %q", err, wantOK, data)
	}
	if err != nil {
		if got != nil {
			t.Fatalf("refusal returned partial result %v", got)
		}
		return
	}
	if len(got) != wantN {
		t.Fatalf("decoded %d objects, oracle found %d in %q", len(got), wantN, data)
	}
	assertRendersValid(t, got)
}

func assertRendersValid(t *testing.T, objs []*jq.Obj) {
	t.Helper()
	for _, o := range objs {
		if _, ok := stdlibDecode([]byte(o.MarshalCompact())); !ok {
			t.Fatalf("object renders as invalid JSON: %q", o.MarshalCompact())
		}
	}
}

func stdlibObjectStream(data []byte) (int, bool) {
	dec := json.NewDecoder(bytes.NewReader(data))
	n := 0
	for {
		ok, done := nextObject(dec)
		if !ok {
			return 0, false
		}
		if done {
			return n, true
		}
		n++
	}
}

func nextObject(dec *json.Decoder) (ok, done bool) {
	var raw json.RawMessage
	err := dec.Decode(&raw)
	if errors.Is(err, io.EOF) {
		return true, true
	}
	if err != nil {
		return false, true
	}
	return len(raw) > 0 && raw[0] == '{', false
}
