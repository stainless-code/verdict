package run

import (
	"os"
	osexec "os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/hostsandbox"
)

const goneFromTheMountTable = `bwrap: Can't bind mount /oldroot/h/.cache/x on /newroot/h/.cache/x: ` +
	`Unable to find \"/newroot/h/.cache/x (deleted)\" in mount table`

const countedAgent = "#!/bin/sh\necho agent=started\n" +
	"printf '%s' '" + reviewDoc + "' > .verdict/state/42/review.json\n"

// racedBwrap makes each bwrap launch whose number is one of failing run
// meanwhile and end as it does when an entry of ~/.cache goes while it is
// mounted. Launch 1 is the sandbox's probe.
func racedBwrap(t *testing.T, meanwhile string, failing ...int) (bin, launches string) {
	t.Helper()
	path, err := osexec.LookPath("bwrap")
	if err != nil {
		t.Fatal(err)
	}
	cases := []string{"none"}
	for _, n := range failing {
		cases = append(cases, strconv.Itoa(n))
	}
	dir := t.TempDir()
	bin, launches = filepath.Join(dir, "bwrap"), filepath.Join(dir, "launches")
	shim := "#!/bin/sh\necho x >> '" + launches + "'\n" +
		"case $(grep -c x '" + launches + "') in " + strings.Join(cases, "|") + ")\n" + meanwhile + "\n" +
		"echo \"" + goneFromTheMountTable + "\" >&2; exit 1 ;;\nesac\nexec '" + path + "' \"$@\"\n"
	if err := os.WriteFile(bin, []byte(shim), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, launches
}

type racedRun struct {
	ref      *core.RefusalError
	log      string
	launches int
}

func runRaced(t *testing.T, home, script, bwrap, launches string) racedRun {
	t.Helper()
	return runRacedIn(t, confinedRoot(t), home, script, bwrap, launches)
}

func runRacedIn(t *testing.T, root, home, script, bwrap, launches string) racedRun {
	t.Helper()
	agent := plantStub(t, "pi", script)
	host := &capturedHost{}
	req := request(root, host)
	req.Agent, req.RoundsRaw, req.AllowAgentShell = "pi", "1", true
	look := hostLook(agent)
	req.LookPath = func(name string) (string, error) {
		if name == hostsandbox.BwrapTool {
			return bwrap, nil
		}
		return look(name)
	}
	req.Environ = append(req.Environ, "HOME="+home, "PATH="+os.Getenv("PATH"))
	_, ref := Run(t.Context(), req)
	return racedRun{ref: ref, log: host.output(), launches: strings.Count(string(readFile(t, launches)), "x")}
}

func TestReviewIsPlannedAgainWhenAnEntryGoesBeforeTheAgentStarts(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	for name, tc := range map[string]struct {
		failing  []int
		launches int
	}{
		"in the probe":  {failing: []int{1}, launches: 3},
		"in the review": {failing: []int{2, 3}, launches: 4},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			bwrap, launches := racedBwrap(t, "", tc.failing...)
			got := runRaced(t, visibleTempDir(t), countedAgent, bwrap, launches)
			if got.ref != nil || strings.Count(got.log, "agent=started") != 1 || got.launches != tc.launches {
				t.Errorf("refusal %v after %d launches, want a review by one agent after %d:\n%s",
					got.ref, got.launches, tc.launches, got.log)
			}
		})
	}
}

func TestReviewGivesUpAndNamesTheFolder(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	bwrap, launches := racedBwrap(t, "", 2, 3, 4, 5, 6)
	got := runRaced(t, visibleTempDir(t), countedAgent, bwrap, launches)
	if got.ref == nil || got.ref.Code != codeReviewSandboxUnavailable ||
		!strings.Contains(got.ref.Message, "created, deleted or replaced \"/h/.cache/x\" while the sandbox was being built, in each of 5 tries") {
		t.Errorf("refusal = %v, want %s naming the folder and the tries", got.ref, codeReviewSandboxUnavailable)
	}
	if got.launches != 1+testTries || strings.Contains(got.log, "agent=started") {
		t.Errorf("%d launches, want the probe and 5 tries, and no agent:\n%s", got.launches, got.log)
	}
}

// TestReviewIsNotLaunchedAgainOnceTheAgentStarted has the agent print
// bubblewrap's own words and fail: a second launch would be paid for again.
func TestReviewIsNotLaunchedAgainOnceTheAgentStarted(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	bwrap, launches := racedBwrap(t, "")
	got := runRaced(t, visibleTempDir(t), "#!/bin/sh\necho agent=started\necho \""+goneFromTheMountTable+"\" >&2\nexit 1\n",
		bwrap, launches)
	if got.ref == nil || got.ref.Code != codeAgentFailed {
		t.Errorf("refusal = %v, want %s", got.ref, codeAgentFailed)
	}
	if got.launches != 2 || strings.Count(got.log, "agent=started") != 1 {
		t.Errorf("%d launches, want the probe and one review:\n%s", got.launches, got.log)
	}
}

func TestReviewHoldsALaterTryToTheFirstPlan(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	home := visibleTempDir(t)
	writeUnder(t, home, ".ssh/id", "the-moved-key")
	shown := filepath.Join(home, "shown")
	bwrap, launches := racedBwrap(t, "mv '"+filepath.Join(home, ".ssh", "id")+"' '"+shown+"'", 2)
	got := runRaced(t, home, "#!/bin/sh\necho agent=started\ncat \"$HOME/shown\"\n", bwrap, launches)
	if got.ref == nil || !strings.Contains(got.ref.Message, strconv.Quote(shown)+" shows ") {
		t.Errorf("refusal = %v, want the key named under its new name", got.ref)
	}
	if got.launches != 3 || strings.Contains(got.log, "agent=started") {
		t.Errorf("%d launches, want no fourth, and no agent:\n%s", got.launches, got.log)
	}
}

// A test run in the checkout may delete a secret file that the plan covers.
func TestReviewIsPlannedAgainWhenASecretFileGoes(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	home := visibleTempDir(t)
	file := filepath.Join(home, "file")
	writeUnder(t, home, "file", "")
	for name, mount := range map[string]string{
		"a file":                  "--ro-bind /dev/null '" + filepath.Join(home, "gone.pem") + "'",
		"a file and its folder":   "--ro-bind /dev/null '" + filepath.Join(home, "gone", "gone.pem") + "'",
		"a folder for the file":   "--ro-bind /dev/null '" + home + "'",
		"a rebuilt folder":        "--tmpfs '" + filepath.Join(home, "gone") + "'",
		"a file for the folder":   "--tmpfs '" + file + "'",
		"a file above the folder": "--tmpfs '" + filepath.Join(file, "gone") + "'",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			bwrap, launches := racedBwrap(t, "exec bwrap --ro-bind / / "+mount+" true", 2)
			got := runRaced(t, visibleTempDir(t), countedAgent, bwrap, launches)
			if got.ref != nil || strings.Count(got.log, "agent=started") != 1 || got.launches != 3 {
				t.Errorf("refusal %v after %d launches, want a review by one agent after 3:\n%s", got.ref, got.launches, got.log)
			}
		})
	}
}

// TestReviewKeepsHiddenWhatTheFirstTryHid changes a secret file of the checkout
// while the first try is built. The second try would show what the first hid,
// so it starts only where the file is hidden again.
func TestReviewKeepsHiddenWhatTheFirstTryHid(t *testing.T) {
	t.Parallel()
	requireReviewSandbox(t)
	for name, tc := range map[string]struct {
		meanwhile string
		starts    bool
	}{
		"deleted and written back": {meanwhile: "rm .env; echo READABLE > .env", starts: true},
		"replaced by a link":       {meanwhile: "mv .env env.saved; ln -s env.saved .env", starts: true},
		"deleted":                  {meanwhile: "rm .env"},
		"renamed":                  {meanwhile: "mv .env env.saved"},
		"renamed and written anew": {meanwhile: "mv .env env.saved; echo READABLE > .env"},
		"replaced by a folder":     {meanwhile: "mv .env env.saved; mkdir .env; mv env.saved .env/live"},
		"its folder renamed":       {meanwhile: "cd ..; mv d e; mkdir d; echo READABLE > d/.env; mv e/.env e/live"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := secretCheckout(t)
			writeUnder(t, root, "d/.env", "READABLE\n")
			writeUnder(t, root, "d/readme.md", "SHOWN\n")
			script := countedAgent + "cat '" + root + "'/d/readme.md '" + root + "'/[de]/.env '" + root + "'/[de]/env.saved '" +
				root + "'/[de]/.env/live '" + root + "'/[de]/live 2>/dev/null\ntrue\n"
			bwrap, launches := racedBwrap(t, "(cd '"+filepath.Join(root, "d")+"' && "+tc.meanwhile+")", 2)
			got := runRacedIn(t, root, visibleTempDir(t), script, bwrap, launches)
			if tc.starts {
				assertStartedLater(t, &got)
			} else {
				assertStaysHidden(t, &got, filepath.Join(root, "d", ".env"))
			}
		})
	}
}

func assertStartedLater(t *testing.T, got *racedRun) {
	t.Helper()
	if got.ref != nil || got.launches != 3 || !strings.Contains(got.log, "SHOWN") || strings.Contains(got.log, "READABLE") {
		t.Errorf("refusal %v after %d launches, want a review after 3 that reads only what was never hidden:\n%s", got.ref, got.launches, got.log)
	}
}

func assertStaysHidden(t *testing.T, got *racedRun, file string) {
	t.Helper()
	ref := got.ref
	if got.launches != 2 || strings.Contains(got.log, "agent=started") {
		t.Errorf("%d launches, want the probe and the first try, and no agent:\n%s", got.launches, got.log)
	}
	if ref == nil || ref.Code != codeReviewSandboxUnavailable || !ref.SecretsUnhidden || ref.SandboxMissing ||
		!strings.Contains(ref.Message, strconv.Quote(file)) || !strings.Contains(ref.Message, "after 5 tries") {
		t.Errorf("refusal = %+v, want %s that names %s and the safe way", ref, codeReviewSandboxUnavailable, file)
	}
}
