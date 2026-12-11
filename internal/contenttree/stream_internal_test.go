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

type feed func(sink io.Writer)

func (f feed) Run(_ context.Context, cmd *core.Command) (core.Result, error) {
	f(cmd.StdoutSink)
	return core.Result{StdoutStreamed: true}, nil
}

func emit(t *testing.T, sink io.Writer, text string) {
	t.Helper()
	if _, err := io.WriteString(sink, text); err != nil {
		t.Error(err)
	}
}

func peek(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Error(err)
	}
	return string(raw)
}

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

type truncated struct{}

func (truncated) Run(context.Context, *core.Command) (core.Result, error) {
	return core.Result{Stdout: "partial\n", StdoutTruncated: true}, nil
}

func TestCaptureKeepsATruncationTheCommanderReported(t *testing.T) {
	t.Parallel()
	g := Git{Root: t.TempDir(), Cmdr: truncated{}}
	if _, err := g.run(t.Context(), "", "rev-parse", "HEAD"); err == nil || !strings.Contains(err.Error(), "printed more than") {
		t.Errorf("run = %v, want the over-cap refusal", err)
	}
}
