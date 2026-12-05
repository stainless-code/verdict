package query

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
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

// TestServeRefusalSpellingsArePinned pins the four refusal messages a serve
// layer has always emitted, byte for byte: naming the caller must not move
// serve's spelling (a space, not a colon, before cost/precision/compare).
func TestServeRefusalSpellingsArePinned(t *testing.T) {
	t.Parallel()
	dir, _ := fixture(t)
	layer := newLayer(dir)
	rootID := RootID(mustAbs(t, dir))

	_, costErr := layer.Cost(context.Background(), "invalid")
	var costRef *core.RefusalError
	if !errors.As(costErr, &costRef) {
		t.Fatalf("Cost error = %T, want *core.RefusalError", costErr)
	}
	if want := `serve cost by "invalid" is unsupported (want repo, week, or model)`; costRef.Message != want {
		t.Errorf("Cost message = %q, want %q", costRef.Message, want)
	}

	_, precErr := layer.Precision(context.Background(), "invalid")
	var precRef *core.RefusalError
	if !errors.As(precErr, &precRef) {
		t.Fatalf("Precision error = %T %v, want *core.RefusalError", precErr, precErr)
	}
	if want := `serve precision by "invalid" is unsupported (want category or tier)`; precRef.Message != want {
		t.Errorf("Precision message = %q, want %q", precRef.Message, want)
	}

	_, cmpErr := layer.Compare(context.Background(), rootID, "1234", "local-missing")
	var cmpRef *core.RefusalError
	if !errors.As(cmpErr, &cmpRef) {
		t.Fatalf("Compare error = %T %v, want *core.RefusalError", cmpErr, cmpErr)
	}
	if want := `serve compare: baseline "local-missing" is not a bundle in this served root (fetch, record, or post that bundle first)`; cmpRef.Message != want {
		t.Errorf("Compare message = %q, want %q", cmpRef.Message, want)
	}

	bad := layer.badBaseline("local-missing", "it resolves outside this served root")
	if want := `serve compare: baseline "local-missing" must name a bundle in this served root: it resolves outside this served root`; bad.Message != want {
		t.Errorf("badBaseline message = %q, want %q", bad.Message, want)
	}
}

// TestRegistryHitRendersTheCallersVerb proves one registry entry per path
// and scan limits serves every caller: a warm serve scan answers a dashboard
// lookup from cache (no directory reads through the walk seam) and renders
// its stored scan warning under dashboard's name.
func TestRegistryHitRendersTheCallersVerb(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	makeRepo(t, root, ".")
	makeRepo(t, root, "a")
	makeRepo(t, root, "b")
	registryPath := filepath.Join(t.TempDir(), "projects.json")
	reads := 0
	serveOpts := DiscoveryOptions{
		Depth: 5, MaxVisits: 1, MaxRepos: 10, Now: discoveryNow(),
		ReadDir: countingReadDir(&reads),
	}
	if _, err := DiscoverCached(root, serveOpts, registryPath, false, false); err != nil {
		t.Fatal(err)
	}
	readsAfterServe := reads
	dashOpts := serveOpts
	dashOpts.Verb = "dashboard"
	got, err := DiscoverCached(root, dashOpts, registryPath, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Cached {
		t.Fatalf("dashboard discovery = %+v, want a cache hit on serve's entry", got)
	}
	if reads != readsAfterServe {
		t.Errorf("directory reads = %d after the dashboard hit, want %d (zero rescans)", reads, readsAfterServe)
	}
	assertWarningsStartWith(t, got.Warnings, "dashboard: max visits 1 reached")
	assertNoServeWarnings(t, got.Warnings, "dashboard")
}

// TestLegacyRegistryRebuildsOnce proves a registry file from an older or
// newer schema rebuilds silently under schema 2 and then hits: nothing is
// corrupt, so no caller gains a warning line, and the version bump is what
// stops an older binary replaying warnings stored in the new form.
func TestLegacyRegistryRebuildsOnce(t *testing.T) {
	t.Parallel()
	for _, version := range []string{"1", "9"} {
		t.Run("schema "+version, func(t *testing.T) {
			t.Parallel()
			testLegacyRegistryRebuildsOnce(t, version)
		})
	}
}

func testLegacyRegistryRebuildsOnce(t *testing.T, version string) {
	t.Helper()
	root := t.TempDir()
	makeRepo(t, root, ".")
	registryPath := filepath.Join(t.TempDir(), "projects.json")
	seed := legacyRegistrySeed(root, version)
	if err := os.WriteFile(registryPath, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	opts := DiscoveryOptions{Depth: 1, Now: discoveryNow(), Verb: "dashboard"}
	first, err := DiscoverCached(root, opts, registryPath, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if first.Cached {
		t.Fatalf("first discovery = %+v, want a rebuild of the legacy file", first)
	}
	if len(first.Warnings) != 0 {
		t.Errorf("first warnings = %q, want none: a schema switch rebuilds silently", first.Warnings)
	}
	raw, err := os.ReadFile(registryPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"schema_version":"2"`) {
		t.Fatalf("registry after rebuild = %s, want schema_version 2", raw)
	}
	second, err := DiscoverCached(root, opts, registryPath, false, false)
	if err != nil {
		t.Fatal(err)
	}
	assertCached(t, &second)
}

// legacyRegistrySeed renders a registry file from another schema. A
// schema-1 entry carries its warnings as plain strings, the shape a full
// decode into the schema-2 form would reject before ever reaching the
// version check.
func legacyRegistrySeed(root, version string) string {
	if version != "1" {
		return `{"schema_version":"` + version + `","roots":[]}`
	}
	quoted := strconv.Quote(root)
	return `{"schema_version":"1","roots":[{"scanned_at":"2026-11-12T09:00:00Z","path":` + quoted +
		`,"repos":[` + quoted + `],"warnings":[` + strconv.Quote("serve: max visits 1 reached at "+root) +
		`],"depth":1,"max_visits":20000,"max_repos":500,"visits":1,"symlinks":0,"skipped_patterns":0,"truncated":true}]}`
}

func assertCached(t *testing.T, got *Discovery) {
	t.Helper()
	if !got.Cached {
		t.Fatalf("discovery = %+v, want a hit on the rebuilt entry", got)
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
