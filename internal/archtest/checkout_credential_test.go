package archtest

// Guard for the token a checkout leaves behind. `actions/checkout` writes the
// job's token into .git/config unless persist-credentials is false, and every
// later step of the job, third-party actions and `go install` builds among
// them, can read it there. A job that needs git to authenticate says so with an
// entry in persistedCheckouts, and a reason a reviewer can weigh. The module
// has no YAML parser, so these read lines relative to each step's own indent,
// skip block scalars such as a `run: |` body, and refuse a step, or a mention of
// actions/checkout, written in a way they cannot read rather than skip it.

import (
	"fmt"
	"regexp"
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
// without persist-credentials: false and is not allowlisted, or writes a step
// this guard cannot read.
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
// "workflow job" pairs whose checkout keeps its credential. A step it cannot
// read fails the test.
func workflowCheckouts(t *testing.T) (int, map[string]bool) {
	t.Helper()
	checkouts := 0
	persisting := map[string]bool{}
	for _, name := range workflowFiles(t) {
		for id, job := range workflowLines(t, name) {
			checkouts += checkJobCheckouts(t, name+" "+id, job, persisting)
		}
	}
	return checkouts, persisting
}

// checkJobCheckouts fails the test for each thing in the job the guard cannot
// read, records the job if a checkout keeps its credential, and returns how
// many checkouts it read.
func checkJobCheckouts(t *testing.T, where string, job []string, persisting map[string]bool) int {
	t.Helper()
	found, persists, unreadable := jobCheckouts(job)
	for _, reason := range unreadable {
		t.Errorf("%s: %s; write the step as a block mapping with a plain or quoted `uses:`", where, reason)
	}
	if persists {
		persisting[where] = true
	}
	return found
}

// jobCheckouts counts a job's checkout steps, reports whether one keeps its
// credential, and names what it cannot read: a step without one `uses:` or
// `run:` key, a `uses:` value in another form, or a mention of
// actions/checkout outside a `uses:` it read and outside a block scalar.
func jobCheckouts(job []string) (found int, persists bool, unreadable []string) {
	body := blockBodies(job)
	read := map[int]bool{}
	for _, span := range stepSpans(job) {
		step := readStep(job[span[0]:span[1]], body[span[0]:span[1]])
		switch {
		case step.unreadable != "":
			unreadable = append(unreadable, step.unreadable)
		case step.checkout:
			read[span[0]+step.uses] = true
			found++
			persists = persists || !step.dropsCredential
		}
	}
	return found, persists, append(unreadable, strayMentions(job, body, read)...)
}

// strayMentions names each line that mentions actions/checkout outside a block
// scalar and is not a `uses:` line the guard read.
func strayMentions(job []string, body []bool, read map[int]bool) []string {
	var stray []string
	for i, line := range job {
		if !body[i] && !read[i] && strings.Contains(strings.ToLower(line), "actions/checkout") {
			stray = append(stray, fmt.Sprintf("%q names actions/checkout outside a `uses:` this guard can read", strings.TrimSpace(line)))
		}
	}
	return stray
}

// stepRead is what readStep found in one step.
type stepRead struct {
	unreadable      string // why the step cannot be read, or ""
	uses            int    // the line of the `uses:` key, within the step
	checkout        bool
	dropsCredential bool
}

// stepKey is one key at a step's own indent.
type stepKey struct {
	key, value string // value without its trailing comment
	at, indent int
	nested     bool // lines indented under it, outside a block scalar
}

// readStep reads one step of a sequence; body marks its block scalar lines.
func readStep(step []string, body []bool) stepRead {
	keys := stepKeys(step, body)
	action := soleAction(keys)
	switch {
	case action == nil:
		return stepRead{unreadable: fmt.Sprintf("step %q has no single `uses:` or `run:` key this guard can read", strings.TrimSpace(step[0]))}
	case action.key == "run":
		return stepRead{}
	}
	uses, ok := unquote(action.value)
	if !ok || action.nested {
		return stepRead{unreadable: fmt.Sprintf("`uses: %s` is not a plain, single-quoted or double-quoted value this guard can read", action.value)}
	}
	if !strings.HasPrefix(strings.ToLower(uses), "actions/checkout@") {
		return stepRead{}
	}
	return stepRead{checkout: true, uses: action.at, dropsCredential: dropsCredential(step, body, keys)}
}

// soleAction returns the step's one `uses:` or `run:` key, or nil when it has
// none or more than one.
func soleAction(keys []stepKey) *stepKey {
	var action *stepKey
	for i := range keys {
		if keys[i].key != "uses" && keys[i].key != "run" {
			continue
		}
		if action != nil {
			return nil
		}
		action = &keys[i]
	}
	return action
}

// stepKeys returns the keys at the step's own indent: with its `- ` read as
// spaces, the indent of its first line that holds anything.
func stepKeys(step []string, body []bool) []stepKey {
	lines := slices.Clone(step)
	lines[0] = strings.Replace(lines[0], "-", " ", 1)
	indent := indentOf(firstFilledLine(lines))
	var keys []stepKey
	for i, line := range lines {
		switch n := indentOf(line); {
		case body[i] || strings.TrimSpace(line) == "":
		case n < indent:
			return keys
		case n > indent:
			if len(keys) > 0 {
				keys[len(keys)-1].nested = true
			}
		default:
			key, value, _ := strings.Cut(bareLine(line), ":")
			keys = append(keys, stepKey{at: i, indent: indent, key: strings.TrimSpace(key), value: strings.TrimSpace(value)})
		}
	}
	return keys
}

// unquote reads a plain, single-quoted or double-quoted scalar. A double-quoted
// one with an escape, or any other form, is not read.
func unquote(value string) (string, bool) {
	if value == "" || strings.ContainsAny(value[:1], "|>{[&*!%@`") {
		return "", false
	}
	quote := value[0]
	if quote != '"' && quote != '\'' {
		return value, true
	}
	if len(value) < 2 || value[len(value)-1] != quote || (quote == '"' && strings.Contains(value, `\`)) {
		return "", false
	}
	return value[1 : len(value)-1], true
}

// dropsCredential reports whether the step's own `with:` block sets
// persist-credentials to the bare word false. The last setting wins, as it
// would in a YAML map that kept duplicates.
func dropsCredential(step []string, body []bool, keys []stepKey) bool {
	drops := false
	for _, with := range keys {
		if with.key == "with" && with.value == "" {
			drops = withDrops(step[with.at+1:], body[with.at+1:], with.indent, drops)
		}
	}
	return drops
}

// withDrops reads the inputs under one `with:` key at indent: the
// persist-credentials setting among them, or was when they hold none.
func withDrops(lines []string, body []bool, indent int, was bool) bool {
	inputs := -1
	for i, line := range lines {
		switch n := indentOf(line); {
		case body[i] || strings.TrimSpace(line) == "":
		case n <= indent:
			return was
		case inputs < 0 || n == inputs:
			inputs = n
			was = persistSetting(line, was)
		}
	}
	return was
}

// persistSetting reads one input line: whether it sets persist-credentials to
// false, or was when it sets another input.
func persistSetting(line string, was bool) bool {
	input, value, _ := strings.Cut(bareLine(line), ":")
	if input != "persist-credentials" {
		return was
	}
	return strings.TrimSpace(value) == "false"
}

// blockScalar matches a key whose value is a block scalar (`|` or `>`, with
// optional indicators); group 1 runs up to the key.
var blockScalar = regexp.MustCompile(`^( *(?:- +)*)[^ #-][^:]*:[ \t]+[|>][1-9+-]{0,2}$`)

// blockBodies marks the lines of each block scalar's body: those after its key
// that are blank or indented past the key's column.
func blockBodies(lines []string) []bool {
	body := make([]bool, len(lines))
	for i := 0; i < len(lines); i++ {
		m := blockScalar.FindStringSubmatch(strings.TrimRight(trailingComment.ReplaceAllString(lines[i], ""), " \t"))
		if m == nil {
			continue
		}
		for i+1 < len(lines) && (strings.TrimSpace(lines[i+1]) == "" || indentOf(lines[i+1]) > len(m[1])) {
			i++
			body[i] = true
		}
	}
	return body
}

// TestCheckoutGuardReadsStepLayouts pins what counts as a checkout and as
// dropping the credential to literals, so a spelling the guard cannot read is
// refused rather than skipped.
func TestCheckoutGuardReadsStepLayouts(t *testing.T) {
	const pin = "actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7"
	const sha = "actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1"
	const drop = "\n        with:\n          persist-credentials: false"
	for _, tc := range []struct {
		name     string
		steps    string // the lines after `    steps:`
		found    int
		persists bool
		refused  bool
	}{
		{"false", "      - uses: " + pin + drop, 1, false, false},
		{"named step", "      - name: Checkout\n        uses: " + pin + "\n        with:\n          fetch-depth: 0\n          persist-credentials: false", 1, false, false},
		{"false then others", "      - uses: " + pin + drop + "\n          fetch-tags: true", 1, false, false},
		{"false with a note", "      - uses: " + pin + drop + " # release.sh pushes with a helper", 1, false, false},
		{"with: with a note", "      - uses: " + pin + "\n        with: # inputs\n          persist-credentials: false", 1, false, false},
		{"absent", "      - uses: " + pin, 1, true, false},
		{"absent with other inputs", "      - uses: " + pin + "\n        with:\n          fetch-depth: 0", 1, true, false},
		{"true", "      - uses: " + pin + "\n        with:\n          persist-credentials: true", 1, true, false},
		{"false then true", "      - uses: " + pin + drop + "\n          persist-credentials: true", 1, true, false},
		{"quoted false", "      - uses: " + pin + "\n        with:\n          persist-credentials: \"false\"", 1, true, false},
		{"expression", "      - uses: " + pin + "\n        with:\n          persist-credentials: ${{ false }}", 1, true, false},
		{"under the wrong key", "      - uses: " + pin + "\n        env:\n          persist-credentials: false", 1, true, false},
		{"deeper than with's inputs", "      - uses: " + pin + "\n        with:\n          fetch-depth: 0\n            persist-credentials: false", 1, true, false},
		{"flow-style with", "      - uses: " + pin + "\n        with: {persist-credentials: false}", 1, true, false},
		{"double-quoted uses", "      - uses: \"" + sha + "\" # v7", 1, true, false},
		{"single-quoted uses", "      - uses: '" + sha + "'" + drop, 1, false, false},
		{"another case", "      - uses: Actions/Checkout@3d3c42e5aac5ba805825da76410c181273ba90b1", 1, true, false},
		{"four-space sequence", "    - uses: " + pin, 1, true, false},
		{"four-space sequence, false", "    - uses: " + pin + "\n      with:\n        persist-credentials: false\n    timeout-minutes: 5", 1, false, false},
		{"eight-space sequence", "        - name: Checkout\n          uses: " + pin, 1, true, false},
		{"item on its own line", "      -\n        uses: " + pin + drop, 1, false, false},
		{"second checkout persists", "      - uses: " + pin + drop + "\n      - uses: " + pin, 2, true, false},
		{"another action", "      - uses: actions/setup-go@d8cbb8045d7f43706b9177cceb36c1f91a6644d5", 0, false, false},
		{"run block decoy", "      - name: Show a step\n        run: |\n          uses: " + pin + "\n          - uses: " + pin + "\n\n          echo done", 0, false, false},
		{"folded run decoy", "      - run: >-\n          uses: " + pin, 0, false, false},
		{"flow-style step", "      - {uses: " + pin + "}", 0, false, true},
		{"escaped double quotes", "      - uses: \"actions\\/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1\"", 0, false, true},
		{"block scalar uses", "      - uses: >-\n          " + sha, 0, false, true},
		{"continued plain uses", "      - uses: actions/\n          checkout@3d3c42e5aac5ba805825da76410c181273ba90b1", 0, false, true},
		{"quoted key", "      - \"uses\": " + pin, 0, false, true},
		{"uses and run", "      - uses: \"actions\\/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1\"\n        run: echo", 0, false, true},
		{"quoted key and escapes", "      - \"uses\": \"actions\\/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1\"", 0, false, true},
		{"alias", "      - uses: *checkout", 0, false, true},
		{"named outside uses", "      - name: Run " + sha + "\n        run: true", 0, false, true},
	} {
		job := strings.Split("    runs-on: ubuntu-latest\n    steps:\n"+tc.steps, "\n")
		found, persists, unreadable := jobCheckouts(job)
		if found != tc.found || persists != tc.persists || (len(unreadable) > 0) != tc.refused {
			t.Errorf("%s: jobCheckouts = %d, %t, %q; want %d, %t, refused %t",
				tc.name, found, persists, unreadable, tc.found, tc.persists, tc.refused)
		}
	}
}
