package spend

import (
	"slices"
	"testing"
)

func phase(id string, usd *float64) Phase {
	return Phase{ExecutionID: "execution-A", LaunchID: id, Finder: "finder-1", Phase: "discovery", USD: usd}
}

func TestProjectionPreservesUnknown(t *testing.T) {
	projection, code := Project("execution-A", []Phase{phase("known", new(0.2)), phase("unknown", nil)})
	if code != "" || projection.Total != nil || projection.KnownSubtotal == nil || *projection.KnownSubtotal != 0.2 {
		t.Fatalf("unknown became a total: %+v, %s", projection, code)
	}
	if !slices.Equal(projection.Unknown, []string{"unknown"}) || projection.InputTokens != nil {
		t.Fatalf("missing usage became zero: %+v", projection)
	}
}

func TestProjectionAddsExactDecimalCosts(t *testing.T) {
	phases := []Phase{phase("one", new(0.1)), phase("two", new(0.2))}
	phases[0].InputTokens = new(int64(10))
	phases[1].InputTokens = new(int64(20))
	projection, code := Project("execution-A", phases)
	if code != "" || projection.Total == nil || *projection.Total != 0.3 {
		t.Fatalf("decimal sum = %+v, %s", projection, code)
	}
	if projection.InputTokens == nil || *projection.InputTokens != 30 || projection.OutputTokens != nil {
		t.Fatalf("token rollup = %+v", projection)
	}
}

func TestProjectionRejectsDuplicateLaunch(t *testing.T) {
	_, code := Project("execution-A", []Phase{phase("same", new(1.0)), phase("same", new(2.0))})
	if code != "bad-phase-usage" {
		t.Fatalf("duplicate launch counted: %q", code)
	}
}

func TestProjectionRejectsForeignExecution(t *testing.T) {
	_, code := Project("execution-B", []Phase{phase("launch", new(1.0))})
	if code != "bad-phase-usage" {
		t.Fatalf("foreign execution counted: %q", code)
	}
}

func TestAuthorization(t *testing.T) {
	cases := []struct {
		name       string
		code       string
		projection Projection
		policy     Policy
		consent    bool
		receipt    bool
	}{
		{name: "over-budget", projection: Projection{Total: new(2.0)}, policy: Policy{Budget: "1"}, code: "budget-exceeded"},
		{name: "consented", projection: Projection{Total: new(2.0)}, policy: Policy{Budget: "1"}, consent: true, receipt: true},
		{name: "personal-lower-bound", projection: Projection{KnownSubtotal: new(2.0)}, policy: Policy{Personal: "1"}, code: "spend-capped"},
		{name: "unknown", policy: Policy{RequireKnown: true}, code: "budget-unknown"},
		{name: "blind-consent", policy: Policy{RequireKnown: true}, consent: true, receipt: true},
		{name: "hard-cap", policy: Policy{EnforceCap: true}, consent: true, code: "unsupported-cap"},
		{name: "decimal-boundary", projection: Projection{Total: new(0.3)}, policy: Policy{Budget: "0.3"}},
		{name: "sub-cent-over-budget", projection: Projection{Total: new(0.12345)}, policy: Policy{Budget: "0.1234"}, code: "budget-exceeded"},
		{name: "sub-cent-equal-budget", projection: Projection{Total: new(0.12345)}, policy: Policy{Budget: "0.12345"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Authorize(tc.projection, tc.policy, tc.consent)
			if got.Code != tc.code || got.Receipt != tc.receipt {
				t.Fatalf("authorization = %+v; want code %q receipt %t", got, tc.code, tc.receipt)
			}
		})
	}
}

func TestTopologyKeepsCrossAndRepairUnknown(t *testing.T) {
	phases, code := CompletePlan("execution-A", 2, []Phase{phase("finder-1-discovery-1", new(0.5))})
	if code != "" || len(phases) != 8 {
		t.Fatalf("bounded topology = %d, %s", len(phases), code)
	}
	projection, code := Project("execution-A", phases)
	if code != "" || projection.Total != nil || len(projection.Unknown) != 7 {
		t.Fatalf("unpriced cross/repair invented: %+v, %s", projection, code)
	}
}

func TestMeanPreservesFetchRounding(t *testing.T) {
	mean, literal := MeanUSD(1, 3)
	if mean != 0.3333333333333333 || literal != "0.3333" {
		t.Fatalf("fetch mean = %v, %q", mean, literal)
	}
}

func TestProjectionAllUnknownIsNeverZeroSubtotal(t *testing.T) {
	projection, code := Project("execution-A", []Phase{phase("first", nil), phase("second", nil)})
	if code != "" || projection.Total != nil || projection.KnownSubtotal != nil {
		t.Fatalf("all-unknown became money: %+v, %s", projection, code)
	}
	if !slices.Equal(projection.Unknown, []string{"first", "second"}) {
		t.Fatalf("unknown phases = %v, want [first second]", projection.Unknown)
	}
	empty, code := Project("execution-A", nil)
	if code != "" || empty.Total != nil || empty.KnownSubtotal != nil {
		t.Fatalf("empty plan became $0: %+v, %s", empty, code)
	}
}

func TestProjectionZeroUSDAndZeroTokensAreKnown(t *testing.T) {
	// A phase priced at $0 whose usage counts are zero is known free work,
	// distinct from an unpriced phase and from missing usage, so it stays
	// in the known subtotal rather than being refused or dropped.
	p := phase("free", new(0.0))
	p.InputTokens = new(int64(0))
	p.OutputTokens = new(int64(0))
	projection, code := Project("execution-A", []Phase{p})
	if code != "" || projection.Total == nil || *projection.Total != 0 || projection.KnownSubtotal == nil ||
		*projection.KnownSubtotal != 0 || projection.InputTokens == nil || *projection.InputTokens != 0 ||
		projection.OutputTokens == nil || *projection.OutputTokens != 0 {
		t.Fatalf("priced $0 phase = %+v, %s; want known 0 with zero tokens present", projection, code)
	}
}

func TestProjectionTokenSumAtMaxInt64(t *testing.T) {
	exact := phase("exact", new(1.0))
	exact.InputTokens = new(int64(9223372036854775807))
	projection, code := Project("execution-A", []Phase{exact})
	if code != "" || projection.InputTokens == nil || *projection.InputTokens != 9223372036854775807 {
		t.Fatalf("exact MaxInt64 token sum = %+v, %s; want 9223372036854775807 present", projection, code)
	}
	over := phase("over", new(1.0))
	over.InputTokens = new(int64(9223372036854775807))
	extra := phase("extra", new(1.0))
	extra.InputTokens = new(int64(1))
	projection, code = Project("execution-A", []Phase{over, extra})
	if code != "" || projection.InputTokens != nil {
		t.Fatalf("overflowing token sum = %+v, %s; want no sum, not a wrapped total", projection, code)
	}
}

func TestProjectionSubCentPriceIsExact(t *testing.T) {
	projection, code := Project("execution-A", []Phase{phase("precise", new(0.12345))})
	if code != "" || projection.Total == nil || *projection.Total != 0.12345 ||
		projection.KnownSubtotal == nil || *projection.KnownSubtotal != 0.12345 {
		t.Fatalf("sub-cent price = %+v, %s; want exactly 0.12345", projection, code)
	}
}

func TestExceedsZeroLimit(t *testing.T) {
	cases := []struct {
		projected string
		limit     string
		want      bool
	}{
		{"1", "0", true},
		{"0", "0", false},
		{"0.30", "0.3", false},
		{"0.31", "0.3", true},
		{"0", "1", false},
	}
	for _, tc := range cases {
		if got := Exceeds(tc.projected, tc.limit); got != tc.want {
			t.Errorf("Exceeds(%q, %q) = %t, want %t", tc.projected, tc.limit, got, tc.want)
		}
	}
}

func TestDecodePhaseTokenNumbersZero(t *testing.T) {
	raw := []byte(`[{"execution_id":"execution-A","launch_id":"one","finder":"finder-1","phase":"discovery","usd":1,"input_tokens":0,"output_tokens":0}]`)
	phases, code := DecodePhases(raw, "execution-A")
	if code != "" || len(phases) != 1 || phases[0].InputTokens == nil || *phases[0].InputTokens != 0 ||
		phases[0].OutputTokens == nil || *phases[0].OutputTokens != 0 {
		t.Fatalf("zero tokens = %+v, %q; want input 0 and output 0 present", phases, code)
	}
}

func TestDecodePhaseTokenNumbersBad(t *testing.T) {
	bad := []string{
		`[{"execution_id":"execution-A","launch_id":"one","finder":"finder-1","phase":"discovery","usd":1,"input_tokens":-1,"output_tokens":0}]`,
		`[{"execution_id":"execution-A","launch_id":"one","finder":"finder-1","phase":"discovery","usd":1,"input_tokens":1.5,"output_tokens":7}]`,
	}
	for _, raw := range bad {
		phases, code := DecodePhases([]byte(raw), "execution-A")
		if code != "bad-phase-usage" || phases != nil {
			t.Errorf("bad tokens %s = %+v, %q; want bad-phase-usage refusal", raw, phases, code)
		}
	}
}

func TestDecodePhaseTokenNumbers(t *testing.T) {
	raw := []byte(`[{"execution_id":"execution-A","launch_id":"one","finder":"finder-1","phase":"discovery","usd":2,"input_tokens":1e3,"output_tokens":9223372036854775807.0}]`)
	phases, code := DecodePhases(raw, "execution-A")
	if code != "" || len(phases) != 1 || phases[0].InputTokens == nil || *phases[0].InputTokens != 1000 ||
		phases[0].OutputTokens == nil || *phases[0].OutputTokens != 9223372036854775807 {
		t.Fatalf("integral phase tokens = %+v, %q", phases, code)
	}
}
