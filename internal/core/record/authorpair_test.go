package recordcore_test

import (
	"context"
	"reflect"
	"testing"

	recordcore "github.com/stainless-code/verdict/internal/core/record"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/testkit"
)

func TestRecordStampsTheAuthorPair(t *testing.T) {
	bundle(t, "local-pair", reviewJSON(""))
	testkit.WriteFile(t, ".verdict/state/local-pair/author.json",
		`{"schema_version":"1","agent":"claude","model":"Opus 4.5","confidence":"high",`+
			`"evidence":[{"field":"commits","signal":"Co-Authored-By: Claude Opus 4.5 <noreply@anthropic.com>"}]}`)
	testkit.WriteFile(t, ".verdict/state/local-pair/cost.json",
		`{"schema_version":"2","models":[{"name":"gpt-5.1-codex","input_tokens":10},`+
			`{"name":"gpt-5.1-codex","input_tokens":4},{"input_tokens":2}]}`)
	if _, ref := recordcore.Run(context.Background(), recordRequest(t, &testkit.Collector{}, "local-pair")); ref != nil {
		t.Fatalf("Run refusal: %v", ref)
	}
	rec := decodeObject(t, ".verdict/state/local-pair/record.json")
	wantAuthor := map[string]any{"agent": "claude", "model": "Opus 4.5"}
	if got := rec["author"]; !reflect.DeepEqual(got, wantAuthor) {
		t.Errorf("author = %#v, want %#v", got, wantAuthor)
	}
	if got, ok := rec["review_models"].([]any); !ok || !reflect.DeepEqual(got, []any{"gpt-5.1-codex"}) {
		t.Errorf("review_models = %#v, want [gpt-5.1-codex]", rec["review_models"])
	}
}

func TestRecordIgnoresNonObjectCostModels(t *testing.T) {
	cases := []struct{ name, models, want string }{
		{name: "local-null-entry", models: `[null,{"name":"gpt-5.1-codex"}]`, want: `["gpt-5.1-codex"]`},
		{name: "local-string-entry", models: `["x",1]`, want: `[]`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { assertCostModelsRecord(t, tc.name, tc.models, tc.want) })
	}
}

func assertCostModelsRecord(t *testing.T, slug, models, want string) {
	t.Helper()
	bundle(t, slug, reviewJSON(""))
	testkit.WriteFile(t, ".verdict/state/"+slug+"/cost.json", `{"schema_version":"2","models":`+models+`}`)
	if _, ref := recordcore.Run(context.Background(), recordRequest(t, &testkit.Collector{}, slug)); ref != nil {
		t.Fatalf("Run refusal: %v", ref)
	}
	rec := decodeObject(t, ".verdict/state/"+slug+"/record.json")
	if got := jq.Compact(rec["review_models"]); got != want {
		t.Errorf("review_models = %s, want %s", got, want)
	}
}

func TestRecordStampsNoAuthorWithoutAFingerprint(t *testing.T) {
	bundle(t, "local-nopair", reviewJSON(""))
	if _, ref := recordcore.Run(context.Background(), recordRequest(t, &testkit.Collector{}, "local-nopair")); ref != nil {
		t.Fatalf("Run refusal: %v", ref)
	}
	rec := decodeObject(t, ".verdict/state/local-nopair/record.json")
	if got, present := rec["author"]; !present || got != nil {
		t.Errorf("author = %#v (present %v), want an explicit null", got, present)
	}
	if got, ok := rec["review_models"].([]any); !ok || len(got) != 0 {
		t.Errorf("review_models = %#v, want []", rec["review_models"])
	}
}
