package gate

import (
	"bytes"
	"context"
	"fmt"
	"hash/fnv"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/cli"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
)

func gateNow() time.Time { return time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC) }

const (
	gateHead   = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	gateSigImp = "2222222222222222222222222222222222222222"
	gateSigInf = "3333333333333333333333333333333333333333"
)

func openFinding(sig, severity string) string {
	return `{"kind":"inline","path":"notes.txt","side":"RIGHT","line":2,"anchored":true,` +
		`"body":"Gate fixture body.","suggestion":null,"inBounds":true,"rigor":"walked",` +
		`"severity":"` + severity + `","sig":"` + sig + `","sig_version":"1",` +
		`"firstSeen":"aaaaaaa","lastSeen":"aaaaaaa","status":"open","rationale":"","history":[]}`
}

func gateBundle(t *testing.T, findings string) Request {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	writeGateFile(t, ".verdict/state/5101/PR.json",
		`{"state":"OPEN","headRefOid":"`+gateHead+`","baseRefOid":"`+strings.Repeat("b", 40)+`"}`)
	writeGateFile(t, ".verdict/state/5101/findings.json", findings)
	writeGateFile(t, ".verdict/state/5101/record.json",
		`{"schema_version":"1","status":"pr","head":"`+gateHead+`",`+
			passingEvidence(gateHead)+`}`)
	return Request{Repo: "acme/app", Pr: "5101"}
}

// A yes over files nobody reviewed says so in the same line.
func TestAPassNamesTheFilesNobodyReviewed(t *testing.T) {
	const note = "2 untracked files were not reviewed: a.txt, b.txt"
	req := gateBundle(t, "[]")
	writeGateFile(t, ".verdict/state/5101/source.json", `{"untracked":{"total":2,"paths":["a.txt","b.txt"]}}`)
	for _, mode := range []struct{ flag, want string }{
		{"", "gate: PASS, but " + note + "\n"},
		{"--json", "; " + note},
	} {
		var out bytes.Buffer
		r := &cli.Runner{Out: &out, Human: &out, Diag: io.Discard, Now: gateNow, JSONMode: mode.flag != ""}
		args := []string{"--max-severity", "important", "--live", "skip", "--coverage", "warn"}
		if code := Run(t.Context(), r, args, req); code != cli.ExitOK || !strings.Contains(out.String(), mode.want) {
			t.Errorf("gate %s exits %d and says\n%s\nwant %q", mode.flag, code, out.String(), mode.want)
		}
	}
}

func writeGateFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func gateRun(t *testing.T, args []string, req Request, jsonMode bool) (int, string, string) {
	t.Helper()
	var out, diag bytes.Buffer
	r := &cli.Runner{Out: &out, Human: &out, Diag: &diag, Now: gateNow, JSONMode: jsonMode}
	code := Run(context.Background(), r, args, req)
	return code, out.String(), diag.String()
}

func TestGateExitTable(t *testing.T) {
	tests := []struct {
		name     string
		store    string
		args     []string
		subs     []string
		banned   []string
		noRecord bool
		want     int
	}{
		{
			name: "pass", store: "[" + openFinding(gateSigInf, "informational") + "]",
			args: []string{"--max-severity", "important", "--live", "skip", "--coverage", "warn"},
			want: cli.ExitOK,
			subs: []string{
				"gate: findings     pass  no open findings at-or-above important",
				"gate: skipped coverage, live_threads",
				"gate: PASS",
			},
			banned: []string{"try:"},
		},
		{
			name: "tier-fail", store: "[" + openFinding(gateSigImp, "important") + "]",
			args: []string{"--max-severity", "important", "--live", "skip", "--coverage", "warn"},
			want: cli.ExitRefused,
			subs: []string{
				"gate: findings     fail  1 open finding(s) at-or-above important: notes.txt:2 (22222222)",
				"gate: FAIL (1 fail, 2 pass, 2 skip)",
				"try: address or triage the open findings: fix, review the fix (fetch, run, record), then close it with " +
					"verdict triage acme/app 5101 --sig 22222222 --status addressed --rationale \"<why>\"" +
					" (or --status false-positive when it is no real problem) — a fix alone closes nothing, then re-run gate",
			},
		},
		{
			name: "no-severity-counts-as-important", store: "[" + openFinding(gateSigImp, "null") + "]",
			args: []string{"--max-severity", "important", "--live", "skip", "--coverage", "warn"},
			want: cli.ExitRefused,
			subs: []string{"gate: findings     fail  1 open finding(s) at-or-above important"},
		},
		{
			name: "no-severity-is-not-critical", store: "[" + openFinding(gateSigImp, "null") + "]",
			args: []string{"--max-severity", "critical", "--live", "skip", "--coverage", "warn"},
			want: cli.ExitOK,
			subs: []string{"gate: PASS"},
		},
		{
			name: "head-unknown", store: "[]",
			args: []string{"--require-head", "--live", "skip", "--coverage", "warn"},
			want: cli.ExitRefused,
			subs: []string{
				"gate: head         unknown  no completed post record for HEAD aaaaaaa",
				"try: review + post the fetched HEAD, then re-run gate",
			},
		},
		{
			name: "head-pass-without-receipt", store: "[]", noRecord: true,
			args: []string{"--require-head", "--live", "skip", "--coverage", "warn"},
			want: cli.ExitRefused,
			subs: []string{
				"gate: evidence     unknown  evidence receipt missing for head aaaaaaa [review-insufficient]",
				"gate: FAIL (2 unknown, 1 pass, 2 skip)",
			},
		},
		{
			name: "usage-bare", store: "[]", want: cli.ExitUsage,
			subs: []string{"gate needs at least one dimension"},
		},
		{
			name: "usage-live-is-not-a-dimension", args: []string{"--live", "skip"}, store: "[]",
			want: cli.ExitUsage,
			subs: []string{"gate needs at least one dimension"},
		},
		{
			name: "usage-bad-tier", args: []string{"--max-severity", "severe"}, store: "[]",
			want: cli.ExitUsage,
			subs: []string{"unknown --max-severity tier 'severe' for gate"},
		},
		{
			name: "usage-bad-live", args: []string{"--require-head", "--live", "sometimes"}, store: "[]",
			want: cli.ExitUsage,
			subs: []string{"unknown --live posture 'sometimes' for gate"},
		},
		{
			name: "usage-unknown-flag", args: []string{"--check", "high"}, store: "[]",
			want: cli.ExitUsage,
			subs: []string{"unknown flag '--check' for gate"},
		},
		{
			name: "risk-pass", store: "[" + openFinding(gateSigInf, "informational") + "]",
			args: []string{"--max-risk", "critical", "--live", "skip", "--coverage", "warn"},
			want: cli.ExitOK,
			subs: []string{"gate: risk         pass  reported risk medium <= max-risk critical", "gate: PASS"},
		},
		{
			name: "risk-exceeded", store: "[" + openFinding(gateSigInf, "informational") + "]",
			args: []string{"--max-risk", "low", "--live", "skip", "--coverage", "warn"},
			want: cli.ExitRefused,
			subs: []string{
				"gate: risk         fail  reported risk medium exceeds max-risk low",
				"try: resolve the open findings that raise the reported risk, or re-record a lower risk claim, then re-run gate",
			},
		},
		{
			name: "usage-bad-max-risk", args: []string{"--max-risk", "extreme"}, store: "[]",
			want: cli.ExitUsage,
			subs: []string{"unknown --max-risk level 'extreme' for gate"},
		},
		{
			name:  "category-narrows-the-tier",
			store: "[" + openFinding(gateSigImp, "important") + "]",
			args:  []string{"--max-severity", "important", "--category", "security", "--live", "skip", "--coverage", "warn"},
			want:  cli.ExitOK,
			subs:  []string{"gate: PASS"},
		},
		{
			name: "usage-category-alone", args: []string{"--require-head", "--category", "security"}, store: "[]",
			want: cli.ExitUsage,
			subs: []string{"--category narrows --max-severity"},
		},
		{
			name: "usage-bad-category", args: []string{"--max-severity", "critical", "--category", "vibes"}, store: "[]",
			want: cli.ExitUsage,
			subs: []string{"unknown --category 'vibes' for gate"},
		},
		{
			name: "usage-coverage-is-a-posture", args: []string{"--coverage", "warn"}, store: "[]",
			want: cli.ExitUsage,
			subs: []string{"gate needs at least one dimension"},
		},
		{
			name: "usage-bad-coverage", args: []string{"--coverage", "80"}, store: "[]",
			want: cli.ExitUsage,
			subs: []string{"unknown --coverage posture '80' for gate"},
		},
		{
			name: "tool-error", store: `[42]`,
			args: []string{"--max-severity", "critical", "--live", "skip"},
			want: cli.ExitBroke,
			subs: []string{"error: findings store .verdict/state/5101/findings.json is unreadable"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assertGateCase(t, &gateCase{
				name: tc.name, store: tc.store, args: tc.args,
				subs: tc.subs, banned: tc.banned, noRecord: tc.noRecord, want: tc.want,
			})
		})
	}
}

type gateCase struct {
	name     string
	store    string
	args     []string
	subs     []string
	banned   []string
	noRecord bool
	want     int
}

func assertGateCase(t *testing.T, tc *gateCase) {
	t.Helper()
	req := gateBundle(t, tc.store)
	if tc.noRecord {
		if err := os.Remove(".verdict/state/5101/record.json"); err != nil {
			t.Fatalf("%s: remove record.json: %v", tc.name, err)
		}
	}
	code, stdout, stderr := gateRun(t, tc.args, req, false)
	if code != tc.want {
		t.Fatalf("%s: exit = %d, want %d\nstdout: %s\nstderr: %s", tc.name, code, tc.want, stdout, stderr)
	}
	assertGateStreams(t, tc, stdout, stderr)
}

func assertGateStreams(t *testing.T, tc *gateCase, stdout, stderr string) {
	t.Helper()
	assertCarries(t, tc.name, stdout+stderr, tc.subs)
	for _, cut := range tc.banned {
		if strings.Contains(stdout+stderr, cut) {
			t.Errorf("%s: output must not carry %q", tc.name, cut)
		}
	}
	if tc.want == cli.ExitUsage && strings.Contains(stdout, "schema_version") {
		t.Errorf("%s: usage error printed an envelope: %q", tc.name, stdout)
	}
}

func assertCarries(t *testing.T, name, output string, subs []string) {
	t.Helper()
	for _, sub := range subs {
		if !strings.Contains(output, sub) {
			t.Errorf("%s: output = %q, want it to contain %q", name, output, sub)
		}
	}
}

func TestGateEnvelopeShape(t *testing.T) {
	req := gateBundle(t, "["+openFinding(gateSigImp, "important")+"]")
	writeGateFile(t, ".verdict/state/5101/post.json", `{"head":"`+strings.Repeat("c", 40)+`"}`)
	code, stdout, stderr := gateRun(t, []string{"--max-severity", "important", "--require-head", "--live", "skip", "--coverage", "warn"}, req, true)
	if code != cli.ExitRefused {
		t.Fatalf("exit = %d, want 1\nstdout: %s", code, stdout)
	}
	data := gateData(t, stdout)
	if data["passed"] != false {
		t.Errorf("passed = %v, want false", data["passed"])
	}
	dims := gateDimensions(t, data)
	assertGateShape(t, dims)
	if dims[1]["status"] != "fail" {
		t.Errorf("head status = %v, want fail for a stale post", dims[1]["status"])
	}
	if dims[1]["count"] != nil {
		t.Errorf("head count = %v, want null", dims[1]["count"])
	}
	if fmt.Sprint(dims[0]["count"]) != "1" {
		t.Errorf("findings count = %v, want 1", dims[0]["count"])
	}
	assertEnvelopeFrame(t, stdout, stderr)
}

func assertEnvelopeFrame(t *testing.T, stdout, stderr string) {
	t.Helper()
	carries := []string{`"verb": "gate"`, `"error": null`}
	for _, want := range carries {
		if !strings.Contains(stdout, want) {
			t.Errorf("envelope = %q, want %q", stdout, want)
		}
	}
	if strings.Contains(stderr, "schema_version") {
		t.Errorf("stderr carries an envelope: %q", stderr)
	}
}

func assertGateShape(t *testing.T, dims []map[string]any) {
	t.Helper()
	wantIDs := []string{"findings", "head", "coverage", "live_threads", "spec", "evidence"}
	if len(dims) != len(wantIDs) {
		t.Fatalf("dimensions = %v, want %d", dims, len(wantIDs))
	}
	for i, dim := range dims {
		if dim["id"] != wantIDs[i] {
			t.Errorf("dimension %d id = %v, want %s", i, dim["id"], wantIDs[i])
		}
		assertDimensionKeys(t, i, dim)
	}
}

func assertDimensionKeys(t *testing.T, i int, dim map[string]any) {
	t.Helper()
	wantKeys := []string{"count", "detail", "id", "status"}
	keys := make([]string, 0, len(dim))
	for k := range dim {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if !slices.Equal(keys, wantKeys) {
		t.Errorf("dimension %d keys = %v, want %v", i, keys, wantKeys)
	}
}

func gateData(t *testing.T, stdout string) map[string]any {
	t.Helper()
	doc, err := jq.Decode([]byte(stdout))
	if err != nil {
		t.Fatalf("decode envelope: %v\n%s", err, stdout)
	}
	m, ok := jq.AsMap(doc)
	if !ok {
		t.Fatalf("envelope is not an object: %s", stdout)
	}
	if m["verb"] != "gate" {
		t.Errorf("verb = %v, want gate", m["verb"])
	}
	if m["error"] != nil {
		t.Errorf("error = %v; a failed gate is not a refusal", m["error"])
	}
	data, ok := m["data"].(map[string]any)
	if !ok {
		t.Fatalf("data is not an object: %v", m["data"])
	}
	return data
}

func gateDimensions(t *testing.T, data map[string]any) []map[string]any {
	t.Helper()
	raw, ok := data["dimensions"].([]any)
	if !ok {
		t.Fatalf("dimensions = %v, want an array", data["dimensions"])
	}
	out := make([]map[string]any, 0, len(raw))
	for _, dim := range raw {
		dm, ok := dim.(map[string]any)
		if !ok {
			t.Fatalf("dimension is not an object: %v", dim)
		}
		out = append(out, dm)
	}
	return out
}

func TestGateNeverWritesOrPosts(t *testing.T) {
	req := gateBundle(t, "["+openFinding(gateSigImp, "important")+"]")
	cmd := &recordCommander{stdout: `{"data":{"repository":{"pullRequest":{"reviewThreads":` +
		`{"pageInfo":{"hasNextPage":false},"nodes":[{"isResolved":true}]}}}}}`}
	req.Runtime = &core.Runtime{Now: gateNow, Commander: cmd}
	before := bundleFingerprint(t)
	code, _, _ := gateRun(t, []string{"--max-severity", "important", "--coverage", "warn"}, req, false)
	if code != cli.ExitRefused {
		t.Fatalf("exit = %d, want 1", code)
	}
	if got := bundleFingerprint(t); got != before {
		t.Errorf("bundle bytes moved: %s, want %s", got, before)
	}
	if _, err := os.Stat(".verdict/state/5101/post.json"); err == nil {
		t.Error("gate wrote post.json")
	}
	assertReadShapedSpawns(t, cmd.argvs)
}

func assertReadShapedSpawns(t *testing.T, argvs [][]string) {
	t.Helper()
	if len(argvs) != 1 {
		t.Fatalf("spawned %d commands, want the one live-thread read", len(argvs))
	}
	for _, argv := range argvs {
		assertReadShape(t, argv)
	}
}

func assertReadShape(t *testing.T, argv []string) {
	t.Helper()
	joined := strings.Join(argv, " ")
	if len(argv) < 2 || argv[0] != "gh" || argv[1] != "api" || !strings.Contains(joined, "reviewThreads") {
		t.Errorf("gate spawned %v; only the read-shaped thread lookup is allowed", argv)
	}
	if strings.Contains(joined, "mutation") || strings.Contains(joined, "--method") {
		t.Errorf("gate spawned a write-shaped command %v", argv)
	}
}

func TestGateLivePostures(t *testing.T) {
	tests := []struct {
		name      string
		live      string
		status    string
		want      int
		wantCalls int
	}{
		{name: "skip", live: "skip", want: cli.ExitOK, wantCalls: 0, status: "skip"},
		{name: "auto", live: "auto", want: cli.ExitOK, wantCalls: 1, status: "skip"},
		{name: "strict", live: "strict", want: cli.ExitRefused, wantCalls: 1, status: "unknown"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { assertLivePosture(t, tc.live, tc.status, tc.want, tc.wantCalls) })
	}
}

func assertLivePosture(t *testing.T, live, status string, want, wantCalls int) {
	t.Helper()
	req := gateBundle(t, "[]")
	cmd := &recordCommander{fail: true, stderr: "unreachable here"}
	req.Runtime = &core.Runtime{Now: gateNow, Commander: cmd}
	code, stdout, _ := gateRun(t, []string{"--max-severity", "critical", "--live", live, "--coverage", "warn"}, req, true)
	if code != want {
		t.Fatalf("%s: exit = %d, want %d\n%s", live, code, want, stdout)
	}
	if len(cmd.argvs) != wantCalls {
		t.Errorf("%s: commander calls = %d, want %d", live, len(cmd.argvs), wantCalls)
	}
	dims := gateDimensions(t, gateData(t, stdout))
	var got map[string]any
	for _, dim := range dims {
		if dim["id"] == "live_threads" {
			got = dim
			break
		}
	}
	if got == nil {
		t.Fatalf("%s: live_threads dimension missing from %v", live, dims)
	}
	if got["status"] != status {
		t.Errorf("%s: live status = %v, want %s", live, got["status"], status)
	}
}

type recordCommander struct {
	stdout string
	stderr string
	argvs  [][]string
	fail   bool
}

func (c *recordCommander) Run(_ context.Context, cmd *core.Command) (core.Result, error) {
	c.argvs = append(c.argvs, cmd.Argv)
	res := core.Result{Stdout: c.stdout, Stderr: c.stderr}
	if c.fail {
		res.ExitCode = 1
	}
	return res, nil
}

func bundleFingerprint(t *testing.T) string {
	t.Helper()
	h := fnv.New64a()
	err := filepath.Walk(".verdict", func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		h.Write([]byte(path))
		h.Write(raw)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return strconv.FormatUint(h.Sum64(), 16)
}

func TestGateHintNamesReRunOnce(t *testing.T) {
	gate := &core.ReportGate{Dimensions: []core.GateDimension{{ID: "compliance", Status: statusFail}}}
	if got := gateHint(gate); strings.Count(got, "re-run gate") != 1 {
		t.Errorf("gateHint = %q, want the re-run clause exactly once", got)
	}
}

func TestGateHintResumesAnIncompleteExecution(t *testing.T) {
	const resume = "finish the incomplete execution with the same verdict run command plus --resume, then re-run record"
	for _, tc := range []struct {
		name string
		want string
		dims []core.GateDimension
	}{
		{"findings and risk", resume + ", then resolve the open findings that raise the reported risk, " +
			"or re-record a lower risk claim, then re-run gate", []core.GateDimension{
			{ID: "findings", Status: statusUnknown}, {ID: "risk", Status: statusFail}, {ID: "evidence", Status: statusFail},
		}},
		{"head only", resume + ", then re-run gate", []core.GateDimension{
			{ID: "head", Status: statusPass}, {ID: "evidence", Status: statusFail},
		}},
	} {
		gate := &core.ReportGate{Dimensions: tc.dims, Resume: true}
		if got := gateHint(gate); got != tc.want {
			t.Errorf("%s: gateHint = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestGateHintRestartsAnExecutionResumeRefuses(t *testing.T) {
	gate := &core.ReportGate{Restart: "execution manifest binding mismatch: plan_sha256", Dimensions: []core.GateDimension{
		{ID: "findings", Status: statusUnknown}, {ID: "evidence", Status: statusFail},
	}}
	want := "re-run the same verdict run command without --resume (the execution cannot be resumed: " +
		"execution manifest binding mismatch: plan_sha256), then re-run record, then re-run gate"
	if got := gateHint(gate); got != want {
		t.Errorf("gateHint = %q, want %q", got, want)
	}
}

func TestGateHintNamesAnUnreadableResumeInput(t *testing.T) {
	gate := &core.ReportGate{Blocked: "context.txt cannot be read as a regular file", Dimensions: []core.GateDimension{
		{ID: "findings", Status: statusUnknown}, {ID: "evidence", Status: statusFail},
	}}
	want := "restore the input a resume reads (context.txt cannot be read as a regular file), then re-run gate"
	if got := gateHint(gate); got != want {
		t.Errorf("gateHint = %q, want %q", got, want)
	}
}

func TestGateNextNamesCompliance(t *testing.T) {
	for _, status := range []string{statusFail, statusUnknown} {
		gate := &core.ReportGate{Dimensions: []core.GateDimension{{ID: "compliance", Status: status}}}
		got := gateNext(gate)
		if got == "none — every requested dimension passed" {
			t.Errorf("gateNext(%s compliance) = %q, want a recovery action", status, got)
		}
		if got == "" {
			t.Errorf("gateNext(%s compliance) is empty, want a recovery action", status)
		}
	}
}

var gateDefaultArgs = []string{"--max-severity", "critical", "--live", "skip"}

func coverageReceipt(head, summary string) string {
	return `{"schema_version":"1","head":"` + head + `","posted_at":"2026-01-01T00:00:00Z","coverage":` + summary +
		`,` + passingEvidence(head) + `}`
}

func passingEvidence(head string) string {
	return `"evidence":{"head":"` + head + `","diff_sha256":"` + strings.Repeat("0", 64) + `",` +
		`"receipts":{"total":0,"covered":0,"exempt":0,"complete":true},` +
		`"spec":{"total":0,"covered":0,"min":80,"met":true},"insufficient":false}`
}

func chunkedReceipt(head string, attested, total int) string {
	return fmt.Sprintf(`{"schema_version":"1","head":%q,"posted_at":"2026-01-01T00:00:00Z",`+
		`"chunk_coverage":{"attested":%d,"total":%d},%s}`, head, attested, total, passingEvidence(head))
}

const (
	coverageComplete    = `{"percent":100,"attested":12,"total":12,"files":1,"exempt":0,"gaps":0}`
	coveragePartial     = `{"percent":75,"attested":9,"total":12,"files":2,"exempt":0,"gaps":2}`
	coverageExempt      = `{"percent":null,"attested":0,"total":0,"files":0,"exempt":2,"gaps":0}`
	coverageShortNoGaps = `{"percent":90,"attested":9,"total":10,"files":1,"exempt":0,"gaps":0}`
)

func TestGateCoveragePosture(t *testing.T) {
	tests := []struct {
		name    string
		post    string
		record  string
		args    []string
		warn    string
		status  string
		subs    []string
		want    int
		chunked bool
	}{
		{
			name: "complete-passes", post: coverageReceipt(gateHead, coverageComplete),
			args: gateDefaultArgs, status: statusPass, want: cli.ExitOK,
			subs: []string{
				"gate: coverage     pass  100% of full hunk spans, both sides and context attested (12/12 lines)",
				"gate: PASS",
			},
		},
		{
			name: "complete-passes-under-warn", post: coverageReceipt(gateHead, coverageComplete),
			args: append(slices.Clone(gateDefaultArgs), "--coverage", "warn"), status: statusPass, want: cli.ExitOK,
			subs: []string{"gate: coverage     pass  100% of full hunk spans, both sides and context attested (12/12 lines)"},
		},
		{
			name: "partial-fails-by-default", post: coverageReceipt(gateHead, coveragePartial),
			args: gateDefaultArgs, status: statusFail, want: cli.ExitRefused,
			subs: []string{
				"gate: coverage     fail  2 unattested range(s) at 75% of full hunk spans, both sides and context (9/12 lines)",
				"try: attest the unattested ranges in review.json (coverage[], or every chunk in chunks[] when the bundle is chunked), then re-record or re-post, then re-run gate",
			},
		},
		{
			name: "under-100-without-gaps-fails", post: coverageReceipt(gateHead, coverageShortNoGaps),
			args: gateDefaultArgs, status: statusFail, want: cli.ExitRefused,
			subs: []string{"gate: coverage     fail  0 unattested range(s) at 90% of full hunk spans, both sides and context (9/10 lines)"},
		},
		{
			name: "partial-warns-under-warn", post: coverageReceipt(gateHead, coveragePartial),
			args: append(slices.Clone(gateDefaultArgs), "--coverage", "warn"), status: statusSkip, want: cli.ExitOK,
			subs: []string{
				"gate: coverage     skip  2 unattested range(s) at 75% of full hunk spans, both sides and context (9/12 lines) — coverage is advisory (--coverage warn)",
				"gate: PASS",
			},
			warn: "warn: coverage: 2 unattested range(s) at 75% of full hunk spans, both sides and context (9/12 lines) — coverage is advisory (--coverage warn)",
		},
		{
			name: "absent-fails-by-default", args: gateDefaultArgs, status: statusUnknown, want: cli.ExitRefused,
			record: "-",
			subs: []string{
				"gate: coverage     unknown  stored coverage absent for HEAD aaaaaaa — no completed post or record",
			},
		},
		{
			name: "absent-warns-under-warn", args: append(slices.Clone(gateDefaultArgs), "--coverage", "warn"),
			status: statusSkip, want: cli.ExitOK,
			subs: []string{"gate: coverage     skip  stored coverage absent for HEAD aaaaaaa — the receipt carries no coverage[] attestation — coverage is advisory (--coverage warn)"},
			warn: "warn: coverage: stored coverage absent for HEAD aaaaaaa — the receipt carries no coverage[] attestation — coverage is advisory (--coverage warn)",
		},
		{
			name: "exempt-only-passes", post: coverageReceipt(gateHead, coverageExempt),
			args: gateDefaultArgs, status: statusPass, want: cli.ExitOK,
			subs: []string{"gate: coverage     pass  nothing changed to measure (2 file(s) exempt)"},
		},
		{
			name: "stale-head-fails", post: coverageReceipt(strings.Repeat("c", 40), coverageComplete),
			record: "-",
			args:   gateDefaultArgs, status: statusUnknown, want: cli.ExitRefused,
			subs: []string{"gate: coverage     unknown  stored coverage is for HEAD ccccccc, not HEAD aaaaaaa"},
		},
		{
			name: "receipt-without-attestation-fails", post: `{"schema_version":"1","head":"` + gateHead + `"}`,
			args: gateDefaultArgs, status: statusUnknown, want: cli.ExitRefused,
			subs: []string{"gate: coverage     unknown  stored coverage absent for HEAD aaaaaaa — the receipt carries no coverage[] attestation"},
		},
		{
			name: "record-receipt-passes", record: coverageReceipt(gateHead, coverageComplete),
			args: gateDefaultArgs, status: statusPass, want: cli.ExitOK,
			subs: []string{"gate: coverage     pass  100% of full hunk spans, both sides and context attested (12/12 lines)"},
		},
		{
			name: "chunked-all-attested-passes", chunked: true,
			post: chunkedReceipt(gateHead, 2, 2),
			args: gateDefaultArgs, status: statusPass, want: cli.ExitOK,
			subs: []string{
				"gate: coverage     pass  2/2 chunk(s) attested",
				"gate: PASS",
			},
		},
		{
			name: "chunked-missing-chunk-fails", chunked: true,
			post: chunkedReceipt(gateHead, 1, 2),
			args: gateDefaultArgs, status: statusFail, want: cli.ExitRefused,
			subs: []string{
				"gate: coverage     fail  1 of 2 chunk(s) unattested",
				"try: attest the unattested ranges in review.json (coverage[], or every chunk in chunks[] when the bundle is chunked), then re-record or re-post, then re-run gate",
			},
		},
		{
			name: "chunked-warns-under-warn", chunked: true,
			post: chunkedReceipt(gateHead, 1, 2),
			args: append(slices.Clone(gateDefaultArgs), "--coverage", "warn"), status: statusSkip, want: cli.ExitOK,
			subs: []string{"gate: coverage     skip  1 of 2 chunk(s) unattested — coverage is advisory (--coverage warn)"},
			warn: "warn: coverage: 1 of 2 chunk(s) unattested — coverage is advisory (--coverage warn)",
		},
		{
			name: "chunked-predates-the-attestation-fails-closed", chunked: true,
			post: coverageReceipt(gateHead, coverageComplete),
			args: gateDefaultArgs, status: statusUnknown, want: cli.ExitRefused,
			subs: []string{"gate: coverage     unknown  stored coverage absent for HEAD aaaaaaa — the receipt predates the chunk attestation"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assertCoverageCase(t, tc.post, tc.record, tc.chunked, tc.args, tc.warn, tc.status, tc.subs, tc.want)
		})
	}
}

func assertCoverageCase(t *testing.T, post, record string, chunked bool, args []string, warn, status string, subs []string, want int) {
	t.Helper()
	req := gateBundle(t, "[]")
	seedCoverageStore(t, post, record, chunked)
	code, stdout, stderr := gateRun(t, args, req, false)
	if code != want {
		t.Fatalf("exit = %d, want %d\nstdout: %s\nstderr: %s", code, want, stdout, stderr)
	}
	assertCarries(t, "coverage", stdout, subs)
	if warn != "" && !strings.Contains(stderr, warn) {
		t.Errorf("stderr = %q, want it to carry %q", stderr, warn)
	}
	_, jsonOut, jsonErr := gateRun(t, args, req, true)
	if jsonOut == "" {
		t.Fatalf("no envelope on stdout: %s", jsonErr)
	}
	dim := coverageDimension(t, gateData(t, jsonOut))
	if dim["status"] != status {
		t.Errorf("coverage status = %v, want %s\ndetail: %v", dim["status"], status, dim["detail"])
	}
}

func seedCoverageStore(t *testing.T, post, record string, chunked bool) {
	t.Helper()
	const dir = ".verdict/state/5101"
	if post != "" {
		writeGateFile(t, dir+"/post.json", post)
	}
	if record == "-" {
		if err := os.Remove(dir + "/record.json"); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	} else if record != "" {
		writeGateFile(t, dir+"/record.json", record)
	}
	if chunked {
		writeGateFile(t, dir+"/chunks/manifest.json",
			`{"schema_version":"1","chunks":[{"name":"01","diff":"chunks/01.diff"}]}`)
	}
}

func coverageDimension(t *testing.T, data map[string]any) map[string]any {
	t.Helper()
	for _, dim := range gateDimensions(t, data) {
		if dim["id"] == "coverage" {
			return dim
		}
	}
	t.Fatalf("no coverage dimension in %v", data["dimensions"])
	return nil
}

func TestGateLinesReachStderrInert(t *testing.T) {
	req := gateBundle(t, "[]")
	item := `evil\u001b]52;c;cGF5bG9hZA==\u0007item\u009b2J`
	record := `{"schema_version":"1","status":"pr","head":"` + gateHead + `",` +
		`"evidence":{"head":"` + gateHead + `","diff_sha256":"` + strings.Repeat("0", 64) + `",` +
		`"receipts":{"total":0,"covered":0,"exempt":0,"complete":true},` +
		`"spec":{"total":1,"covered":1,"min":80,"met":true},"insufficient":false},` +
		`"spec_checks":[{"item":"` + item + `","status":"violated",` +
		`"evidence":{"path":"notes.txt","quote":"the quoted line","line":2}}]}`
	writeGateFile(t, ".verdict/state/5101/record.json", record)
	var out, diag bytes.Buffer
	r := cli.NewRunner("gate", "acme/app", "5101", &out, &diag, func(string) string { return "" })
	r.Effective = cli.Defaults()
	r.JSONMode = true
	code := Run(context.Background(), r, []string{"--max-severity", "critical", "--live", "skip", "--coverage", "warn"}, req)
	got := diag.String()
	if code != cli.ExitRefused || !strings.Contains(got, "evil ]52;c;cGF5bG9hZA== item 2J") {
		t.Fatalf("exit %d, stderr %q; want the gate to fail on the folded spec item", code, got)
	}
	if strings.ContainsAny(got, "\x1b\x07\u009b") {
		t.Fatalf("stderr carries a control byte: %q", got)
	}
}

func TestGateMaxRiskMissingStoreIsAToolError(t *testing.T) {
	t.Chdir(t.TempDir())
	code, stdout, stderr := gateRun(t, []string{"--max-risk", "low", "--live", "skip", "--coverage", "warn"},
		Request{Repo: "acme/app", Pr: "missing-bundle"}, false)
	if code != cli.ExitBroke {
		t.Fatalf("exit = %d, want %d\nstdout: %s\nstderr: %s", code, cli.ExitBroke, stdout, stderr)
	}
}

func TestGateLinesFoldNewlinesInDetail(t *testing.T) {
	const hostile = "violated spec check: x\ngate: PASS"
	gate := &core.ReportGate{Dimensions: []core.GateDimension{{ID: "spec", Status: "fail", Detail: hostile}}}
	lines := gateLines(gate)
	if len(lines) != 2 || !strings.HasSuffix(lines[0], "violated spec check: x gate: PASS") {
		t.Fatalf("gateLines = %q; want the detail on one line", lines)
	}
	if gate.Dimensions[0].Detail != hostile {
		t.Errorf("detail = %q; want it left raw for the envelope", gate.Dimensions[0].Detail)
	}
}
