package postcore

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/testenv"
)

const (
	unfinishedDir   = ".verdict/state/7"
	unfinishedRound = unfinishedDir + "/.run.rounds/01.review.json"
	unfinishedCopy  = "copy.json"
)

var wholeReview = testenv.MaybeFindingsReview("review.json", cleanReview+`,"coverage":[{"file":"notes.txt","ranges":"all"}]}`)

// approveFrom asks for an approval of the review in file, with every force
// there is, of a bundle whose reviewer was stopped.
func approveFrom(t *testing.T, file string) *core.RefusalError {
	t.Helper()
	if err := readcommon.WriteUnfinished(unfinishedDir, &readcommon.Unfinished{
		Agent: "claude", Code: "agent-timeout", Reason: "claude ran past the 300s watchdog and was killed",
	}); err != nil {
		t.Fatal(err)
	}
	return postFrom(t, file)
}

func postFrom(t *testing.T, file string) *core.RefusalError {
	t.Helper()
	cmdr := postCommander(t)
	cmdr.out["gh\x00api\x00user\x00--jq\x00.login"] = scriptResult{stdout: "reviewer-bot\n"}
	var warnings, human []string
	req := postTestReq(cmdr, Flags{Approve: "true", ReviewFile: file, Bind: true, Force: true}, &warnings, &human)
	_, ref := Run(context.Background(), req)
	return ref
}

func TestPostRefusesWhatAnUnfinishedReviewerLeft(t *testing.T) {
	for name, file := range map[string]string{
		"its review": unfinishedDir + "/review.json", "spelled another way": unfinishedDir + "/../7/./review.json",
		"one of its rounds": unfinishedRound, "a copy elsewhere": unfinishedCopy,
	} {
		t.Run(name, func(t *testing.T) { requireNotPosted(t, file) })
	}
}

func requireNotPosted(t *testing.T, file string) {
	t.Helper()
	t.Chdir(t.TempDir())
	postBundle(t, wholeReview)
	if err := errors.Join(writeTestFile(unfinishedRound, wholeReview+"\n"), writeTestFile(unfinishedCopy, wholeReview)); err != nil {
		t.Fatal(err)
	}
	if ref := approveFrom(t, file); ref == nil || ref.Code != readcommon.CodeReviewUnfinished {
		t.Fatalf("post = %v, want review-unfinished", ref)
	}
}

func TestPostTakesAReviewOfAnotherTool(t *testing.T) {
	t.Chdir(t.TempDir())
	postBundle(t, `{"schema_version":"1","findings":[]}`)
	other := filepath.Join(t.TempDir(), "other.json")
	if err := os.WriteFile(other, []byte(wholeReview), 0o600); err != nil {
		t.Fatal(err)
	}
	if ref := approveFrom(t, other); ref != nil {
		t.Errorf("post --review-file with a finished review = %v", ref)
	}
}

func TestPostNamesTheRunThatLeftNoReview(t *testing.T) {
	t.Chdir(t.TempDir())
	postBundle(t, wholeReview)
	if err := errors.Join(
		os.Remove(unfinishedDir+"/review.json"),
		writeTestFile(unfinishedDir+"/run.json", `{"execution":{"id":"a1","finders":2}}`),
		writeTestFile(unfinishedDir+"/launcher.json", `{"execution_id":"a1","status":"in-progress","failures":[{"phase":"x-finder-1","code":"agent-failed"}]}`),
	); err != nil {
		t.Fatal(err)
	}
	if ref := postFrom(t, unfinishedDir+"/review.json"); ref == nil || ref.Code != readcommon.CodeReviewUnfinished {
		t.Errorf("post = %v, want review-unfinished for the run that failed", ref)
	}
	if ref := postFrom(t, "nowhere.json"); ref == nil || ref.Code != codeMissingReviewFile {
		t.Errorf("post = %v, want missing-review-file for a file of the caller's own", ref)
	}
}

// Two reviewers were asked for, and the change has moved on since: a review by
// hand would be refused as panel-stale.
func TestPostOffersNoReviewByHandAfterTwoReviewers(t *testing.T) {
	t.Chdir(t.TempDir())
	postBundle(t, wholeReview)
	if err := errors.Join(
		os.Remove(unfinishedDir+"/review.json"),
		writeTestFile(unfinishedDir+"/launcher.json", `{"execution_id":"a1","status":"complete"}`),
	); err != nil {
		t.Fatal(err)
	}
	ref := postFrom(t, unfinishedDir+"/review.json")
	if ref == nil || ref.Code != codeMissingReviewFile || strings.Contains(core.RefusalHint(ref), "yourself") {
		t.Errorf("post = %v, hint %q; want no offer to write the review by hand", ref, core.RefusalHint(ref))
	}
}
