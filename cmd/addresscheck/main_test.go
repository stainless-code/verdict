package main

import (
	"bytes"
	"errors"
	"go/parser"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"
	"time"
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
		return &http.Response{StatusCode: status, Body: http.NoBody, Request: req, Header: http.Header{}}, nil
	}
}

type askCase struct {
	name     string
	url      string
	problem  string
	note     string
	statuses []int
	calls    int
	waited   time.Duration
}

func TestAskIsPatientAndThenFails(t *testing.T) {
	t.Parallel()
	const (
		mine   = "https://stainless-code.com/verdict/page"
		theirs = "https://tool.example/install.sh"
	)
	for _, tc := range []askCase{
		{name: "answers", url: mine, statuses: []int{200}, calls: 1},
		{name: "slow for a moment", url: mine, statuses: []int{0, 503, 200}, calls: 3, waited: 9 * time.Second},
		{name: "a release still uploading", url: mine, statuses: []int{404, 200}, calls: 2, waited: 3 * time.Second},
		{name: "gone", url: mine, statuses: []int{404}, calls: 5, waited: 45 * time.Second, problem: "HTTP 404 after 5 tries"},
		{name: "ours must open for a script", url: mine, statuses: []int{403}, calls: 5, waited: 45 * time.Second, problem: "HTTP 403 after 5 tries"},
		{name: "theirs may turn scripts away", url: theirs, statuses: []int{403}, calls: 1, note: "answers a script with HTTP 403, so open it by hand"},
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
	if got.problem != tc.problem || got.note != tc.note {
		t.Errorf("problem %q note %q, want %q and %q", got.problem, got.note, tc.problem, tc.note)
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
	mine := result{url: "https://stainless-code.com/x", places: []string{"README.md"}, problem: "HTTP 404"}
	theirs := result{url: "https://tool.example/x", places: []string{"the agent catalog (x)"}, problem: "HTTP 404"}
	const (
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
		"see [the guide](https://a.example/guide).":                {"https://a.example/guide"},
		"| `curl -fsSL https://a.example/i.sh \\| sh` |":           {"https://a.example/i.sh"},
		"<https://a.example/x>, https://b.example/y#part.":         {"https://a.example/x", "https://b.example/y"},
		"pass https://github.com/<owner>/<repo>/pull/<n>":          nil,
		"https://dev.azure.com/{org} and https://$HOST/x":          nil,
		"https://a.example/%[5]s/install.sh":                       nil,
		"https://a.example/%s and https://a.example/%d.sh":         nil,
		"https://a.example/a%20page":                               {"https://a.example/a%20page"},
		"sh -c \"$(curl -L https://a.example/install.sh)\" | bash": {"https://a.example/install.sh"},
	} {
		if got := named(text); !slices.Equal(got, want) {
			t.Errorf("%q names %q, want %q", text, got, want)
		}
	}
}

func TestAddressesInGoStrings(t *testing.T) {
	t.Parallel()
	for src, want := range map[string][]string{
		`"https://a.example/" + "one"`:        {"https://a.example/one"},
		`"https://a.example/" + version`:      nil,
		`version + " at https://a.example/x"`: {"https://a.example/x"},
	} {
		expr, err := parser.ParseExpr(src)
		if err != nil {
			t.Fatal(err)
		}
		text, ok := constantText(expr)
		if got := named(text); !ok || !slices.Equal(got, want) {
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
	for url, want := range map[string][]string{
		"https://github.com/stainless-code/verdict/releases/latest/download/install.sh": {
			"README.md", "procedure/PROCEDURE.md", "skills/verdict/scripts/verdict", "internal/core/upgrade/service.go",
		},
		"https://github.com/stainless-code/verdict/releases/latest/download/install.ps1": {"README.md"},
		"https://stainless-code.com/verdict/install.sh":                                  nil,
		"https://stainless-code.com/verdict/install.ps1":                                 nil,
		"https://claude.ai/install.sh": {
			"verdict init --ci github", "verdict init --ci forgejo", "verdict init --ci gitlab", "the agent catalog (claude)",
		},
	} {
		if !slices.Equal(places[url], want) {
			t.Errorf("%s is printed by %q, want %q", url, places[url], want)
		}
	}
}

func TestEveryExceptionIsStillPrinted(t *testing.T) {
	t.Parallel()
	c := &collector{places: map[string][]string{}}
	root := filepath.Join("..", "..")
	if err := c.text(root); err != nil {
		t.Fatal(err)
	}
	if err := c.binary(t.Context(), root); err != nil {
		t.Fatal(err)
	}
	for url := range notAsked {
		if len(c.places[url]) == 0 {
			t.Errorf("notAsked excuses %s, which nothing prints any more", url)
		}
	}
}
