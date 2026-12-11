//go:build unix

package jq_test

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/jq"
)

const fifoDeadline = 5 * time.Second

func cappedWithin(t *testing.T, fifo, path string) error {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		_, err := jq.CappedFile(path, 1<<20)
		done <- err
	}()
	select {
	case err := <-done:
		return err
	case <-time.After(fifoDeadline):
		releaseFIFO(t, fifo, done)
		t.Fatalf("CappedFile(%s) blocked on a FIFO", filepath.Base(path))
		return nil
	}
}

func TestCappedFileRefusesAFIFOWithoutBlocking(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	fifo := filepath.Join(dir, "source.json")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	fifoLink := filepath.Join(dir, "fifo-link.json")
	if err := os.Symlink(fifo, fifoLink); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{fifo, fifoLink} {
		err := cappedWithin(t, fifo, path)
		if err == nil || errors.Is(err, jq.ErrTooLarge) {
			t.Errorf("CappedFile(%s) = %v; want an unreadable refusal", filepath.Base(path), err)
		}
	}
}

func TestCappedFileFollowsASymlinkToARegularFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	file := filepath.Join(dir, "PR.json")
	if err := os.WriteFile(file, []byte(`{"n":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{file, link} {
		got, err := jq.CappedFile(path, 1<<20)
		if err != nil || string(got) != `{"n":1}` {
			t.Errorf("CappedFile(%s) = %q, %v; want the file body", filepath.Base(path), got, err)
		}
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

func writeFIFO(fifo, body string) <-chan error {
	written := make(chan error, 1)
	go func() {
		w, err := os.OpenFile(fifo, os.O_WRONLY, 0)
		if err != nil {
			written <- err
			return
		}
		_, err = w.WriteString(body)
		written <- errors.Join(err, w.Close())
	}()
	return written
}

func requireWritten(t *testing.T, written <-chan error) {
	t.Helper()
	select {
	case err := <-written:
		if err != nil {
			t.Errorf("FIFO writer: %v", err)
		}
	case <-time.After(fifoDeadline):
		t.Error("the FIFO writer never finished")
	}
}

func readFIFO(t *testing.T, body string, limit int64) ([]byte, error) {
	t.Helper()
	fifo := filepath.Join(t.TempDir(), "review.fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	written := writeFIFO(fifo, body)
	t.Cleanup(func() {
		if r, err := os.OpenFile(fifo, os.O_RDONLY|syscall.O_NONBLOCK, 0); err == nil {
			_ = r.Close()
		}
	})
	type read struct {
		err error
		raw []byte
	}
	done := make(chan read, 1)
	go func() {
		raw, err := jq.CappedOperatorFile(fifo, limit)
		done <- read{raw: raw, err: err}
	}()
	select {
	case got := <-done:
		if got.err == nil {
			requireWritten(t, written)
		}
		return got.raw, got.err
	case <-time.After(fifoDeadline):
		t.Fatal("CappedOperatorFile did not finish reading a FIFO whose writer closed")
		return nil, nil
	}
}

func TestCappedOperatorFileReadsAFIFOWithAWriter(t *testing.T) { //nolint:revive // one table, read and compared
	t.Parallel()
	const body = `{"n":1}`
	for name, tc := range map[string]struct {
		wantErr error
		want    string
		limit   int64
	}{
		"within the cap": {limit: int64(len(body)), want: body},
		"over the cap":   {limit: int64(len(body)) - 1, wantErr: jq.ErrTooLarge},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			raw, err := readFIFO(t, body, tc.limit)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("CappedOperatorFile error = %v, want %v", err, tc.wantErr)
			}
			if string(raw) != tc.want {
				t.Errorf("CappedOperatorFile = %q, want %q", raw, tc.want)
			}
		})
	}
}
