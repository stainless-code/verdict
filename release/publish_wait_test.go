package release_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	wrapperPackage = "@stainless-code/verdict"
	latePackage    = "@stainless-code/verdict-linux-x64"
	// noWait ends a wait after its first round, so a run that must fail does
	// not depend on the machine's speed.
	noWait = "--wait-seconds=0"
	// longWait bounds a run that must succeed. The fake counts fetches, so no
	// run comes near it.
	longWait = "--wait-seconds=600"
)

// npmRun is one run of publish-npm.mjs against testdata/fake-npm.cjs.
type npmRun struct {
	out   string
	calls []string
	code  int
}

// published lists the uploads of the run, refused ones too.
func (r *npmRun) published() []string {
	var names []string
	for _, call := range r.calls {
		if name, ok := strings.CutPrefix(call, "publish "); ok {
			names = append(names, name)
		}
	}
	return names
}

// npmRegistry is what the fake npm holds between two runs.
type npmRegistry struct {
	t     *testing.T
	plan  map[string][]string
	node  string
	bins  string
	state string
	major string
	doc   contractDoc
}

func newNPMRegistry(t *testing.T, plan map[string][]string) *npmRegistry {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake npm is started by its #! line; the script under test is platform-independent JS")
	}
	r := &npmRegistry{t: t, plan: plan, node: nodeBin(t), doc: loadContract(t), bins: t.TempDir(), state: t.TempDir(), major: "11"}
	stageBins(t, &r.doc, r.bins)
	return r
}

func (r *npmRegistry) platforms() []string {
	names := make([]string, len(r.doc.Archives))
	for i := range r.doc.Archives {
		names[i] = r.doc.Archives[i].NPMPackage
	}
	return names
}

// run publishes 1.2.3 as release.sh does and returns this run's calls alone.
func (r *npmRegistry) run(flags ...string) npmRun {
	r.t.Helper()
	fake, err := filepath.Abs("testdata/fake-npm.cjs")
	if err != nil {
		r.t.Fatal(err)
	}
	plan, err := json.Marshal(r.plan)
	if err != nil {
		r.t.Fatal(err)
	}
	log := filepath.Join(r.state, "calls.log")
	if err := os.WriteFile(log, nil, 0o600); err != nil {
		r.t.Fatal(err)
	}
	out, code := runNode(r.t,
		[]string{"NPM_BIN=" + fake, "FAKE_NPM_DIR=" + r.state, "FAKE_NPM_PLAN=" + string(plan), "FAKE_NPM_MAJOR=" + r.major},
		r.node, append([]string{
			"../scripts/publish-npm.mjs", "--bins=" + r.bins, "--out=" + filepath.Join(r.t.TempDir(), "npm"),
			"--version=1.2.3", "--skip-existing", "--poll-seconds=0",
		}, flags...)...)
	return npmRun{out: out, code: code, calls: strings.Split(strings.TrimSpace(string(mustRead(r.t, log))), "\n")}
}

func checkRun(t *testing.T, run *npmRun, code int, published []string, says ...string) {
	t.Helper()
	if run.code != code {
		t.Errorf("exit %d, want %d", run.code, code)
	}
	if got := run.published(); !slices.Equal(got, published) {
		t.Errorf("published %q, want %q", got, published)
	}
	for _, want := range says {
		if !strings.Contains(run.out, want) {
			t.Errorf("the output does not say %q", want)
		}
	}
	if t.Failed() {
		t.Logf("calls:\n%s\noutput:\n%s", strings.Join(run.calls, "\n"), run.out)
	}
}

func checkFetchedFirst(t *testing.T, run *npmRun, platforms []string) {
	t.Helper()
	before := run.calls[:max(0, slices.Index(run.calls, "publish "+wrapperPackage))]
	for _, name := range platforms {
		if !slices.Contains(before, "fetch "+name+" ok") {
			t.Errorf("the wrapper was published before %s was fetched:\n%s", name, strings.Join(run.calls, "\n"))
		}
	}
}

// TestPublishWaitsForEveryPlatformPackage holds the wrapper back until npm
// serves all six: npm leaves out an optional dependency it cannot fetch and
// reports success, so an early wrapper installs without the program.
func TestPublishWaitsForEveryPlatformPackage(t *testing.T) {
	for _, tc := range []struct {
		name    string
		major   string
		answers []string
		says    []string
	}{
		{name: "all there, npm 11", major: "11", answers: []string{"ok"}},
		{name: "all there, npm 12", major: "12", answers: []string{"ok"}},
		{
			name: "one listed late", major: "11", answers: []string{"unlisted", "unlisted", "ok"},
			says: []string{"waiting for " + latePackage + "@1.2.3 (not listed), "},
		},
		{
			name: "one listed, its tarball late", major: "11", answers: []string{"no-tarball", "no-tarball", "ok"},
			says: []string{"waiting for " + latePackage + "@1.2.3 (listed, tarball 404), "},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			registry := newNPMRegistry(t, map[string][]string{latePackage: tc.answers})
			registry.major = tc.major
			run := registry.run(longWait)
			checkRun(t, &run, 0, append(registry.platforms(), wrapperPackage), tc.says...)
			checkFetchedFirst(t, &run, registry.platforms())
		})
	}
}

// TestPublishKeepsTheWrapperBack covers a package that never becomes
// installable. A wrong file fails at once: no wait repairs it.
func TestPublishKeepsTheWrapperBack(t *testing.T) {
	for _, tc := range []struct{ name, answer, wait, says string }{
		{"never listed", "unlisted", noWait, "npm does not serve " + latePackage + "@1.2.3 (not listed) after 0m00s"},
		{"tarball never served", "no-tarball", noWait, "npm does not serve " + latePackage + "@1.2.3 (listed, tarball 404) after 0m00s"},
		{"wrong integrity", "bad-integrity", longWait, "npm serves a tarball for " + latePackage + "@1.2.3 that does not match its integrity"},
		{"other content", "other-content", longWait, "npm serves other content for " + latePackage + "@1.2.3"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			registry := newNPMRegistry(t, map[string][]string{latePackage: {tc.answer}})
			first := registry.run(tc.wait)
			checkRun(t, &first, 1, registry.platforms(), tc.says,
				"This run does not publish "+wrapperPackage+".", "release a new patch version")
			second := registry.run(tc.wait)
			checkRun(t, &second, 1, nil, tc.says)
		})
	}
}

// TestPublishFinishesOnASecondRun proves the way out CONTRIBUTING.md names: npm
// refuses a version it has, so the second run uploads none of the six, waits
// for the late one, and publishes the wrapper.
func TestPublishFinishesOnASecondRun(t *testing.T) {
	t.Parallel()
	registry := newNPMRegistry(t, map[string][]string{latePackage: {"no-tarball", "no-tarball", "ok"}})
	first := registry.run(noWait)
	checkRun(t, &first, 1, registry.platforms())
	second := registry.run(longWait)
	checkRun(t, &second, 0, []string{wrapperPackage},
		latePackage+"@1.2.3 already published; skipping", "(listed, tarball 404)", "published 1 package(s), skipped 6 v1.2.3")
}

// TestPublishReportsAWrapperNpmDoesNotServe keeps a run from ending green while
// `npm i` fails for everyone.
func TestPublishReportsAWrapperNpmDoesNotServe(t *testing.T) {
	t.Parallel()
	registry := newNPMRegistry(t, map[string][]string{wrapperPackage: {"no-tarball"}})
	run := registry.run(noWait)
	checkRun(t, &run, 1, append(registry.platforms(), wrapperPackage),
		"npm does not serve "+wrapperPackage+"@1.2.3 (listed, tarball 404)")
	if strings.Contains(run.out, "does not publish") {
		t.Errorf("the message denies the wrapper it published:\n%s", run.out)
	}
}

// TestPublishRefusesWrongContentOnEveryRun holds the second run, where npm has
// all seven packages, to the answer of the first.
func TestPublishRefusesWrongContentOnEveryRun(t *testing.T) {
	t.Parallel()
	registry := newNPMRegistry(t, map[string][]string{wrapperPackage: {"other-content"}})
	first := registry.run(noWait)
	checkRun(t, &first, 1, append(registry.platforms(), wrapperPackage))
	second := registry.run(noWait)
	checkRun(t, &second, 1, nil, "npm serves other content for "+wrapperPackage+"@1.2.3")
}

func TestPublishEndsWhenTheListingDoesNotAnswer(t *testing.T) {
	t.Parallel()
	registry := newNPMRegistry(t, map[string][]string{"view " + latePackage: {"hang"}})
	start := time.Now()
	run := registry.run(longWait, "--view-seconds=5")
	checkRun(t, &run, 1, run.published(), "npm did not say within 0m05s whether it has "+latePackage+"@1.2.3")
	if took := time.Since(start); took > time.Minute || slices.Contains(run.published(), wrapperPackage) {
		t.Errorf("the run took %s and published %q, want it to end there", took, run.published())
	}
}

// checkBoundedRun publishes to a registry that gives every platform package the
// same answers. The run must fail with all six names and reasons. A slow
// machine makes fewer fetches than maxFetches, never more.
func checkBoundedRun(t *testing.T, answers []string, reason string, maxFetches int, flags ...string) {
	t.Helper()
	registry := newNPMRegistry(t, map[string][]string{})
	says := []string{"This run does not publish " + wrapperPackage + "."}
	for _, name := range registry.platforms() {
		registry.plan[name] = answers
		says = append(says, name+"@1.2.3 ("+reason+")")
	}
	start := time.Now()
	run := registry.run(flags...)
	if took := time.Since(start); took > time.Minute {
		t.Errorf("the run took %s", took)
	}
	if fetches := len(run.calls) - len(run.published()); fetches > maxFetches {
		t.Errorf("%d fetches, want at most %d", fetches, maxFetches)
	}
	// The progress lines name the packages too: only the last line counts.
	if at := strings.Index(run.out, "publish-npm: "); at > 0 {
		run.out = run.out[at:]
	}
	checkRun(t, &run, 1, registry.platforms(), says...)
}

// TestPublishEndsWhenNoFetchAnswers holds the limit against fetches that hang
// and ignore SIGTERM, so the script names the packages before the job's timeout
// ends it without a name.
func TestPublishEndsWhenNoFetchAnswers(t *testing.T) {
	t.Run("the first round outlasts the limit", func(t *testing.T) {
		t.Parallel()
		checkBoundedRun(t, []string{"hang"}, "no answer in time", 6, "--wait-seconds=1", "--fetch-seconds=0.5")
	})
	t.Run("no wait still asks for all six", func(t *testing.T) {
		t.Parallel()
		checkBoundedRun(t, []string{"hang"}, "no answer in time", 6, noWait, "--fetch-seconds=0.5")
	})
	// The seventh fetch gets the time that is left, not its own two minutes.
	t.Run("a later round hangs", func(t *testing.T) {
		t.Parallel()
		checkBoundedRun(t, []string{"unlisted", "hang"}, "not listed", 7, "--wait-seconds=3")
	})
}
