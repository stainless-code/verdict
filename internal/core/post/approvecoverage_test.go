package postcore

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/coverage"
)

const cleanReview = `{"schema_version":"1","body":"Read it.","approved":true,"comments":[],` +
	`"receipts":[{"hunk":"notes.txt\tNEW\t1\t3","quote":"new line"}]`

func TestAnApprovalAsksForTheWholeChange(t *testing.T) {
	for _, tc := range []struct {
		name, claim, missing, hint string
		chunked                    bool
	}{
		{name: "everything read", claim: `,"coverage":[{"file":"notes.txt","ranges":"all"}]`},
		{name: "one line of three", claim: `,"coverage":[{"file":"notes.txt","ranges":"1"}]`, missing: "unattested: notes.txt", hint: `"coverage"`},
		{name: "nothing said", missing: `review.json has no "coverage"`, hint: `"coverage"`},
		{name: "every chunk read", claim: `,"chunks":["chunk-01","chunk-02"]`, chunked: true},
		{
			name: "coverage instead of chunks", claim: `,"coverage":[{"file":"notes.txt","ranges":"all"}]`, chunked: true,
			missing: `review.json names none of the 2 chunk(s) in "chunks"`, hint: printedChunks,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ref := approveBundle(t, cleanReview+tc.claim+"}", tc.chunked)
			if tc.missing != "" {
				requireMissing(t, ref, tc.missing, tc.hint)
			} else if ref != nil {
				t.Fatalf("refused: %v", ref)
			}
		})
	}
}

// printedChunks is what the hint and the troubleshooting page tell people to
// write.
const printedChunks = `"chunks": ["chunk-01", ...]`

// Whoever writes what the hint says, with the rest of the list filled in the
// same way, gets the approval.
func TestTheChunkHintWorksAsPrinted(t *testing.T) {
	page, err := os.ReadFile("../../../docs/troubleshooting.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(page), printedChunks) {
		t.Errorf("docs/troubleshooting.md does not say %s", printedChunks)
	}
	hint := core.RefusalHint(approveBundle(t, cleanReview+"}", true))
	_, rest, _ := strings.Cut(hint, "stamp review.json ")
	printed, _, found := strings.Cut(rest, " with every chunk")
	if !found {
		t.Fatalf("hint = %q, want it to print what to stamp", hint)
	}
	claim := strings.Replace(printed, "...", `"chunk-02"`, 1)
	if ref := approveBundle(t, cleanReview+","+claim+"}", true); ref != nil {
		t.Errorf("a review with %s is refused: %v", claim, ref)
	}
}

func requireMissing(t *testing.T, ref *core.RefusalError, missing, hint string) {
	t.Helper()
	if ref == nil || ref.Code != coverage.CodeIncomplete || !strings.Contains(ref.Message, missing) {
		t.Fatalf("refusal = %+v, want coverage-incomplete naming %q", ref, missing)
	}
	if got := core.RefusalHint(ref); !strings.Contains(got, hint) {
		t.Errorf("hint = %q, want %q", got, hint)
	}
}

func writeTwoChunks(t *testing.T) {
	t.Helper()
	const diff = "diff --git a/notes.txt b/notes.txt\n--- a/notes.txt\n+++ b/notes.txt\n@@ -1,3 +1,3 @@\n top\n-old line\n+new line\n bottom\n"
	for name, body := range map[string]string{
		"manifest.json": `{"schema_version":"1","chunks":[{"name":"chunk-01","diff":"chunks/chunk-01.diff"},{"name":"chunk-02","diff":"chunks/chunk-02.diff"}]}`,
		"chunk-01.diff": diff,
		"chunk-02.diff": diff,
	} {
		if err := writeTestFile(".verdict/state/7/chunks/"+name, body); err != nil {
			t.Fatal(err)
		}
	}
}

func approveBundle(t *testing.T, review string, chunked bool) *core.RefusalError {
	t.Helper()
	t.Chdir(t.TempDir())
	postBundle(t, review)
	if chunked {
		writeTwoChunks(t)
	}
	cmdr := postCommander(t)
	cmdr.out["gh\x00api\x00user\x00--jq\x00.login"] = scriptResult{stdout: "reviewer-bot\n"}
	var warnings, human []string
	_, ref := Run(context.Background(), postTestReq(cmdr, Flags{
		Approve: "true", ReviewFile: ".verdict/state/7/review.json", Bind: true,
	}, &warnings, &human))
	return ref
}
