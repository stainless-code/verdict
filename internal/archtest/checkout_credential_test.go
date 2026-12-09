package archtest

// Guard for the token a checkout leaves behind. `actions/checkout` writes the
// job's token into .git/config unless persist-credentials is false, and every
// later step of the job, third-party actions and `go install` builds among
// them, can read it there. A job that needs git to authenticate says so with an
// entry in persistedCheckouts, and a reason a reviewer can weigh. The module
// has no YAML parser, so these read lines, and a checkout written in a way they
// cannot read is refused rather than skipped.

import (
	"slices"
	"strings"
	"testing"
)

// persistedCheckouts are the "workflow job" pairs allowed to keep a checkout
// credential, each with the reason. The release job once held the only entry:
// scripts/release.sh now pushes the release tag with a helper that reads
// GITHUB_TOKEN from the environment, so the list is empty.
var persistedCheckouts = map[string]string{}

// TestCheckoutsPersistNoCredential fails when a job of any workflow checks out
// without persist-credentials: false and is not allowlisted.
func TestCheckoutsPersistNoCredential(t *testing.T) {
	checkouts, persisting := workflowCheckouts(t)
	if checkouts == 0 {
		t.Fatal("no checkout found in any workflow: the guard would pass on nothing")
	}
	for where := range persisting {
		if persistedCheckouts[where] == "" {
			t.Errorf("%s: a checkout leaves its token in .git/config for every later step. Set "+
				"`persist-credentials: false` under its `with:`, or add the job to persistedCheckouts with a reason", where)
		}
	}
	for where, reason := range persistedCheckouts {
		switch {
		case strings.TrimSpace(reason) == "":
			t.Errorf("persistedCheckouts[%q] has no reason", where)
		case !persisting[where]:
			t.Errorf("persistedCheckouts[%q] allows a job that persists no credential; remove it", where)
		}
	}
}

// workflowCheckouts counts the checkout steps of every workflow and names the
// "workflow job" pairs whose checkout keeps its credential.
func workflowCheckouts(t *testing.T) (int, map[string]bool) {
	t.Helper()
	checkouts := 0
	persisting := map[string]bool{}
	for _, name := range workflowFiles(t) {
		for id, job := range workflowLines(t, name) {
			found, persists := jobCheckouts(job)
			checkouts += found
			if persists {
				persisting[name+" "+id] = true
			}
		}
	}
	return checkouts, persisting
}

// jobCheckouts counts a job's checkout steps and reports whether one keeps its
// credential.
func jobCheckouts(job []string) (found int, persists bool) {
	for _, step := range jobSteps(job) {
		if isCheckoutStep(step) {
			found++
			persists = persists || !dropsCredential(step)
		}
	}
	return found, persists
}

// TestCheckoutGuardReadsStepLayouts pins what counts as dropping the credential
// to literals, so a spelling the guard cannot read is refused.
func TestCheckoutGuardReadsStepLayouts(t *testing.T) {
	const pin = "actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7"
	for _, tc := range []struct {
		name string
		step string
		want bool
	}{
		{"false", "      - uses: " + pin + "\n        with:\n          persist-credentials: false", true},
		{"named step", "      - name: Checkout\n        uses: " + pin + "\n        with:\n          fetch-depth: 0\n          persist-credentials: false", true},
		{"false then others", "      - uses: " + pin + "\n        with:\n          persist-credentials: false\n          fetch-tags: true", true},
		{"false with a note", "      - uses: " + pin + "\n        with:\n          persist-credentials: false # release.sh pushes with a helper", true},
		{"absent", "      - uses: " + pin, false},
		{"absent with other inputs", "      - uses: " + pin + "\n        with:\n          fetch-depth: 0", false},
		{"true", "      - uses: " + pin + "\n        with:\n          persist-credentials: true", false},
		{"quoted", "      - uses: " + pin + "\n        with:\n          persist-credentials: \"false\"", false},
		{"expression", "      - uses: " + pin + "\n        with:\n          persist-credentials: ${{ false }}", false},
		{"under the wrong key", "      - uses: " + pin + "\n        env:\n          persist-credentials: false", false},
	} {
		step := strings.Split(tc.step, "\n")
		if !isCheckoutStep(step) {
			t.Errorf("%s: not read as a checkout step", tc.name)
			continue
		}
		// A step ends where the next begins, as jobSteps splits them.
		if got := dropsCredential(jobSteps(step)[0]); got != tc.want {
			t.Errorf("%s: dropsCredential = %t; want %t", tc.name, got, tc.want)
		}
	}
	if isCheckoutStep(strings.Split("      - uses: actions/setup-go@d8cbb8045d7f43706b9177cceb36c1f91a6644d5", "\n")) {
		t.Error("a setup step read as a checkout")
	}
}

func isCheckoutStep(step []string) bool {
	return slices.ContainsFunc(step, func(line string) bool {
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "- "))
		return strings.HasPrefix(line, "uses: actions/checkout@")
	})
}

// dropsCredential reports whether the step's own `with:` block, at the indent
// of the step's keys, sets persist-credentials to the bare word false.
func dropsCredential(step []string) bool {
	in := false
	for _, line := range step[1:] {
		switch {
		case line == "        with:":
			in = true
		case strings.HasPrefix(line, "        ") && !strings.HasPrefix(line, "         "):
			in = false
		case in && strings.TrimRight(trailingComment.ReplaceAllString(line, ""), " ") == "          persist-credentials: false":
			return true
		}
	}
	return false
}
