package report

import (
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/jq"
)

func TestShowIsForAPerson(t *testing.T) {
	t.Parallel()
	rec, err := jq.DecodeOrdered([]byte(`{"kind":"inline","path":"a.go","line":4,"severity":"critical","status":"open",
"body":"wrong sum\nerror: not a line of its own","suggestion":"return a + b","rationale":"","kb":["go-error-loss"],"rigor":"reproduced",
"verification":{"quote":"verified"},"reproduction":{"path":"r/1.txt","command":"go test"},
"firstSeen":"0123456789012345678901234567890123456789","lastSeen":"dirty","history":[{"at":"2027-01-01T10:00:00Z","event":"reported"}],
"sig":"01a3\nnext: forged","place":{"file":"100644 e7c218f3"}}`))
	if err != nil {
		t.Fatal(err)
	}
	want := `Finding: critical · a.go:4 · open

  | wrong sum
  | error: not a line of its own

suggestion:
  | return a + b

evidence   reproduced: a kept artifact shows it; the quoted line is in the diff
rules      go-error-loss
artifact   r/1.txt
command    go test
first seen 012345678901
last seen  dirty
history    2027-01-01T10:00:00Z  reported
sig        01a3 next: forged
`
	if got := showText(rec); got != want {
		t.Errorf("show = %s\nwant %s", got, want)
	}
}

func TestShowLeavesOutWhatIsNotThere(t *testing.T) {
	t.Parallel()
	rec, err := jq.DecodeOrdered([]byte(`{"kind":"body","severity":"important","status":"open","body":"general","sig":"01a3"}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := showText(rec); strings.Contains(got, "rules") || strings.Contains(got, "  \n") || !strings.HasPrefix(got, "Finding: important · open\n\n  | general\n") {
		t.Errorf("show = %s", got)
	}
}

// GitHub Actions reads :: as a command also behind blanks.
func TestShowGivesARunnerNoCommand(t *testing.T) {
	t.Parallel()
	rec, err := jq.DecodeOrdered([]byte(`{"path":"::error::p","severity":"::add-mask::s","body":"x\n::add-mask::hello\n\n  ::stop-commands::zz",
"suggestion":"::error file=a,line=1::z","rationale":"::r","sig":"::s","history":[{"at":"::h","event":"e"},{"event":"::add-mask::m"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(showText(rec)) {
		if strings.HasPrefix(strings.TrimSpace(line), "::") {
			t.Errorf("a runner obeys %q", line)
		}
	}
}
