package fetchcore

import (
	"slices"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
)

var capabilityKeys = []string{
	"provider", core.CapabilityFetch, core.CapabilityPost, core.CapabilityInlineAnchors,
	core.CapabilityApprove, core.CapabilityRequestChanges, core.CapabilityThreadResolution,
	"review_verdicts", "unsupported",
}

func allProviders() []string {
	return []string{providerGitHub, providerGitLab, "gitcafe", "forgejo", "bitbucket", "azure"}
}

func postsTo(provider string) bool {
	return provider == providerGitHub || provider == providerGitLab || provider == "forgejo" ||
		provider == "bitbucket" || provider == "azure"
}

func TestCapabilityWire(t *testing.T) {
	t.Parallel()
	for _, provider := range append(allProviders(), "codeberg") {
		t.Run(provider, func(t *testing.T) {
			t.Parallel()
			checkCapabilityWire(t, provider)
		})
	}
}

func checkCapabilityWire(t *testing.T, provider string) {
	t.Helper()
	caps := core.CapabilitiesFor(provider)
	obj := capabilityWire(provider)
	if !slices.Equal(obj.Keys, capabilityKeys) {
		t.Fatalf("keys = %v, want %v", obj.Keys, capabilityKeys)
	}
	checkCapabilityValue(t, obj, "provider", caps.Provider)
	for _, field := range []struct {
		key  string
		want bool
	}{
		{key: core.CapabilityFetch, want: caps.Fetch},
		{key: core.CapabilityPost, want: caps.Post},
		{key: core.CapabilityInlineAnchors, want: caps.InlineAnchors},
		{key: core.CapabilityApprove, want: caps.Approve},
		{key: core.CapabilityRequestChanges, want: caps.RequestChanges},
		{key: core.CapabilityThreadResolution, want: caps.ThreadResolution},
		{key: "review_verdicts", want: caps.Approve && caps.RequestChanges},
	} {
		checkCapabilityValue(t, obj, field.key, field.want)
	}
	checkUnsupported(t, obj, caps)
}

func checkUnsupported(t *testing.T, obj *jq.Obj, caps core.HostCapabilities) {
	t.Helper()
	raw, ok := obj.Get("unsupported")
	unsupported, isObj := raw.(*jq.Obj)
	if !ok || !isObj || unsupported == nil {
		t.Fatalf("unsupported = %v, want an object", raw)
	}
	want := map[string]string{}
	for _, gap := range caps.Unsupported() {
		want[gap.Capability] = gap.Reason
	}
	gotKeys := slices.Sorted(slices.Values(unsupported.Keys))
	wantKeys := slices.Sorted(slices.Values(mapKeys(want)))
	if !slices.Equal(gotKeys, wantKeys) {
		t.Fatalf("unsupported keys = %v, want %v", unsupported.Keys, wantKeys)
	}
	for _, key := range wantKeys {
		checkAbsentCapability(t, obj, unsupported, key, want[key])
	}
}

func mapKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for key := range m {
		out = append(out, key)
	}
	return out
}

func checkCapabilityValue(t *testing.T, obj *jq.Obj, key string, want any) {
	t.Helper()
	if got, _ := obj.Get(key); got != want {
		t.Errorf("%s = %v, want %v", key, got, want)
	}
}

func TestCapabilitiesMatchPostGate(t *testing.T) {
	t.Parallel()
	for _, provider := range allProviders() {
		if got, want := core.CapabilitiesFor(provider).Post, postsTo(provider); got != want {
			t.Errorf("CapabilitiesFor(%s).Post = %v, want %v", provider, got, want)
		}
	}
}

func checkAbsentCapability(t *testing.T, obj, unsupported *jq.Obj, key, reason string) {
	t.Helper()
	if got, _ := unsupported.Get(key); got != reason {
		t.Errorf("unsupported[%q] = %v, want %q", key, got, reason)
	}
	if got, _ := obj.Get(key); got != false {
		t.Errorf("unsupported names %q while the capability reads %v", key, got)
	}
}
