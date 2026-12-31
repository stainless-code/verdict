//go:build unix

package postcore

import (
	"os"
	"syscall"
	"testing"

	"github.com/stainless-code/verdict/internal/readcommon"
)

// A run that starts while post reads the file has marked the review before its
// draft can be read.
func TestPostSeesAMarkSetWhileItReads(t *testing.T) {
	t.Chdir(t.TempDir())
	postBundle(t, wholeReview)
	const fifo = "review.fifo"
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	wrote := make(chan error, 1)
	go func() { wrote <- markThenWrite(fifo) }()
	if ref := postFrom(t, fifo); ref == nil || ref.Code != readcommon.CodeReviewUnfinished {
		t.Errorf("post = %v, want review-unfinished", ref)
	}
	if err := <-wrote; err != nil {
		t.Error(err)
	}
}

func markThenWrite(fifo string) error {
	out, err := os.OpenFile(fifo, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer func() { _ = out.Close() }()
	if err := readcommon.WriteUnfinished(unfinishedDir, &readcommon.Unfinished{Agent: "claude", StartedAt: "now"}); err != nil {
		return err
	}
	_, err = out.WriteString(wholeReview)
	return err
}

func TestPostNamesTheMarkBeforeTheMissingFile(t *testing.T) {
	t.Chdir(t.TempDir())
	postBundle(t, wholeReview)
	if err := os.Remove(unfinishedDir + "/review.json"); err != nil {
		t.Fatal(err)
	}
	if ref := approveFrom(t, unfinishedDir+"/review.json"); ref == nil || ref.Code != readcommon.CodeReviewUnfinished {
		t.Errorf("post = %v, want review-unfinished", ref)
	}
}
