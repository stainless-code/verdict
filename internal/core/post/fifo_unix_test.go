//go:build unix

package postcore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/testenv"
)

// fifoDeadline bounds a Run that must refuse at once: every bundle read opens
// non-blocking, so a Run still going here regressed to a plain open.
const fifoDeadline = 5 * time.Second

// runWithFIFO swaps one bundle input for a FIFO and dry-runs post under
// [fifoDeadline]. A Run still going at the deadline regressed to a plain open:
// the blocked reader is released and joined, then the test fails.
func runWithFIFO(t *testing.T, name string) *core.RefusalError {
	t.Helper()
	t.Chdir(t.TempDir())
	postBundle(t, postReview)
	fifo := ".verdict/state/7/" + name
	if err := os.Remove(fifo); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	done := make(chan *core.RefusalError, 1)
	go func() {
		var warnings, human []string
		req := postTestReq(postCommander(t), Flags{
			Approve: "false", ReviewFile: ".verdict/state/7/review.json", DryRun: true,
		}, &warnings, &human)
		_, ref := Run(context.Background(), req)
		done <- ref
	}()
	select {
	case ref := <-done:
		return ref
	case <-time.After(fifoDeadline):
		releaseFIFO(t, fifo, done)
		t.Fatalf("Run blocked on %s as a FIFO", name)
		return nil
	}
}

// fifoRefusalCode is the refusal's code, "" for no refusal.
func fifoRefusalCode(ref *core.RefusalError) string {
	if ref == nil {
		return ""
	}
	return ref.Code
}

// TestRunRefusesAFIFOBundleInputWithoutBlocking pins the shared readers: a
// local process that swaps a bundle file for a FIFO after fetch must get a
// prompt typed refusal (or a clean run when the input is optional), never a
// Run that waits for a writer forever.
//
// Break killed: reading bundle JSON through a plain [os.Open] makes every leg
// wait for a writer and the deadline fires.
func TestRunRefusesAFIFOBundleInputWithoutBlocking(t *testing.T) {
	// want is the refusal code the swapped input yields; "" means the input is
	// optional and the dry run completes without it.
	for name, want := range map[string]string{
		"PR.json": "controls-stale", "full.diff": "missing-diff", "record.json": "", "review.json": "missing-review-file",
	} {
		t.Run(name, func(t *testing.T) {
			ref := runWithFIFO(t, name)
			if got := fifoRefusalCode(ref); got != want {
				t.Fatalf("Run with %s as a FIFO = %v; want refusal code %q", name, ref, want)
			}
		})
	}
}

// releaseFIFO unblocks a reader stuck in open(2) by opening the FIFO for
// writing, then joins the worker so none leaks behind a failed test.
func releaseFIFO[T any](t *testing.T, fifo string, done <-chan T) {
	t.Helper()
	deadline := time.After(fifoDeadline)
	for {
		if fd, err := syscall.Open(fifo, syscall.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
			_ = syscall.Close(fd)
		}
		select {
		case <-done:
			return
		case <-deadline:
			t.Error("the blocked worker could not be released and is leaked")
			return
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// startFIFOWriter sends body into fifo once a reader opens it, and reports how
// that ended. A Run that fails before it opens the FIFO leaves the writer
// parked in open(2), so the cleanup opens the read end until the writer is
// done.
func startFIFOWriter(t *testing.T, fifo, body string) <-chan error {
	t.Helper()
	written, finished := make(chan error, 1), make(chan struct{})
	go func() {
		defer close(finished)
		written <- sendThroughFIFO(fifo, body)
	}()
	t.Cleanup(func() { releaseFIFOWriter(t, fifo, finished) })
	return written
}

// sendThroughFIFO waits for a reader, then writes body.
func sendThroughFIFO(fifo, body string) error {
	w, err := os.OpenFile(fifo, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, err = w.WriteString(body)
	return errors.Join(err, w.Close())
}

// releaseFIFOWriter opens the read end until the writer is done: it may not
// have reached open(2) yet, so one open could come too early.
func releaseFIFOWriter(t *testing.T, fifo string, finished <-chan struct{}) {
	t.Helper()
	deadline := time.After(fifoDeadline)
	for {
		if r, err := os.OpenFile(fifo, os.O_RDONLY|syscall.O_NONBLOCK, 0); err == nil {
			_ = r.Close()
		}
		select {
		case <-finished:
			return
		case <-deadline:
			t.Error("the FIFO writer stays parked in open and is leaked")
			return
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// TestFIFOWriterIsReleasedWhenNoReaderComes pins the helper the FIFO tests
// share: a test whose Run fails before it opens the FIFO still ends with its
// writer done.
//
// The FIFO lives in the outer test's directory, so it outlives the subtest:
// removing it at the subtest's end would end a writer that had not reached
// open(2) yet with ENOENT, and the guard would pass without the cleanup
// whenever the writer lost that race. With the FIFO still in place, a writer
// that nothing releases parks in open(2) for good.
//
// Break killed: without the cleanup the writer stays parked in open(2) past the
// end of its test and the deadline fires.
func TestFIFOWriterIsReleasedWhenNoReaderComes(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "never-read.fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	var written <-chan error
	t.Run("a test that never reads", func(t *testing.T) {
		written = startFIFOWriter(t, fifo, "unread")
	})
	select {
	case err := <-written:
		t.Logf("the released writer ended with: %v", err)
	case <-time.After(fifoDeadline):
		t.Fatal("the writer is still parked after its test ended")
	}
}

// TestRunReadsAnOperatorReviewFileFromAFIFO pins the other half of the rule: a
// path the operator names with --review-file keeps normal read semantics, so a
// pipe with a writer (the shape of /dev/stdin and <(cmd)) is read, not refused
// as not-regular. The bundle's own review.json, by contrast, is refused without
// blocking (see the review.json leg above).
//
// Break killed: routing the operator path through noblock refuses the FIFO as
// not-regular and the dry run fails.
func TestRunReadsAnOperatorReviewFileFromAFIFO(t *testing.T) {
	t.Chdir(t.TempDir())
	postBundle(t, postReview)
	fifo := "operator-review.fifo"
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	writeErr := startFIFOWriter(t, fifo, testenv.MaybeFindingsReview("review.json", postReview))
	done := make(chan *core.RefusalError, 1)
	go func() {
		var warnings, human []string
		req := postTestReq(postCommander(t), Flags{Approve: "false", ReviewFile: fifo, DryRun: true}, &warnings, &human)
		_, ref := Run(context.Background(), req)
		done <- ref
	}()
	select {
	case ref := <-done:
		if ref != nil {
			t.Fatalf("Run with --review-file as a FIFO = %v; want a clean dry run", ref)
		}
	case <-time.After(fifoDeadline):
		releaseFIFO(t, fifo, done)
		t.Fatal("Run blocked reading an operator --review-file FIFO")
	}
	if err := <-writeErr; err != nil {
		t.Fatalf("FIFO writer: %v", err)
	}
}

// TestRunReadsAPipedReviewFileOnce pins the single read: a pipe answers once,
// so every later use of the review (the chunk attestation, record's staleness
// hash) has to come from the bytes the first read returned. The bundle carries
// a chunk manifest and a record of the piped review, which are the two paths
// that used to open the file again.
//
// Break killed: reopening --review-file in either path waits for a second
// writer that never comes, and the deadline fires.
func TestRunReadsAPipedReviewFileOnce(t *testing.T) { //nolint:revive // fixture, writer and deadline read as one flow
	t.Chdir(t.TempDir())
	postBundle(t, postReview)
	dir := ".verdict/state/7"
	diff, err := os.ReadFile(dir + "/full.diff")
	if err != nil {
		t.Fatal(err)
	}
	piped := testenv.MaybeFindingsReview("review.json", postReview)
	sum := sha256.Sum256([]byte(piped))
	for path, body := range map[string]string{
		dir + "/chunks/manifest.json": `{"schema_version":"1","chunks":[{"name":"chunk-01"}]}`,
		dir + "/chunks/chunk-01.diff": string(diff),
		dir + "/record.json": `{"schema_version":"1","head":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",` +
			`"diff_sha256":"` + fileSHA256(dir+"/full.diff") + `","review_sha256":"` + hex.EncodeToString(sum[:]) + `",` +
			`"approval":{"approved":false,"reason":"recorded decision","tier":"important"}}`,
	} {
		if err := writeTestFile(path, body); err != nil {
			t.Fatal(err)
		}
	}
	fifo := "operator-review.fifo"
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	writeErr := startFIFOWriter(t, fifo, piped)
	type outcome struct {
		resp *Response
		ref  *core.RefusalError
	}
	done := make(chan outcome, 1)
	go func() {
		var warnings, human []string
		req := postTestReq(postCommander(t), Flags{Approve: "false", ReviewFile: fifo, DryRun: true}, &warnings, &human)
		resp, ref := Run(context.Background(), req)
		done <- outcome{resp, ref}
	}()
	select {
	case got := <-done:
		if got.ref != nil {
			t.Fatalf("Run with a piped --review-file = %v; want a clean dry run", got.ref)
		}
	case <-time.After(fifoDeadline):
		releaseFIFO(t, fifo, done)
		t.Fatal("Run opened the piped --review-file a second time")
	}
	if err := <-writeErr; err != nil {
		t.Fatalf("FIFO writer: %v", err)
	}
}

// TestRunTreatsAnAbsoluteSpellingOfTheBundleReviewAsTheBundles pins the path
// rule end to end: naming the bundle's own review.json by its absolute path
// still opens it without waiting for a writer.
//
// Break killed: comparing the two paths as text makes the absolute spelling an
// operator path, and the plain open waits on the FIFO.
func TestRunTreatsAnAbsoluteSpellingOfTheBundleReviewAsTheBundles(t *testing.T) {
	t.Chdir(t.TempDir())
	postBundle(t, postReview)
	abs, err := filepath.Abs(".verdict/state/7/review.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(abs); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(abs, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	done := make(chan *core.RefusalError, 1)
	go func() {
		var warnings, human []string
		req := postTestReq(postCommander(t), Flags{Approve: "false", ReviewFile: abs, DryRun: true}, &warnings, &human)
		_, ref := Run(context.Background(), req)
		done <- ref
	}()
	select {
	case ref := <-done:
		if got := fifoRefusalCode(ref); got != "missing-review-file" {
			t.Fatalf("Run = %v; want missing-review-file", ref)
		}
	case <-time.After(fifoDeadline):
		releaseFIFO(t, abs, done)
		t.Fatal("Run blocked on the bundle's review.json named by its absolute path")
	}
}
