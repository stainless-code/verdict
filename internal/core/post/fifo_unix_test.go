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

const fifoDeadline = 5 * time.Second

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

func fifoRefusalCode(ref *core.RefusalError) string {
	if ref == nil {
		return ""
	}
	return ref.Code
}

func TestRunRefusesAFIFOBundleInputWithoutBlocking(t *testing.T) {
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

func sendThroughFIFO(fifo, body string) error {
	w, err := os.OpenFile(fifo, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, err = w.WriteString(body)
	return errors.Join(err, w.Close())
}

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
