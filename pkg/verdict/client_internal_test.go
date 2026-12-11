package verdict

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
)

func TestNewDefaultsRepoRootToTheGitProbe(t *testing.T) {
	c := New(Options{})
	defer c.Close()
	if c.repoRoot == nil {
		t.Fatal("New left repoRoot nil")
	}
	got, want := reflect.ValueOf(c.repoRoot).Pointer(), reflect.ValueOf(readcommon.RepoRoot).Pointer()
	if got != want {
		t.Fatalf("repoRoot = %#x, want readcommon.RepoRoot at %#x", got, want)
	}
}

func TestConvertErr(t *testing.T) {
	if err := convertErr(nil); err != nil {
		t.Fatalf("convertErr(nil) = %v, want nil", err)
	}
	assertRefusalConverted(t)
	assertMissingToolConverted(t)
	if plain := errors.New("boom"); !errors.Is(convertErr(plain), plain) {
		t.Error("convertErr(plain) = a different error, want the same one")
	}
}

func assertRefusalConverted(t *testing.T) {
	t.Helper()
	warnings := []string{"w1", "w2"}
	err := convertErr(&core.RefusalError{Code: "unknown-sig", Message: "show: sig not in store", Warnings: warnings})
	got, ok := errors.AsType[*RefusalError](err)
	if !ok {
		t.Fatalf("err = %v, want *RefusalError", err)
	}
	if got.Code != "unknown-sig" || got.Message != "show: sig not in store" {
		t.Errorf("refusal = %+v, want the core code and message", got)
	}
	if got.Hint != core.HintFor("unknown-sig") || got.Hint == "" {
		t.Errorf("hint = %q, want the core hint for unknown-sig", got.Hint)
	}
	warnings[0] = "mutated"
	if got.Warnings[0] != "w1" {
		t.Errorf("warnings = %v, want a copy the core cannot mutate", got.Warnings)
	}
}

func assertMissingToolConverted(t *testing.T) {
	t.Helper()
	err := convertErr(fmt.Errorf("spawn: %w", &core.MissingToolError{Tool: "gh"}))
	toolErr, ok := errors.AsType[*MissingToolError](err)
	if !ok {
		t.Fatalf("err = %v, want *MissingToolError", err)
	}
	if toolErr.Tool != "gh" {
		t.Errorf("tool = %q, want gh", toolErr.Tool)
	}
	if toolErr.Error() != "missing tool: gh" {
		t.Errorf("Error() = %q, want the frozen missing-tool line", toolErr.Error())
	}
}

func TestLineWriterSplitsPartialLines(t *testing.T) {
	var got []string
	w := &lineWriter{onLine: func(line string) { got = append(got, line) }}
	for _, chunk := range []string{"one\ntw", "o\n", "three", "\nfour"} {
		n, err := w.Write([]byte(chunk))
		if err != nil {
			t.Fatalf("Write(%q): %v", chunk, err)
		}
		if n != len(chunk) {
			t.Errorf("Write(%q) = %d, want %d", chunk, n, len(chunk))
		}
	}
	if want := []string{"one", "two", "three"}; !equalLines(got, want) {
		t.Errorf("lines = %v, want %v (the unterminated tail must stay buffered)", got, want)
	}
}

func TestLineWriterLeadingNewline(t *testing.T) {
	var got []string
	w := &lineWriter{onLine: func(line string) { got = append(got, line) }}
	if n, err := w.Write([]byte("\nfirst\nsecond\n")); err != nil || n != len("\nfirst\nsecond\n") {
		t.Fatalf("Write = %d, %v; want the full count and nil", n, err)
	}
	if want := []string{"", "first", "second"}; !equalLines(got, want) {
		t.Errorf("lines = %q, want %q", got, want)
	}
	if n, err := w.Write([]byte("\ntail")); err != nil || n != len("\ntail") {
		t.Fatalf("second Write = %d, %v", n, err)
	}
	if want := []string{"", "first", "second", ""}; !equalLines(got, want) {
		t.Errorf("lines after the second write = %q, want %q", got, want)
	}
}

func TestStreamWriterRoutes(t *testing.T) {
	progress := &recordingProgress{}
	c := New(Options{Progress: progress})
	if _, err := c.streamWriter(true).Write([]byte("human line\n")); err != nil {
		t.Fatalf("write human: %v", err)
	}
	if _, err := c.streamWriter(false).Write([]byte("diag line\n")); err != nil {
		t.Fatalf("write diag: %v", err)
	}
	if !equalLines(progress.human, []string{"human line"}) {
		t.Errorf("human = %v, want the human line only", progress.human)
	}
	if !equalLines(progress.diag, []string{"diag line"}) {
		t.Errorf("diag = %v, want the diagnostic line only", progress.diag)
	}
	quiet := New(Options{})
	if n, err := quiet.streamWriter(true).Write([]byte("dropped\n")); err != nil || n != len("dropped\n") {
		t.Errorf("discarding Write = %d, %v; want the full count and nil", n, err)
	}
}

func TestWireJSONKeepsStoredOrder(t *testing.T) {
	raw := wireJSON(jq.NewObj("second", 2, "first", 1))
	if string(raw) != `{"second":2,"first":1}` {
		t.Errorf("wireJSON = %s, want the stored order", raw)
	}
	if bytes.Contains(raw, []byte(`"Fields"`)) {
		t.Errorf("wireJSON = %s, want the profile, not the Obj struct", raw)
	}
	if wireJSON(nil) != nil {
		t.Error("wireJSON(nil) = non-nil, want nil")
	}
}

type recordingProgress struct {
	human []string
	diag  []string
}

func (p *recordingProgress) Human(line string) { p.human = append(p.human, line) }

func (p *recordingProgress) Warn(string) {}

func (p *recordingProgress) Diag(line string) { p.diag = append(p.diag, line) }

func equalLines(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func TestRefusalErrCarriesProblems(t *testing.T) {
	t.Parallel()
	problem := core.ReceiptMissingProblem("pkg/a.go\tNEW\t1\t5")
	err := refusalErr(core.InsufficientRefusal("1 hunk without receipt", []core.Problem{problem}))
	ref, ok := errors.AsType[*RefusalError](err)
	if !ok || len(ref.Problems) != 1 || ref.Problems[0].Code != "receipt-missing" || ref.Problems[0].Fix == "" {
		t.Fatalf("refusal = %+v, want the receipt-missing problem", err)
	}
}
