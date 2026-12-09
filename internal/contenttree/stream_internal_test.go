package contenttree

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
)

// feed is a commander whose child writes to the command's sink in the steps a
// test chooses, so the test can look at the disk between two of them.
type feed func(sink io.Writer)

// Run implements [core.Commander].
func (f feed) Run(_ context.Context, cmd *core.Command) (core.Result, error) {
	f(cmd.StdoutSink)
	return core.Result{StdoutStreamed: true}, nil
}

// emit writes the next piece of the child's stdout.
func emit(t *testing.T, sink io.Writer, text string) {
	t.Helper()
	if _, err := io.WriteString(sink, text); err != nil {
		t.Error(err)
	}
}

// peek reads path while the child is still running.
func peek(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Error(err)
	}
	return string(raw)
}

// TestWriteCleanedStreamsEachBlobToItsFile pins that no blob waits for the
// end of the cat-file run: by the time git writes the next header, the file of
// the record before it holds its bytes.
//
// Break killed: collecting stdout and writing the files after the command
// returns leaves the first file untouched at that point.
func TestWriteCleanedStreamsEachBlobToItsFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	first, second := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	for _, f := range []string{first, second} {
		if err := os.WriteFile(f, []byte("stale\r\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var midRun string
	g := Git{Root: dir, Cmdr: feed(func(sink io.Writer) {
		emit(t, sink, "1111111111111111111111111111111111111111 blob 4\none\n\n")
		// A synchronous pipe: this returns once the reader asked for more.
		emit(t, sink, "2222222222222222222222222222222222222222 blob 4\n")
		midRun = peek(t, first)
		emit(t, sink, "two\n\n")
	})}
	err := g.writeCleaned(t.Context(), map[string]string{
		first:  "1111111111111111111111111111111111111111",
		second: "2222222222222222222222222222222222222222",
	})
	if err != nil {
		t.Fatalf("writeCleaned: %v", err)
	}
	if midRun != "one\n" {
		t.Errorf("first file during the run = %q, want its blob", midRun)
	}
	if got, err := os.ReadFile(second); err != nil || string(got) != "two\n" {
		t.Errorf("second file = %q, %v; want its blob", got, err)
	}
}

// TestRestoreEntryStreamsTheBlob pins the same for a kept entry: its bytes are
// on disk while cat-file is still running.
func TestRestoreEntryStreamsTheBlob(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	var midRun string
	g := Git{Root: dir, Cmdr: feed(func(sink io.Writer) {
		emit(t, sink, "first half, ")
		midRun = peek(t, filepath.Join(dir, "sub", "kept"))
		emit(t, sink, "second half")
	})}
	if err := g.restoreEntry(t.Context(), entry{path: "sub/kept", id: "abc"}, dir); err != nil {
		t.Fatalf("restoreEntry: %v", err)
	}
	if midRun != "first half, " {
		t.Errorf("file during the run = %q, want the bytes written so far", midRun)
	}
	got, err := os.ReadFile(filepath.Join(dir, "sub", "kept"))
	if err != nil || string(got) != "first half, second half" {
		t.Errorf("file = %q, %v; want the whole blob", got, err)
	}
}

// TestWriteCleanedRefusesAMalformedStream pins that a stream that is not the
// records asked for refuses, whatever part of it already reached the disk.
func TestWriteCleanedRefusesAMalformedStream(t *testing.T) {
	t.Parallel()
	const id = "1111111111111111111111111111111111111111"
	for name, stdout := range map[string]string{
		"nothing":          "",
		"missing object":   id + " missing\n",
		"another object":   "2222222222222222222222222222222222222222 blob 1\nx\n",
		"short body":       id + " blob 9\nx\n",
		"unterminated":     id + " blob 1\nxy",
		"not a size":       id + " blob -1\n",
		"warning in front": "warning: x\n" + id + " blob 1\nx\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			g := Git{Root: dir, Cmdr: feed(func(sink io.Writer) { emit(t, sink, stdout) })}
			if err := g.writeCleaned(t.Context(), map[string]string{filepath.Join(dir, "a"): id}); err == nil {
				t.Errorf("writeCleaned accepted %q", stdout)
			}
		})
	}
}

// truncated is a commander that cannot stream: it answers with the whole of
// its stdout and the flag its own capture set.
type truncated struct{}

// Run implements [core.Commander].
func (truncated) Run(context.Context, *core.Command) (core.Result, error) {
	return core.Result{Stdout: "partial\n", StdoutTruncated: true}, nil
}

// TestCaptureKeepsATruncationTheCommanderReported pins that the capture adds
// its own cap's overflow to the commander's flag and never replaces it: a
// commander that cut stdout short has still cut it short, however small the
// bytes that reached the capture.
//
// Break killed: assigning the capture's flag drops the commander's, and git's
// cut-off answer is read as the whole one.
func TestCaptureKeepsATruncationTheCommanderReported(t *testing.T) {
	t.Parallel()
	g := Git{Root: t.TempDir(), Cmdr: truncated{}}
	if _, err := g.run(t.Context(), "", "rev-parse", "HEAD"); err == nil || !strings.Contains(err.Error(), "printed more than") {
		t.Errorf("run = %v, want the over-cap refusal", err)
	}
}
