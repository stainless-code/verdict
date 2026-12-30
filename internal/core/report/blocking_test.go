package reportcore_test

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/cli"
	"github.com/stainless-code/verdict/internal/core"
	reportcore "github.com/stainless-code/verdict/internal/core/report"
	gatecli "github.com/stainless-code/verdict/internal/gate"
)

const (
	blockingLine = "  important  notes.txt:1  Usable body. (1fd35cea)"
	dismissLine  = "not a real problem? verdict triage acme/app 5101 --sig 1fd35cea --status false-positive " +
		`--rationale "<why, 30 characters or more>"`
)

func TestEveryNoNamesItsFindings(t *testing.T) {
	crossBundle(t, crossEntryJSON("important", ""))
	var human, diag bytes.Buffer
	r := &cli.Runner{Out: &human, Human: &human, Diag: &diag, Now: fixedRuntime().Now}
	args := []string{"--max-severity", "important", "--live", "skip", "--coverage", "warn"}
	if code := gatecli.Run(t.Context(), r, args, gatecli.Request{Repo: "acme/app", Pr: "5101"}); code != cli.ExitRefused {
		t.Fatalf("gate exits %d\n%s", code, human.String())
	}
	if !strings.Contains(human.String(), blockingLine+"\ntry: ") || !strings.Contains(human.String(), "or --status false-positive") {
		t.Errorf("gate says\n%s\nwant\n%s, and how to dismiss it", human.String(), blockingLine)
	}

	req := crossRequest()
	req.Flags = reportcore.Flags{}
	resp, ref := reportcore.Run(t.Context(), req)
	if ref != nil {
		t.Fatal(ref)
	}
	requireLines(t, resp.Human, "1. [open]"+blockingLine[1:], dismissLine,
		"next: fix the open findings or dismiss them, then post the review")
	next, ref := reportcore.RunNext(t.Context(), &core.NextRequest{ReadRequest: req.ReadRequest})
	if ref != nil {
		t.Fatal(ref)
	}
	want := "next: [open]" + blockingLine[1:] + "\n" +
		"to fix it, give your agent what this prints: verdict fix acme/app 5101 --sig 1fd35cea\n" + dismissLine
	if next.Human != want {
		t.Errorf("next says\n%s\nwant\n%s", next.Human, want)
	}
}

// A block clause stops the change without a severity asked for, so the gate's
// own next step names no command.
func TestANoOfABlockClauseSaysHowToDismiss(t *testing.T) {
	req := fixture(t, "["+securityFinding+"]")
	writeCompliancePolicy(t)
	resp, ref := reportcore.Run(t.Context(), &reportcore.Request{
		ReadRequest: req,
		Flags:       reportcore.Flags{Completeness: true},
	})
	if ref != nil {
		t.Fatal(ref)
	}
	const dismiss = "not a real problem? verdict triage acme/app 5101 --sig c1111111 --status false-positive " +
		`--rationale "<why, 30 characters or more>"`
	want := []string{"  critical  notes.txt:2  Body. (c1111111)"}
	if !slices.Equal(resp.Blocking, want) || resp.Dismiss != dismiss || resp.Gate.Close != "" {
		t.Errorf("the no lists\n%s\n%s\nwant\n%s\n%s", strings.Join(resp.Blocking, "\n"), resp.Dismiss, strings.Join(want, "\n"), dismiss)
	}
}

func TestTheGateOfABlockClausePrintsHowToDismiss(t *testing.T) {
	fixture(t, "["+securityFinding+"]")
	writeCompliancePolicy(t)
	var human bytes.Buffer
	r := &cli.Runner{Out: &human, Human: &human, Diag: &bytes.Buffer{}, Now: fixedRuntime().Now}
	gatecli.Run(t.Context(), r, []string{"--require-head", "--live", "skip", "--coverage", "warn"},
		gatecli.Request{Repo: "acme/app", Pr: "5101"})
	const want = "  critical  notes.txt:2  Body. (c1111111)\n" +
		"not a real problem? verdict triage acme/app 5101 --sig c1111111 --status false-positive "
	if !strings.Contains(human.String(), want) {
		t.Errorf("gate says\n%s\nwant\n%s", human.String(), want)
	}
}

func requireLines(t *testing.T, got []string, want ...string) {
	t.Helper()
	text := strings.Join(got, "\n") + "\n"
	for _, line := range want {
		if !strings.Contains(text, line+"\n") {
			t.Errorf("no line %q in\n%s", line, text)
		}
	}
}

func TestReportSpeaksOfThreadsOnlyAfterAPost(t *testing.T) {
	crossBundle(t, crossEntryJSON("important", ""))
	writeFile(t, crossStore+"/post.json", `{"head":"`+storeHeadSHA+`"}`)
	req := crossRequest()
	req.Flags = reportcore.Flags{}
	resp, ref := reportcore.Run(t.Context(), req)
	if ref != nil {
		t.Fatal(ref)
	}
	requireLines(t, resp.Human, "next: address open threads")
	if resp.Next != "address open threads" {
		t.Errorf("the envelope's next = %q", resp.Next)
	}
}
