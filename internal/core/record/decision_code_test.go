package recordcore_test

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/testkit"
)

const (
	sideOld   = "LEFT"
	closedRow = "a.txt"
	otherRow  = "b.txt"
)

// A finding about a deleted line is about the file as the change leaves it,
// whoever closes it.
func TestADecisionAboutADeletedLineIsAboutTheNewFile(t *testing.T) {
	for _, tc := range []struct{ who, edits, want string }{
		{who: "addressed", edits: otherRow, want: "addressed"},
		{who: "addressed", edits: closedRow, want: "open"},
		{who: "receipt", edits: otherRow, want: "addressed"},
		{who: "receipt", edits: closedRow, want: "open"},
		{who: "wont-fix", edits: otherRow, want: "wont-fix"},
		{who: "wont-fix", edits: closedRow, want: "wont-fix"},
	} {
		t.Run(tc.who+", then an edit of "+tc.edits, func(t *testing.T) {
			startCommits(t, "one\ncheck()\ntwo\n", "one\ntwo\n")
			fetchRule(t, "main")
			finding := sideFinding(closedRow, sideOld, 2, "important")
			recordRule(t, []string{finding}, nil)
			closeBy(t, tc.who, finding)
			reviewAfterEdit(t, tc.edits)
			reviewAfterEdit(t, "c.txt")
			if got := storeEntries(t, ruleSlug)[0]["status"]; got != tc.want {
				t.Errorf("status %v, want %s", got, tc.want)
			}
		})
	}
}

func closeBy(t *testing.T, who, finding string) {
	t.Helper()
	sig := entrySig(t, storeEntries(t, ruleSlug)[0])
	if who == "receipt" {
		closeByReceipt(t, sig, finding)
		return
	}
	decideRule(t, ruleRead(&testkit.Collector{}), sig, who)
}

func reviewAfterEdit(t *testing.T, path string) {
	t.Helper()
	testkit.WriteFile(t, path, "one\ntwo\nthree\n")
	commitAll(t)
	fetchRule(t, "main")
	recordRule(t, nil, nil)
}

// A file can leave under one name and come back under another. What was decided
// about the lines it had is no decision about the ones it comes back with.
func TestADecisionDoesNotComeBackWithARenamedFile(t *testing.T) {
	const danger = "one\ntwo\nthree\ndanger()\nfour\nfive\nsix\n"
	finding := ruleFinding(closedRow, 4, "important")
	changed := strings.Replace(danger, "danger()", "danger(1)", 1)
	renamed := func(t *testing.T, before func()) {
		t.Helper()
		startCommits(t, strings.Replace(danger, "danger()\n", "", 1), danger)
		reviewCommit(t, finding)
		before()
		ruleGit(t, "mv", closedRow, "c.txt")
		reviewCommit(t)
	}
	for _, status := range []string{"false-positive", "addressed"} {
		t.Run(status+", renamed back", func(t *testing.T) {
			renamed(t, func() { closeBy(t, status, finding) })
			ruleGit(t, "mv", "c.txt", closedRow)
			testkit.WriteFile(t, closedRow, changed)
			reviewCommit(t)
			requireOpen(t)
			reviewCommit(t, finding)
			requireOpen(t)
		})
		t.Run(status+" while it was gone", func(t *testing.T) {
			renamed(t, func() {})
			ruleGit(t, "rm", "-q", "c.txt")
			reviewCommit(t)
			closeBy(t, status, finding)
			testkit.WriteFile(t, closedRow, changed)
			reviewCommit(t, finding)
			requireOpen(t)
		})
	}
}

// While a file stays deleted, a decision about it stands: one that the change
// deletes, and one that the branch added and took away again.
func TestADecisionAboutADeletedFileStays(t *testing.T) {
	for _, status := range []string{"wont-fix", "addressed"} {
		t.Run(status+", deleted by the change", func(t *testing.T) {
			startCommits(t, "one\ncheck()\n", "one\n")
			ruleGit(t, "rm", "-qf", closedRow)
			finding := sideFinding(closedRow, sideOld, 2, "important")
			reviewCommit(t, finding)
			closeBy(t, status, finding)
			stayClosed(t, finding)
		})
		t.Run(status+", added and deleted on the branch", func(t *testing.T) {
			startCommits(t, "one\n", "two\n")
			testkit.WriteFile(t, "new.txt", "one\ndanger()\n")
			finding := ruleFinding("new.txt", 2, "important")
			reviewCommit(t, finding)
			ruleGit(t, "rm", "-qf", "new.txt")
			reviewCommit(t)
			closeBy(t, status, finding)
			stayClosed(t)
		})
	}
}

func stayClosed(t *testing.T, findings ...string) {
	t.Helper()
	for _, text := range []string{"three\n", "four\n"} {
		testkit.WriteFile(t, otherRow, text)
		reviewCommit(t, findings...)
		if anyOpen(t) {
			t.Fatalf("open again: %v", storeEntries(t, ruleSlug))
		}
	}
}

func reviewCommit(t *testing.T, findings ...string) {
	t.Helper()
	commitAll(t)
	fetchRule(t, "main")
	recordRule(t, findings, nil)
}

func requireOpen(t *testing.T) {
	t.Helper()
	if !anyOpen(t) {
		t.Errorf("nothing is open: %v", storeEntries(t, ruleSlug))
	}
}

func anyOpen(t *testing.T) bool {
	t.Helper()
	return slices.ContainsFunc(storeEntries(t, ruleSlug), func(e map[string]any) bool { return e["status"] == "open" })
}

func startCommits(t *testing.T, before, after string) {
	t.Helper()
	t.Chdir(t.TempDir())
	ruleGit(t, "init", "-q", "-b", "main")
	testkit.WriteFile(t, closedRow, before)
	testkit.WriteFile(t, otherRow, "one\n")
	commitAll(t)
	ruleGit(t, "switch", "-qc", "work")
	testkit.WriteFile(t, closedRow, after)
	commitAll(t)
}

func commitAll(t *testing.T) {
	t.Helper()
	ruleGit(t, "add", "-A", "--", ".", ":!.verdict")
	ruleGit(t, "commit", "-q", "--allow-empty", "-m", "work")
}

func closeByReceipt(t *testing.T, sig, finding string) {
	t.Helper()
	const dir = ".verdict/state/" + ruleSlug
	tree := readcommon.JSONStr(dir+"/source.json", "content_tree")
	testkit.WriteFile(t, dir+"/verification.json", `[{"sig":"`+sig+`","verdict":"VERIFIED","verifyCmd":"true"}]`)
	testkit.WriteFile(t, dir+"/verify-receipt.json", toolReceipt("true", "", tree, 0, false))
	recordRule(t, []string{finding}, nil)
	ruleRemove(t, dir+"/verification.json", dir+"/verify-receipt.json")
	if got := storeEntries(t, ruleSlug)[0]; got["status"] != "addressed" {
		t.Fatalf("the receipt did not close the finding: %v", got)
	}
}

// What was fetched after a review is code that no review saw. A decision made
// then is about the reviewed code, and says so.
func TestADecisionAfterAFetchIsAboutTheReviewedCode(t *testing.T) {
	for _, status := range []string{"addressed", "false-positive", "wont-fix", "deferred"} {
		t.Run(status, func(t *testing.T) {
			startCommits(t, "one\n", "one\ndanger()\n")
			fetchRule(t, "main")
			finding := ruleFinding(closedRow, 2, "important")
			recordRule(t, []string{finding}, nil)
			sig := entrySig(t, storeEntries(t, ruleSlug)[0])
			testkit.WriteFile(t, closedRow, "one\ndanger(1)\n")
			commitAll(t)
			fetchRule(t, "main")
			decideRule(t, ruleRead(&testkit.Collector{}), sig, status)
			recordRule(t, []string{finding}, nil)
			if entry := storeEntries(t, ruleSlug)[0]; entry["status"] != "open" {
				t.Errorf("status %v, though nobody decided about the new line", entry["status"])
			}
		})
	}
}

// A pull request can be read before its commits are here. What was decided then
// stays once they arrive, as long as the code is the same.
func TestADecisionStaysWhenTheCommitsArrive(t *testing.T) {
	const twice = "\nx\ny\n\nclose()\n\nz\n"
	startCommits(t, "one\n", "one\n"+twice+strings.Repeat("filler\n", 9)+twice)
	testkit.WriteFile(t, otherRow, "one\nfixed\n")
	commitAll(t)
	source, _ := exec.CommandContext(t.Context(), "git", "rev-parse", "--show-toplevel").Output() //nolint:errcheck // the clone below fails without it
	base, head := revision(t, "main"), revision(t, "HEAD")
	first := diffOf(t)
	testkit.WriteFile(t, closedRow, "zero\none\n"+twice+strings.Repeat("filler\n", 9)+twice+"end\n")
	commitAll(t)
	later, second := revision(t, "HEAD"), diffOf(t)

	t.Chdir(t.TempDir())
	ruleGit(t, "init", "-q", "-b", "main")
	bundlePull(t, base, head, first)
	read := ruleRead(&testkit.Collector{})
	read.Pr = "7"
	recordRead(t, read, []string{ruleFinding(closedRow, 6, "important"), ruleFinding(otherRow, 2, "important")}, nil)
	for _, entry := range storeEntries(t, "7") {
		status := map[any]string{closedRow: "wont-fix", otherRow: "addressed"}[entry["path"]]
		decideRule(t, read, entrySig(t, entry), status)
	}
	ruleGit(t, "fetch", "-q", strings.TrimSpace(string(source)), "work")
	bundlePull(t, base, later, second)
	recordRead(t, read, nil, nil)
	for _, entry := range storeEntries(t, "7") {
		if entry["status"] == "open" {
			t.Errorf("%v is open again: %v", entry["path"], entry["history"])
		}
	}
}

func revision(t *testing.T, name string) string {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "git", "rev-parse", name).Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func diffOf(t *testing.T) string {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "git", "diff", "main", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func bundlePull(t *testing.T, base, head, diff string) {
	t.Helper()
	testkit.WriteFile(t, ".verdict/state/7/PR.json", fmt.Sprintf(`{"state":"OPEN","headRefOid":%q,"baseRefOid":%q}`, head, base))
	testkit.WriteFile(t, ".verdict/state/7/full.diff", diff)
	seedControls(t, ".verdict/state/7")
}

func ruleRemove(t *testing.T, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
}
