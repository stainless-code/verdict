package main

import (
	"bytes"
	"cmp"
	"errors"
	"go/parser"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stainless-code/verdict/internal/testkit"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// answers replies with each status in turn and repeats the last. Status 0 is a
// connection that fails.
func answers(calls *int, statuses ...int) transport {
	return func(req *http.Request) (*http.Response, error) {
		status := statuses[min(*calls, len(statuses)-1)]
		*calls++
		if status == 0 {
			return nil, errors.New("connection refused")
		}
		if status == noAnswer {
			return nil, os.ErrDeadlineExceeded
		}
		return &http.Response{StatusCode: status, Body: http.NoBody, Request: req, Header: http.Header{}}, nil
	}
}

const noAnswer = -1

type askCase struct {
	name     string
	url      string
	problem  string
	note     string
	statuses []int
	calls    int
	waited   time.Duration
	gone     bool
}

func TestAskIsPatientAndThenFails(t *testing.T) {
	t.Parallel()
	const (
		mine   = "https://stainless-code.com/verdict/page"
		theirs = "https://tool.example/install.sh"
		silent = "https://www.codebuddy.ai/docs"
	)
	for _, tc := range []askCase{
		{name: "answers", url: mine, statuses: []int{200}, calls: 1},
		{name: "slow for a moment", url: mine, statuses: []int{0, 503, 200}, calls: 3, waited: 9 * time.Second},
		{name: "a release still uploading", url: mine, statuses: []int{404, 200}, calls: 2, waited: 3 * time.Second},
		{name: "gone", url: mine, statuses: []int{404}, calls: 5, waited: 45 * time.Second, problem: "HTTP 404 after 5 tries", gone: true},
		{name: "ours in trouble is not gone", url: mine, statuses: []int{404, 503}, calls: 5, waited: 45 * time.Second, problem: "HTTP 503 after 5 tries"},
		{name: "ours must open for a script", url: mine, statuses: []int{403}, calls: 5, waited: 45 * time.Second, problem: "HTTP 403 after 5 tries"},
		{name: "theirs may turn scripts away", url: theirs, statuses: []int{403}, calls: 1, note: "answers a script with HTTP 403, so open it by hand"},
		{name: "no answer in time", url: theirs, statuses: []int{noAnswer}, calls: 5, waited: 45 * time.Second, problem: `Get "` + theirs + `": i/o timeout after 5 tries`},
		{name: "a host that never answers scripts", url: silent, statuses: []int{noAnswer}, calls: 1, note: "leaves a script without an answer, so open it by hand"},
		{name: "a page gone from such a host", url: silent, statuses: []int{404}, calls: 5, waited: 45 * time.Second, problem: "HTTP 404 after 5 tries", gone: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) { checkAsk(t, &tc) })
		})
	}
}

func checkAsk(t *testing.T, tc *askCase) {
	t.Helper()
	calls := 0
	a := newAsker(t.TempDir(), defaultTries, defaultPause)
	a.client.Transport = answers(&calls, tc.statuses...)
	start := time.Now()
	got := a.all(t.Context(), []address{{url: tc.url}})[0]
	if got.problem != tc.problem || got.note != tc.note || got.gone != tc.gone {
		t.Errorf("problem %q note %q gone %v, want %q, %q and %v", got.problem, got.note, got.gone, tc.problem, tc.note, tc.gone)
	}
	if calls != tc.calls || time.Since(start) != tc.waited {
		t.Errorf("%d requests over %s, want %d over %s", calls, time.Since(start), tc.calls, tc.waited)
	}
}

// A pull request adds a page and its link together, so an address on this
// repository's main branch is read from the checkout and never asked for.
func TestAskReadsOwnMainFromTheCheckout(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "new.md"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	a := newAsker(root, 1, 0)
	a.client.Transport = answers(&calls, 200)
	got := a.all(t.Context(), []address{
		{url: "https://github.com/stainless-code/verdict/blob/main/new.md?plain=1"},
		{url: "https://raw.githubusercontent.com/stainless-code/verdict/main/gone.svg"},
	})
	if got[0].problem != "" || got[1].problem != "this checkout has no gone.svg" || calls != 0 {
		t.Fatalf("got %q and %q after %d requests", got[0].problem, got[1].problem, calls)
	}
}

// A site that answers for a page it no longer has sends the reader to its front
// page or to a section above.
func TestAPageThatLeadsElsewhereIsGone(t *testing.T) {
	t.Parallel()
	const site = "https://stainless-code.com/verdict/"
	for _, tc := range []struct {
		asked, got string
		gone       bool
	}{
		{site + "docs/install", site + "docs/install/", false},
		{site + "docs/install", site + "install", true},
		{site + "docs/install", "https://stainless-code.com/", true},
		{"https://tool.example/cli/install", "https://tool.example/", true},
		{"https://tool.example/cli/install", "https://tool.example/cli", true},
		{"https://tool.example/cli/install", "https://docs.tool.example/en/install.html", false},
		{"https://github.com/stainless-code/verdict/releases/latest", "https://github.com/stainless-code/verdict/releases/tag/v1", false},
	} {
		asked, err := url.Parse(tc.asked)
		got, gotErr := url.Parse(tc.got)
		if err := cmp.Or(err, gotErr); err != nil {
			t.Fatal(err)
		}
		if elsewhere(asked, got) != tc.gone {
			t.Errorf("%s leading to %s: gone = %v, want %v", tc.asked, tc.got, !tc.gone, tc.gone)
		}
	}
}

// builtSite writes empty pages the way the docs build lays them out.
func builtSite(t *testing.T) string {
	t.Helper()
	site := t.TempDir()
	for _, page := range []string{"index.html", "rules.html", "start/quickstart/index.html", "llms.txt"} {
		path := filepath.Join(site, filepath.FromSlash(page))
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o750), os.WriteFile(path, nil, 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	return site
}

// A pull request brings a page of the docs and the link to it together too, so
// with a built site an address of the docs is looked up there.
func TestAskReadsOwnDocsFromTheBuiltSite(t *testing.T) {
	t.Parallel()
	const docs = "https://stainless-code.com/verdict"
	site := builtSite(t)
	for _, tc := range []struct {
		url     string
		problem string
		site    string
		calls   int
	}{
		{url: docs, site: site},
		{url: docs + "/", site: site},
		{url: docs + "/rules", site: site},
		{url: docs + "/rules?view=1", site: site},
		{url: docs + "/start/quickstart", site: site},
		{url: docs + "/llms.txt", site: site},
		{url: docs + "/start", site: site, problem: "the built site has no page /start"},
		{url: docs + "/gone", site: site, problem: "the built site has no page /gone"},
		{url: docs + "/gone", calls: 1},
		{url: docs + "-other", site: site, calls: 1},
		{url: "https://stainless-code.com/brand", site: site, calls: 1},
		{url: "https://tool.example/verdict/gone", site: site, calls: 1},
	} {
		calls := 0
		a := newAsker(t.TempDir(), 1, 0)
		a.site = tc.site
		a.client.Transport = answers(&calls, 200)
		if got := a.all(t.Context(), []address{{url: tc.url}})[0]; got.problem != tc.problem || got.gone != (tc.problem != "") || calls != tc.calls {
			t.Errorf("%s with site %q: problem %q gone %v after %d requests, want %q after %d",
				tc.url, tc.site, got.problem, got.gone, calls, tc.problem, tc.calls)
		}
	}
}

func TestOursAreAskedFirst(t *testing.T) {
	t.Parallel()
	var asked []string
	a := newAsker(t.TempDir(), 1, 0)
	a.client.Transport = transport(func(req *http.Request) (*http.Response, error) {
		asked = append(asked, req.URL.Host)
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody, Request: req, Header: http.Header{}}, nil
	})
	got := a.oursFirst(t.Context(), []address{{url: "https://a.example/"}, {url: "https://stainless-code.com/"}})
	if want := []string{"stainless-code.com", "a.example"}; !slices.Equal(asked, want) || len(got) != 2 {
		t.Fatalf("asked %q for %d results, want %q", asked, len(got), want)
	}
}

func TestReportFailsOnOursAndUnderStrictOnTheirs(t *testing.T) {
	t.Parallel()
	mine := result{url: "https://stainless-code.com/x", places: []string{"README.md"}, problem: "HTTP 404", gone: true}
	down := result{url: "https://stainless-code.com/x", places: []string{"README.md"}, problem: "HTTP 503"}
	theirs := result{url: "https://tool.example/x", places: []string{"the agent catalog (x)"}, problem: "HTTP 404", gone: true}
	const (
		warnedDown   = "warning: https://stainless-code.com/x: HTTP 503 (printed by README.md)\n"
		brokenDown   = "broken: https://stainless-code.com/x: HTTP 503 (printed by README.md)\n"
		brokenMine   = "broken: https://stainless-code.com/x: HTTP 404 (printed by README.md)\n"
		warnedTheirs = "warning: https://tool.example/x: HTTP 404 (printed by the agent catalog (x))\n"
		brokenTheirs = "broken: https://tool.example/x: HTTP 404 (printed by the agent catalog (x))\n"
	)
	for _, tc := range []struct {
		name   string
		stderr string
		in     []result
		strict bool
		code   int
	}{
		{name: "ours", in: []result{mine}, code: 1, stderr: brokenMine},
		{name: "ours in trouble", in: []result{down}, code: 0, stderr: warnedDown},
		{name: "ours in trouble under strict", in: []result{down}, strict: true, code: 1, stderr: brokenDown},
		{name: "theirs", in: []result{theirs}, code: 0, stderr: warnedTheirs},
		{name: "theirs under strict", in: []result{theirs}, strict: true, code: 1, stderr: brokenTheirs},
		{name: "a warning after a failure", in: []result{mine, theirs}, code: 1, stderr: brokenMine + warnedTheirs},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var stdout, stderr bytes.Buffer
			if code := report(&stdout, &stderr, tc.in, tc.strict); code != tc.code || stderr.String() != tc.stderr {
				t.Fatalf("exit %d, stderr %q; want %d, %q", code, stderr.String(), tc.code, tc.stderr)
			}
		})
	}
}

func TestAddressesInText(t *testing.T) {
	t.Parallel()
	for text, want := range map[string][]string{
		"see [the guide](https://a.dev/guide).":                {"https://a.dev/guide"},
		"| `curl -fsSL https://a.dev/i.sh \\| sh` |":           {"https://a.dev/i.sh"},
		"<https://a.dev/x>, https://b.dev/y#part.":             {"https://a.dev/x", "https://b.dev/y"},
		"pass https://github.com/<owner>/<repo>/pull/<n>":      nil,
		"https://dev.azure.com/{org} and https://$HOST/x":      nil,
		"https://a.dev/%[5]s/install.sh":                       nil,
		"https://a.dev/%s and https://a.dev/%d.sh":             nil,
		`https://github\.com/x and https://(?:[a-z]+)`:         nil,
		"https://github.com/acme/app and http://localhost/x":   nil,
		"https://github.com/OWNER/REPO/pull/12":                nil,
		"http://localhost:11434/v1":                            nil,
		"https://a.dev/a%20page":                               {"https://a.dev/a%20page"},
		"sh -c \"$(curl -L https://a.dev/install.sh)\" | bash": {"https://a.dev/install.sh"},
	} {
		if got := named(text); !slices.Equal(got, want) {
			t.Errorf("%q names %q, want %q", text, got, want)
		}
	}
}

func TestAddressesInGoStrings(t *testing.T) {
	t.Parallel()
	for src, want := range map[string][]string{
		`"https://a.dev/" + "one"`:         {"https://a.dev/one"},
		`"https://a.dev/" + version`:       nil,
		`version + " at https://a.dev/x"`:  {"https://a.dev/x"},
		`"see " + link("https://a.dev/x")`: {"https://a.dev/x"},
	} {
		expr, err := parser.ParseExpr(src)
		if err != nil {
			t.Fatal(err)
		}
		c := &collector{places: map[string][]string{}}
		c.goFile(expr, "here")
		if got := slices.Sorted(maps.Keys(c.places)); !slices.Equal(got, want) {
			t.Errorf("%s names %q, want %q", src, got, want)
		}
	}
}

func named(text string) []string {
	c := &collector{places: map[string][]string{}}
	c.add(text, "here")
	return slices.Sorted(maps.Keys(c.places))
}

func shipped(t *testing.T) map[string][]string {
	t.Helper()
	found, err := collect(t.Context(), filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	places := map[string][]string{}
	for _, addr := range found {
		places[addr.url] = addr.places
	}
	return places
}

// The docs site served neither installer for weeks while the README, the
// Procedure and the skill printed its address, so every one of them names the
// release asset.
func TestInstallCommandsNameTheReleaseAssets(t *testing.T) {
	t.Parallel()
	places := shipped(t)
	for address, want := range map[string][]string{
		"https://github.com/stainless-code/verdict/releases/latest/download/install.sh": {
			"README.md", "procedure/PROCEDURE.md", "skills/verdict/scripts/verdict", "internal/core/upgrade/service.go",
		},
		"https://github.com/stainless-code/verdict/releases/latest/download/install.ps1": {"README.md"},
		"https://stainless-code.com/verdict/install.sh":                                  nil,
		"https://stainless-code.com/verdict/install.ps1":                                 nil,
		"https://claude.ai/install.sh": {
			"internal/core/doctor/machine.go", "verdict init --ci github", "verdict init --ci forgejo", "verdict init --ci gitlab", "the agent catalog (claude)",
		},
	} {
		missing := slices.DeleteFunc(want, func(place string) bool { return slices.Contains(places[address], place) })
		if len(missing) > 0 || want == nil && len(places[address]) > 0 {
			t.Errorf("%s is printed by %q, missing %q", address, places[address], missing)
		}
	}
}

// Each of these held a dead address in a trial and nobody noticed.
func TestEveryPlaceThatPrintsAnAddressIsRead(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	places := []string{
		"CONTRIBUTING.md", "install.sh", "docs/manual.md", "schemas/README.md", "clients/new/README.md",
		"apps/docs/content/01-docs/page.mdx",
	}
	for _, name := range textRoots {
		places = append(places, strings.NewReplacer("*", "any").Replace(name))
	}
	for i, place := range places {
		if filepath.Ext(place) == "" {
			places[i] = place + "/any.txt"
		}
		testkit.WriteFile(t, filepath.Join(root, filepath.FromSlash(places[i])), "https://a.dev/"+places[i])
	}
	read := readText(t, root)
	for _, place := range places {
		if len(read["https://a.dev/"+place]) == 0 {
			t.Errorf("the address in %s is not read", place)
		}
	}
}

func readText(t *testing.T, root string) map[string][]string {
	t.Helper()
	c := &collector{places: map[string][]string{}}
	if err := c.text(root); err != nil {
		t.Fatal(err)
	}
	return c.places
}

func TestEveryExceptionIsStillPrinted(t *testing.T) {
	t.Parallel()
	c := collected(t)
	for address := range notAsked {
		if len(c.places[address]) == 0 {
			t.Errorf("notAsked excuses %s, which nothing prints any more", address)
		}
	}
	printed := strings.Join(slices.Collect(maps.Keys(c.places)), "\n")
	for host := range silentHosts {
		if !strings.Contains(printed, "https://"+host+"/") {
			t.Errorf("silentHosts excuses %s, which nothing prints any more", host)
		}
	}
}

func collected(t *testing.T) *collector {
	t.Helper()
	c := &collector{places: map[string][]string{}}
	root := filepath.Join("..", "..")
	if err := errors.Join(c.text(root), c.binary(t.Context(), root)); err != nil {
		t.Fatal(err)
	}
	return c
}
