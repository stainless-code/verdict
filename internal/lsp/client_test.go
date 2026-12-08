package lsp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/query"
	verifycore "github.com/stainless-code/verdict/internal/core/verify"
	"github.com/stainless-code/verdict/internal/testenv"
)

// readyAs is ready for a client with these capabilities.
func readyAs(t *testing.T, cfg *Config, root string, capabilities any) (*session, wireFrame) {
	t.Helper()
	s := startSession(t, cfg)
	answer := s.initializeAs(1, capabilities, nil)
	s.notify(methodInitialized, map[string]any{})
	openDoc(s, fileURI(root, "notes.txt"), 1, notesText)
	s.barrier(2, 0)
	return s, answer
}

// wantNoProof fails when a run left a receipt or a history.
func wantNoProof(t *testing.T, root string) {
	t.Helper()
	for _, written := range []string{verifycore.ReceiptFile, verifycore.HistoryFile} {
		if _, err := os.Stat(filepath.Join(root, ".verdict", "state", "local-1", written)); err == nil {
			t.Errorf("%s was written", written)
		}
	}
}

// TestVerifyRefusesAPatchReplacedAfterTheGate swaps patch.json between the
// editor's gate and the service's read, as a fix agent can: nothing runs, so
// no result for another check is ever labeled with the asked finding.
func TestVerifyRefusesAPatchReplacedAfterTheGate(t *testing.T) {
	t.Parallel()
	const (
		stale   = "no-verify-cmd: patch.json's verifyCmd is not the one read for finding c1111111, so nothing ran"
		unnamed = "no-verify-cmd: patch.json no longer names finding c1111111, so nothing ran"
	)
	for name, tc := range map[string]struct{ replaced, want string }{
		"another finding's check": {
			replaced: `{"findingSig":"` + sigImp + `","verifyCmd":"true"}`,
			want:     "no-verify-cmd: patch.json's verifyCmd checks finding " + shortSig(sigImp) + ", not c1111111",
		},
		"another command for no finding":   {replaced: `{"verifyCmd":"false"}`, want: unnamed},
		"the same command, name dropped":   {replaced: `{"verifyCmd":"true"}`, want: unnamed},
		"another command for the same one": {replaced: `{"findingSig":"` + sigCrit + `","verifyCmd":"false"}`, want: stale},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := fixtureRoot(t)
			writePatch(t, root, sigCrit, "true", "")
			cfg := newConfig(root)
			cfg.verify = func(ctx context.Context, req *verifycore.Request) (*verifycore.Response, *core.RefusalError) {
				writeFile(t, root, ".verdict/state/local-1/patch.json", tc.replaced)
				return verifycore.Run(ctx, req)
			}
			s := ready(t, cfg, root)
			_, resp := execute(s, 3, CommandVerify, target(root, sigCrit))
			refusedWith(t, name, &resp, "no-verify-cmd")
			wantText(t, "message", resp.Error.Message, tc.want)
			wantNoProof(t, root)
			finishOK(t, s, 4)
		})
	}
}

// TestAcceptNeedsNoReadablePatch proves a damaged patch.json blocks verify,
// which reads it, and not accept, which records its default rationale.
func TestAcceptNeedsNoReadablePatch(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	cfg := newConfig(root)
	cfg.verify = noVerify(t)
	s := ready(t, cfg, root)
	writeFile(t, root, ".verdict/state/local-1/patch.json", `{"findingSig":`)
	_, resp := execute(s, 3, CommandVerify, target(root, sigCrit))
	refusedWith(t, "verify with a damaged patch.json", &resp, "corrupt-store")
	_, resp = execute(s, 4, CommandAccept, target(root, sigCrit))
	if resp.Error != nil {
		t.Fatalf("accept = %s", resp.raw)
	}
	wantStored(t, root, sigCrit, "addressed", "Finding c1111111 body with enough substance.")
	finishOK(t, s, 5)
}

// wantCommandClient fails unless the session answers as to a client that
// reads no code action literal and said nothing about hover.
func wantCommandClient(t *testing.T, root string, capabilities any) {
	t.Helper()
	s, answer := readyAs(t, newConfig(root), root, capabilities)
	if !strings.Contains(string(answer.Result), `"codeActionProvider":true,`) {
		t.Errorf("initialize = %s", answer.raw)
	}
	uri := fileURI(root, "notes.txt")
	at := map[string]any{"line": 1, "character": 0}
	s.request(3, methodCodeAction, map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"range":        map[string]any{"start": at, "end": at},
		"context":      map[string]any{"diagnostics": []any{}},
	})
	_, resp := s.awaitResponse(3)
	first := `[{"title":"verdict: accept c1111111 (mark addressed)","command":"verdict.accept",` +
		`"arguments":[{"root":"` + query.RootID(root) + `","bundle":"local-1","sig":"` + sigCrit + `"}]},{"title":`
	got := string(resp.Result)
	if !strings.HasPrefix(got, first) {
		t.Errorf("codeAction = %s", got)
	}
	for _, literal := range []string{`"kind"`, `"diagnostics"`} {
		if strings.Contains(got, literal) {
			t.Errorf("codeAction carries %s: %s", literal, got)
		}
	}
	if hover := hoverAt(t, s, 4, uri, 1, 0); !strings.Contains(string(hover.Result), `"kind":"markdown"`) {
		t.Errorf("hover = %s, want markdown", hover.raw)
	}
	finishOK(t, s, 5)
}

// TestCodeActionsFollowTheClient pins the two answer shapes: a client without
// literal support gets commands and a plain provider flag, never a CodeAction.
// A capability of the wrong type reads as absent.
func TestCodeActionsFollowTheClient(t *testing.T) {
	t.Parallel()
	for name, capabilities := range map[string]any{
		"no capabilities": map[string]any{},
		"wrong types": map[string]any{"textDocument": map[string]any{
			"codeAction": map[string]any{"codeActionLiteralSupport": true},
			"hover":      map[string]any{"contentFormat": "plaintext"},
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			wantCommandClient(t, fixtureRoot(t), capabilities)
		})
	}
}

// plainHover reads a hover answered to a client that reads only plain text.
func plainHover(t *testing.T, s *session, id int, uri string) string {
	t.Helper()
	resp := hoverAt(t, s, id, uri, 1, 4)
	var result hoverResult
	if err := json.Unmarshal(resp.Result, &result); err != nil || result.Contents.Kind != "plaintext" {
		t.Fatalf("hover answered %s", resp.raw)
	}
	return result.Contents.Value
}

func formats(kinds ...string) map[string]any {
	return map[string]any{"textDocument": map[string]any{"hover": map[string]any{"contentFormat": kinds}}}
}

// TestPlaintextHover pins the hover for a plain text client: no Markdown, the
// body and quote indented, control and bidi runes gone, and the same caps.
func TestPlaintextHover(t *testing.T) {
	t.Parallel()
	root := richRoot(t)
	writePatch(t, root, sigCrit, "go test ./...", "")
	s, _ := readyAs(t, newConfig(root), root, formats("plaintext"))
	want := "critical · rigor walked · open\n\n" +
		"  The loop drops the last row.\n" +
		"  See [the docs](command:evil) and ![p](http://x/y.png).\n\n" +
		"Evidence (quote verified):\n\n" +
		"  \tfor i := 0; i < n-1; i++ {\n  ```\n\n" +
		"- Lens: correctness\n" +
		"- Rule: semgrep go.loop.off-by-one\n" +
		"- KB: KB-LOOP-01 (" + fileURI(root, ".verdict/kb.jsonl") + "#L2), PACK-2\n" +
		"- Proof: not run · go test ./...\n" +
		"- Finding c1111111 in local-1"
	wantText(t, "hover", plainHover(t, s, 3, fileURI(root, "notes.txt")), want)
	finishOK(t, s, 4)

	hostile := checkout(t)
	long := "- Proof: fresh-pass \\u001b[31m\\u202e" + strings.Repeat("a", 3000)
	writeBundle(t, hostile, "local-1", strings.Replace(findingJSON(sigCrit, "open", "critical", "notes.txt", 2),
		"Finding c1111111 body with enough substance.", long, 1))
	s, _ = readyAs(t, newConfig(hostile), hostile, formats("plaintext"))
	body := strings.Split(plainHover(t, s, 3, fileURI(hostile, "notes.txt")), "\n\n")[1]
	// 2000 runes with the ellipsis, then the two unseen runes dropped.
	wantText(t, "body", body, "  - Proof: fresh-pass [31m"+strings.Repeat("a", 1973)+"…")
	finishOK(t, s, 4)

	both, _ := readyAs(t, newConfig(root), root, formats("plaintext", "markdown"))
	if got := hoverAt(t, both, 3, fileURI(root, "notes.txt"), 1, 0); !strings.Contains(string(got.Result), `"kind":"markdown"`) {
		t.Errorf("hover for a client that reads both = %s", got.raw)
	}
	finishOK(t, both, 4)
}

// heldModel holds one step of a write so a test can cancel around it.
type heldModel struct {
	ReadModel
	entered, release chan struct{}
	// hangDetail makes every composition after a write wait for its context.
	hangDetail bool
	wrote      atomic.Bool
}

func newHeld(cfg *Config, root string) *heldModel {
	held := &heldModel{
		ReadModel: productionLayer(cfg, []servedRoot{newServedRoot(root, false)}),
		entered:   make(chan struct{}),
		release:   make(chan struct{}),
	}
	cfg.Layer = held
	return held
}

func (h *heldModel) hold() {
	close(h.entered)
	<-h.release
}

// Invalidate is the first thing a committed write does.
func (h *heldModel) Invalidate() {
	h.wrote.Store(true)
	if !h.hangDetail {
		h.hold()
	}
	h.ReadModel.Invalidate()
}

func (h *heldModel) Detail(ctx context.Context, rootID, bundle string) (*query.View, error) {
	if h.hangDetail && h.wrote.Load() {
		close(h.entered)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return h.ReadModel.Detail(ctx, rootID, bundle)
}

// heldRationale holds accept before it writes.
type heldRationale struct{ *heldModel }

func (h heldRationale) AcceptRationale(ctx context.Context, rootID, bundle, sig string) (string, error) {
	h.hold()
	return h.ReadModel.AcceptRationale(ctx, rootID, bundle, sig)
}

func reached(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	testenv.Until(t, func() bool {
		select {
		case <-ch:
			return true
		default:
			return false
		}
	})
}

// cancelHeld cancels request 3 while it is held, and lets it go on once the
// server has read the cancel.
func cancelHeld(t *testing.T, s *session, held *heldModel) {
	t.Helper()
	reached(t, held.entered)
	s.notify(methodCancel, map[string]any{"id": 3})
	s.barrier(4, 0)
	close(held.release)
}

// TestACommittedWriteRepublishesThroughACancel cancels a dismissal after it
// is stored: the diagnostic still clears and the command still answers.
func TestACommittedWriteRepublishesThroughACancel(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	cfg := newConfig(root)
	held := newHeld(cfg, root)
	s := ready(t, cfg, root)
	arg := target(root, sigCrit)
	arg["rationale"] = "The quoted code does not behave as the finding describes."
	mark := len(s.snapshot())
	s.request(3, methodExecuteCommand, map[string]any{"command": CommandDismiss, "arguments": []any{arg}})
	cancelHeld(t, s, held)
	frames, resp := s.awaitResponse(3)
	if resp.Error != nil {
		t.Fatalf("dismiss = %s", resp.raw)
	}
	want := fileURI(root, "notes.txt") + " v1 "
	if got := summarize(publishes(t, frames[mark:])); !strings.Contains(got, want) {
		t.Errorf("publishes = %q, want %q cleared", got, want)
	}
	finishOK(t, s, 5)
}

// TestACancelBeforeTheWriteStopsIt cancels an accept before triage: nothing
// is stored.
func TestACancelBeforeTheWriteStopsIt(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	cfg := newConfig(root)
	held := newHeld(cfg, root)
	cfg.Layer = heldRationale{held}
	s := ready(t, cfg, root)
	before := readStore(t, root)
	s.request(3, methodExecuteCommand, map[string]any{"command": CommandAccept, "arguments": []any{target(root, sigCrit)}})
	cancelHeld(t, s, held)
	_, resp := s.awaitResponse(3)
	wantError(t, "a canceled accept", &resp, rpcRequestCancelled)
	if readStore(t, root) != before {
		t.Error("a canceled accept wrote the store")
	}
	finishOK(t, s, 5)
}

// TestTheRefreshAfterAWriteIsBounded proves a composition that never returns
// ends at the refresh budget, says so, and lets the command answer.
func TestTheRefreshAfterAWriteIsBounded(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	cfg := newConfig(root)
	cfg.lim.refresh = 20 * time.Millisecond
	held := newHeld(cfg, root)
	held.hangDetail = true
	s := ready(t, cfg, root)
	frames, resp := execute(s, 3, CommandAccept, target(root, sigCrit))
	if resp.Error != nil {
		t.Fatalf("accept = %s", resp.raw)
	}
	want := "verdict: diagnostics did not refresh within 20ms of the write; run verdict.refresh"
	if got := logs(t, frames); !slices.Contains(got, want) {
		t.Errorf("logs = %q, want %q", got, want)
	}
	finishOK(t, s, 4)
}

// TestTheRefreshAfterAWriteEndsWithTheSession proves the refresh belongs to
// the session: ending it stops a composition no budget would.
func TestTheRefreshAfterAWriteEndsWithTheSession(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	cfg := newConfig(root)
	cfg.lim.refresh = 24 * time.Hour
	held := newHeld(cfg, root)
	held.hangDetail = true
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := startSessionCtx(ctx, t, cfg)
	s.initialize(1, nil)
	s.notify(methodInitialized, map[string]any{})
	s.request(3, methodExecuteCommand, map[string]any{"command": CommandAccept, "arguments": []any{target(root, sigCrit)}})
	reached(t, held.entered)
	cancel()
	testenv.Until(t, func() bool {
		select {
		case err := <-s.done:
			_ = err // the cancel is the result
			return true
		default:
			return false
		}
	})
}
