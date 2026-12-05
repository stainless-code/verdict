package query

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/core"
)

type verbCase struct {
	name string
	verb string
	want string
}

var verbCases = []verbCase{
	{name: "dashboard", verb: "dashboard", want: "dashboard: "},
	{name: "serve default", verb: "", want: "serve: "},
}

func assertWarningsStartWith(t *testing.T, warnings []string, want string) {
	t.Helper()
	if !slices.ContainsFunc(warnings, func(w string) bool { return strings.HasPrefix(w, want) }) {
		t.Errorf("warnings = %q, want one starting %q", warnings, want)
	}
}

func assertNoServeWarnings(t *testing.T, warnings []string, verb string) {
	t.Helper()
	if verb == "" {
		return
	}
	if slices.ContainsFunc(warnings, func(w string) bool { return strings.HasPrefix(w, "serve:") }) {
		t.Errorf("warnings = %q, want no serve: prefix from a %s layer", warnings, verb)
	}
}

// TestLayerWarningsNameTheCallerVerb proves one layer names the verb it was
// built for in its warnings, and a layer built without one still names
// serve: the bundle-cap warning fires either way over the two-bundle fixture.
func TestLayerWarningsNameTheCallerVerb(t *testing.T) {
	t.Parallel()
	dir, _ := fixture(t)
	for _, tc := range verbCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			layer := New(Snapshot{
				Version: "1.2.3",
				Roots:   []Root{{Path: dir}},
				Runtime: &core.Runtime{Now: fixedNow},
			}, Options{Check: "critical", MaxBundles: 1, Verb: tc.verb})
			view, err := layer.Bundles(context.Background(), "")
			if err != nil {
				t.Fatal(err)
			}
			assertWarningsStartWith(t, view.Warnings, tc.want+"bundle cap 1 reached")
			assertNoServeWarnings(t, view.Warnings, tc.verb)
		})
	}
}

// TestDiscoverWarningsNameTheCallerVerb proves a scan names its caller in
// its limit warning, and defaults to serve.
func TestDiscoverWarningsNameTheCallerVerb(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	makeRepo(t, root, ".")
	makeRepo(t, root, "a")
	makeRepo(t, root, "b")
	for _, tc := range verbCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := Discover(root, DiscoveryOptions{
				Depth: 5, MaxVisits: 1, MaxRepos: 10, Now: time.Now(), Verb: tc.verb,
			})
			if err != nil {
				t.Fatal(err)
			}
			assertWarningsStartWith(t, got.Warnings, tc.want+"max visits 1 reached")
		})
	}
}
