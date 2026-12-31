package recordcore_test

import (
	"fmt"
	"os"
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
	t.Parallel()
	for _, tc := range []struct{ who, edits, want string }{
		{who: "addressed", edits: otherRow, want: "addressed"},
		{who: "addressed", edits: closedRow, want: "open"},
		{who: "receipt", edits: otherRow, want: "addressed"},
		{who: "receipt", edits: closedRow, want: "open"},
		{who: "wont-fix", edits: otherRow, want: "wont-fix"},
		{who: "wont-fix", edits: closedRow, want: "wont-fix"},
	} {
		t.Run(tc.who+", then an edit of "+tc.edits, func(t *testing.T) {
			t.Parallel()
			repo := startCommits(t, "one\ncheck()\ntwo\n", "one\ntwo\n")
			repo.fetch(t, "main")
			finding := sideFinding(closedRow, sideOld, 2, "important")
			repo.record(t, []string{finding}, nil)
			repo.closeBy(t, tc.who, finding)
			repo.reviewAfterEdit(t, tc.edits)
			repo.reviewAfterEdit(t, "c.txt")
			if got := repo.stored(t, ruleSlug)[0]["status"]; got != tc.want {
				t.Errorf("status %v, want %s", got, tc.want)
			}
		})
	}
}

func (repo ruleRepo) closeBy(t *testing.T, who, finding string) {
	t.Helper()
	sig := entrySig(t, repo.stored(t, ruleSlug)[0])
	if who == "receipt" {
		repo.closeByReceipt(t, sig, finding)
		return
	}
	decideRule(t, repo.read(), sig, who)
}

func (repo ruleRepo) reviewAfterEdit(t *testing.T, path string) {
	t.Helper()
	repo.write(t, path, "one\ntwo\nthree\n")
	repo.commitAll(t)
	repo.fetch(t, "main")
	repo.record(t, nil, nil)
}

// A file can leave under one name and come back under another. What was decided
// about the lines it had is no decision about the ones it comes back with.
func TestADecisionDoesNotComeBackWithARenamedFile(t *testing.T) {
	t.Parallel()
	const danger = "one\ntwo\nthree\ndanger()\nfour\nfive\nsix\n"
	finding := ruleFinding(closedRow, 4, "important")
	changed := strings.Replace(danger, "danger()", "danger(1)", 1)
	renamed := func(t *testing.T, before func(ruleRepo)) ruleRepo {
		t.Helper()
		repo := startCommits(t, strings.Replace(danger, "danger()\n", "", 1), danger)
		repo.reviewCommit(t, finding)
		before(repo)
		repo.git(t, "mv", closedRow, "c.txt")
		repo.reviewCommit(t)
		return repo
	}
	for _, status := range []string{"false-positive", "addressed"} {
		t.Run(status+", renamed back", func(t *testing.T) {
			t.Parallel()
			repo := renamed(t, func(repo ruleRepo) { repo.closeBy(t, status, finding) })
			repo.git(t, "mv", "c.txt", closedRow)
			repo.write(t, closedRow, changed)
			repo.reviewCommit(t)
			repo.requireOpen(t)
			repo.reviewCommit(t, finding)
			repo.requireOpen(t)
		})
		t.Run(status+" while it was gone", func(t *testing.T) {
			t.Parallel()
			repo := renamed(t, func(ruleRepo) {})
			repo.git(t, "rm", "-q", "c.txt")
			repo.reviewCommit(t)
			repo.closeBy(t, status, finding)
			repo.write(t, closedRow, changed)
			repo.reviewCommit(t, finding)
			repo.requireOpen(t)
		})
	}
}

// While a file stays deleted, a decision about it stands: one that the change
// deletes, and one that the branch added and took away again.
func TestADecisionAboutADeletedFileStays(t *testing.T) {
	t.Parallel()
	for _, status := range []string{"wont-fix", "addressed"} {
		t.Run(status+", deleted by the change", func(t *testing.T) {
			t.Parallel()
			repo := startCommits(t, "one\ncheck()\n", "one\n")
			repo.git(t, "rm", "-qf", closedRow)
			finding := sideFinding(closedRow, sideOld, 2, "important")
			repo.reviewCommit(t, finding)
			repo.closeBy(t, status, finding)
			repo.stayClosed(t, finding)
		})
		t.Run(status+", added and deleted on the branch", func(t *testing.T) {
			t.Parallel()
			repo := startCommits(t, "one\n", "two\n")
			repo.write(t, "new.txt", "one\ndanger()\n")
			finding := ruleFinding("new.txt", 2, "important")
			repo.reviewCommit(t, finding)
			repo.git(t, "rm", "-qf", "new.txt")
			repo.reviewCommit(t)
			repo.closeBy(t, status, finding)
			repo.stayClosed(t)
		})
	}
}

func (repo ruleRepo) stayClosed(t *testing.T, findings ...string) {
	t.Helper()
	for _, text := range []string{"three\n", "four\n"} {
		repo.write(t, otherRow, text)
		repo.reviewCommit(t, findings...)
		if repo.anyOpen(t) {
			t.Fatalf("open again: %v", repo.stored(t, ruleSlug))
		}
	}
}

func (repo ruleRepo) reviewCommit(t *testing.T, findings ...string) {
	t.Helper()
	repo.commitAll(t)
	repo.fetch(t, "main")
	repo.record(t, findings, nil)
}

func (repo ruleRepo) requireOpen(t *testing.T) {
	t.Helper()
	if !repo.anyOpen(t) {
		t.Errorf("nothing is open: %v", repo.stored(t, ruleSlug))
	}
}

func (repo ruleRepo) anyOpen(t *testing.T) bool {
	t.Helper()
	return slices.ContainsFunc(repo.stored(t, ruleSlug), func(e map[string]any) bool { return e["status"] == "open" })
}

func startCommits(t *testing.T, before, after string) ruleRepo {
	t.Helper()
	repo := ruleRepo(testkit.Folder(t))
	repo.git(t, "init", "-q", "-b", "main")
	repo.write(t, closedRow, before)
	repo.write(t, otherRow, "one\n")
	repo.commitAll(t)
	repo.git(t, "switch", "-qc", "work")
	repo.write(t, closedRow, after)
	repo.commitAll(t)
	return repo
}

func (repo ruleRepo) commitAll(t *testing.T) {
	t.Helper()
	repo.git(t, "add", "-A", "--", ".", ":!.verdict")
	repo.git(t, "commit", "-q", "--allow-empty", "-m", "work")
}

func (repo ruleRepo) closeByReceipt(t *testing.T, sig, finding string) {
	t.Helper()
	const dir = ".verdict/state/" + ruleSlug
	tree := readcommon.JSONStr(repo.at(dir+"/source.json"), "content_tree")
	repo.write(t, dir+"/verification.json", `[{"sig":"`+sig+`","verdict":"VERIFIED","verifyCmd":"true"}]`)
	repo.write(t, dir+"/verify-receipt.json", toolReceipt("true", "", tree, 0, false))
	repo.record(t, []string{finding}, nil)
	for _, name := range []string{"/verification.json", "/verify-receipt.json"} {
		if err := os.Remove(repo.at(dir + name)); err != nil {
			t.Fatal(err)
		}
	}
	if got := repo.stored(t, ruleSlug)[0]; got["status"] != "addressed" {
		t.Fatalf("the receipt did not close the finding: %v", got)
	}
}

// What was fetched after a review is code that no review saw. A decision made
// then is about the reviewed code, and says so.
func TestADecisionAfterAFetchIsAboutTheReviewedCode(t *testing.T) {
	t.Parallel()
	for _, status := range []string{"addressed", "false-positive", "wont-fix", "deferred"} {
		t.Run(status, func(t *testing.T) {
			t.Parallel()
			repo := startCommits(t, "one\n", "one\ndanger()\n")
			repo.fetch(t, "main")
			finding := ruleFinding(closedRow, 2, "important")
			repo.record(t, []string{finding}, nil)
			sig := entrySig(t, repo.stored(t, ruleSlug)[0])
			repo.write(t, closedRow, "one\ndanger(1)\n")
			repo.commitAll(t)
			repo.fetch(t, "main")
			decideRule(t, repo.read(), sig, status)
			repo.record(t, []string{finding}, nil)
			if entry := repo.stored(t, ruleSlug)[0]; entry["status"] != "open" {
				t.Errorf("status %v, though nobody decided about the new line", entry["status"])
			}
		})
	}
}

// A pull request can be read before its commits are here. What was decided then
// stays once they arrive, as long as the code is the same.
func TestADecisionStaysWhenTheCommitsArrive(t *testing.T) {
	t.Parallel()
	const twice = "\nx\ny\n\nclose()\n\nz\n"
	repo := startCommits(t, "one\n", "one\n"+twice+strings.Repeat("filler\n", 9)+twice)
	repo.write(t, otherRow, "one\nfixed\n")
	repo.commitAll(t)
	base, head := repo.revision(t, "main"), repo.revision(t, "HEAD")
	first := repo.diffOf(t)
	repo.write(t, closedRow, "zero\none\n"+twice+strings.Repeat("filler\n", 9)+twice+"end\n")
	repo.commitAll(t)
	later, second := repo.revision(t, "HEAD"), repo.diffOf(t)

	source := repo
	repo = ruleRepo(testkit.Folder(t))
	repo.git(t, "init", "-q", "-b", "main")
	repo.bundlePull(t, base, head, first)
	read := repo.read()
	read.Pr = "7"
	repo.recordRead(t, read, []string{ruleFinding(closedRow, 6, "important"), ruleFinding(otherRow, 2, "important")}, nil)
	for _, entry := range repo.stored(t, "7") {
		status := map[any]string{closedRow: "wont-fix", otherRow: "addressed"}[entry["path"]]
		decideRule(t, read, entrySig(t, entry), status)
	}
	repo.git(t, "fetch", "-q", string(source), "work")
	repo.bundlePull(t, base, later, second)
	repo.recordRead(t, read, nil, nil)
	for _, entry := range repo.stored(t, "7") {
		if entry["status"] == "open" {
			t.Errorf("%v is open again: %v", entry["path"], entry["history"])
		}
	}
}

func (repo ruleRepo) revision(t *testing.T, name string) string {
	t.Helper()
	out, err := repo.command(t, "rev-parse", name).Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func (repo ruleRepo) diffOf(t *testing.T) string {
	t.Helper()
	out, err := repo.command(t, "diff", "main", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func (repo ruleRepo) bundlePull(t *testing.T, base, head, diff string) {
	t.Helper()
	repo.write(t, ".verdict/state/7/PR.json", fmt.Sprintf(`{"state":"OPEN","headRefOid":%q,"baseRefOid":%q}`, head, base))
	repo.write(t, ".verdict/state/7/full.diff", diff)
	seedControls(t, repo.at(".verdict/state/7"))
}
