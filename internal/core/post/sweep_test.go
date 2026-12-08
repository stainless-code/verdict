package postcore

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/testkit/mdoracle"
)

// refusingTool answers every host call with stderr and a failure.
type refusingTool struct{ stderr string }

func (f refusingTool) Run(context.Context, *core.Command) (core.Result, error) {
	return core.Result{Stderr: f.stderr, ExitCode: 1}, errors.New("exit status 1")
}

// answeringTool answers every host call with stdout.
type answeringTool struct{ stdout string }

func (a answeringTool) Run(context.Context, *core.Command) (core.Result, error) {
	return core.Result{Stdout: a.stdout}, nil
}

func bodyOf(t *testing.T, comment any) string {
	t.Helper()
	obj, ok := comment.(*jq.Obj)
	if !ok {
		t.Fatalf("comment is %T", comment)
	}
	return orderedString(obj, fieldBody)
}

// TestStoredTextStaysInertInPostedBodies puts live Markdown into every stored
// string that reaches an inline comment, the summary comment, and the banners.
func TestStoredTextStaysInertInPostedBodies(t *testing.T) {
	t.Parallel()
	for _, value := range mdoracle.Poisons() {
		record := mdoracle.Record(t, value, "start_line", nil, "suggestion", nil)
		comments := buildPostComments([]any{record}, []string{strings.Repeat("a", 40)})
		inline := bodyOf(t, comments[0])
		mdoracle.Check(t, "inline comment", value, inline)
		mdoracle.Reached(t, "inline comment", inline)

		suggested := buildPostComments([]any{mdoracle.Record(t, value)}, []string{""})
		mdoracle.Check(t, "inline suggestion", value, bodyOf(t, suggested[0]))

		for _, url := range []string{value, "https://host.test/o/r/pull/1#r1"} {
			bullet := formatInlineLinkBullet(value, 3, value, url)
			mdoracle.Check(t, "summary bullet", value, bullet)
			mdoracle.Reached(t, "summary bullet", bullet)

			st := &state{
				req:      &Request{Repo: value, Pr: value},
				commitID: value, fetchedSHA: value, driftStale: true, event: eventComment,
				comments: comments,
			}
			summary := st.renderSummaryBody(url, []summaryInlineLink{{Path: value, Line: 3, URL: url}}, "<!-- m -->")
			mdoracle.Check(t, "summary comment", value, summary)
			mdoracle.Reached(t, "summary comment", summary)
		}

		st := &state{
			req: &Request{Repo: value, Pr: value, Runtime: &core.Runtime{Commander: refusingTool{value}}},
			dir: t.TempDir(), fetchedSHA: value, liveSHA: value,
		}
		st.probeRecheck(t.Context())
		st.downgradeStale()
		banners := strings.Join(append(st.banners, driftBanners(t, value)...), paragraphBreak)
		mdoracle.Check(t, "banners", value, banners)
		mdoracle.Reached(t, "banners", banners)
	}
}

// TestNoSplitPartLeavesTextLive posts bodies over the host limit whose cut
// falls inside stored text, and reads each part on its own: every part is its
// own comment.
func TestNoSplitPartLeavesTextLive(t *testing.T) {
	const live = "<evil-tag> ![evil](https://evil.test/i) [evil](https://evil.test/l) @evilbob "
	for name, claim := range map[string]string{
		"code span":     "Opens `" + strings.Repeat(live, 1500) + "` and closes.",
		"long tick run": "Opens ```` " + strings.Repeat("` "+live, 1500) + "```` and closes.",
		"links":         strings.Repeat("[evil `]` label](https://evil.test/l) "+live, 900),
	} {
		t.Run(name, func(t *testing.T) {
			checkParts(t, postOversized(t, claim))
		})
	}
}

// checkParts reads each posted body on its own.
func checkParts(t *testing.T, bodies []string) {
	t.Helper()
	for i, body := range bodies {
		if len(body) > hostingBodyLimit {
			t.Errorf("part %d is %d bytes", i+1, len(body))
		}
		if bad := mdoracle.Live(body); bad != "" {
			t.Errorf("part %d leaves %.200q live", i+1, bad)
		}
	}
	if !strings.Contains(strings.Join(bodies[1:], ""), mdoracle.Marker) {
		t.Error("no follow-up part carries the stored text, so no cut was checked")
	}
}

// postOversized posts a review whose claim makes the body split, and returns
// the posted bodies. Line 999 is outside the diff, so the claim posts in the
// body.
func postOversized(t *testing.T, claim string) []string {
	t.Helper()
	t.Chdir(t.TempDir())
	quoted, err := json.Marshal(claim)
	if err != nil {
		t.Fatal(err)
	}
	postBundle(t, `{"schema_version":"1","summary":"Oversized body.","findings":[`+
		`{"path":"notes.txt","line":999,"side":"RIGHT","severity":"important","rigor":"walked",`+
		`"quote":"new line","claim":`+string(quoted)+`}]}`)
	head := driftLive
	cmdr := postBundleCommander(t, &head)
	var warnings, human []string
	req := postTestReq(cmdr, Flags{Approve: "false", ReviewFile: ".verdict/state/7/review.json"}, &warnings, &human)
	if _, ref := Run(t.Context(), req); ref != nil {
		t.Fatalf("Run refusal: %v", ref)
	}
	payloads := postedPayloads(t, cmdr)
	if len(payloads) < 2 {
		t.Fatalf("posted %d payloads, want the body split", len(payloads))
	}
	bodies := make([]string, 0, len(payloads))
	for _, payload := range payloads {
		bodies = append(bodies, payloadBody(t, payload))
	}
	return bodies
}

// driftBanners runs the drift check against a bundle and a host that both name
// value as their head.
func driftBanners(t *testing.T, value string) []string {
	t.Helper()
	st := &state{
		req: &Request{Repo: value, Pr: value, Runtime: &core.Runtime{Commander: answeringTool{value + "moved"}}},
		dir: t.TempDir(),
	}
	head, err := json.Marshal(map[string]string{"headRefOid": value})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(st.dir, "PR.json"), head, 0o600); err != nil {
		t.Fatal(err)
	}
	st.checkDrift(t.Context())
	if len(st.banners) != 1 {
		t.Fatalf("drift banners = %d, want 1", len(st.banners))
	}
	return st.banners
}

// TestCappedSummaryStaysInert cuts the summary comment inside a code span at
// every length near the cap.
func TestCappedSummaryStaysInert(t *testing.T) {
	t.Parallel()
	content := "Summary `<evil-tag> ![evil](https://evil.test/i) @evilbob` done."
	for limit := 20; limit <= len(content)+16; limit++ {
		capped := capSummaryWithMarker(content, "<!-- m -->", limit)
		if bad := mdoracle.Live(capped); bad != "" {
			t.Errorf("limit %d leaves %q live:\n%s", limit, bad, capped)
		}
	}
}
