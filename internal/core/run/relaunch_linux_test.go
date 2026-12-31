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
	agent := plantStub(t, "pi", script)
	host := &capturedHost{}
	req := request(confinedRoot(t), host)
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
		!strings.Contains(got.ref.Message, "created, deleted or replaced /h/.cache/x while the sandbox was being built, in each of 3 tries") {
		t.Errorf("refusal = %v, want %s naming the folder and the tries", got.ref, codeReviewSandboxUnavailable)
	}
	if got.launches != 4 || strings.Contains(got.log, "agent=started") {
		t.Errorf("%d launches, want the probe and 3 tries, and no agent:\n%s", got.launches, got.log)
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
	if got.ref == nil || !strings.Contains(got.ref.Message, shown+" shows ") {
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
	bwrap, launches := racedBwrap(t, "exec bwrap --ro-bind / / --ro-bind /dev/null '"+filepath.Join(home, "gone.pem")+"' true", 2)
	got := runRaced(t, home, countedAgent, bwrap, launches)
	if got.ref != nil || strings.Count(got.log, "agent=started") != 1 || got.launches != 3 {
		t.Errorf("refusal %v after %d launches, want a review by one agent after 3:\n%s", got.ref, got.launches, got.log)
	}
}
