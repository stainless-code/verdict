package postcore

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
)

const twoOpenPoints = `{"schema_version":"1","body":"Read it.","approved":true,"comments":[],` +
	`"receipts":[{"hunk":"notes.txt\tNEW\t1\t3","quote":"new line"}],"coverage":[{"file":"notes.txt","ranges":"all"}],` +
	`"spec_checks":[{"item":"The line is new","status":"violated","evidence":{"path":"notes.txt","line":2,"quote":"new line"}},` +
	`{"item":"The end is gone","status":"unmet","note":"It is still there."}]}`

func TestAForcedApprovalNamesEveryOpenPoint(t *testing.T) {
	t.Chdir(t.TempDir())
	postBundle(t, twoOpenPoints)
	cmdr := postCommander(t)
	cmdr.out["gh\x00api\x00user\x00--jq\x00.login"] = scriptResult{stdout: "reviewer-bot\n"}
	var warnings, human []string
	run := func(force bool) *core.RefusalError {
		_, ref := Run(context.Background(), postTestReq(cmdr, Flags{
			Approve: "true", ReviewFile: ".verdict/state/7/review.json", Bind: true, Force: force,
		}, &warnings, &human))
		return ref
	}
	const open = "The line is new; The end is gone"
	if ref := run(false); ref == nil || ref.Code != codeApproveBlocked || !strings.Contains(ref.Message, open) {
		t.Fatalf("refusal = %+v, want approve-blocked naming both points", ref)
	}
	if ref := run(true); ref != nil {
		t.Fatal(ref)
	}
	if !slices.ContainsFunc(cmdr.stdin, func(sent string) bool { return strings.Contains(sent, open) }) {
		t.Errorf("no posted text names %q: %q", open, cmdr.stdin)
	}
	receipt, err := os.ReadFile(".verdict/state/7/post.json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(receipt), `"detail":"`+open+`"`) {
		t.Errorf("post.json does not name both points:\n%s", receipt)
	}
}
