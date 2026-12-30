package reportcore_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/controls"
	"github.com/stainless-code/verdict/internal/core"
	panelcore "github.com/stainless-code/verdict/internal/core/panel"
	"github.com/stainless-code/verdict/internal/core/repair"
	reportcore "github.com/stainless-code/verdict/internal/core/report"
	"github.com/stainless-code/verdict/internal/provenance"
	"github.com/stainless-code/verdict/internal/readcommon"
)

const (
	crossSig    = "1fd35ceaaa1fc0a98e1486617b35249c646ee577"
	crossBase   = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	crossStore  = ".verdict/state/5101"
	crossDiff   = "diff --git a/notes.txt b/notes.txt\n--- a/notes.txt\n+++ b/notes.txt\n@@ -1 +1 @@\n-return safeValue\n+return unsafeValue\n"
	crossReview = `{"schema_version":"2","execution":{"id":"execution-A","finders":2},"findings":[` +
		`{"path":"notes.txt","line":1,"side":"RIGHT","severity":"important",` +
		`"claim":"Unhandled await error path here.","quote":"return unsafeValue","confidence":"high"}]}`
	crossLine = "a finding within the requested tier lacks a confirmed cross check"
)

func crossRequest() *reportcore.Request {
	read := core.ReadRequest{Runtime: fixedRuntime(), Repo: "acme/app", Pr: "5101"}
	return &reportcore.Request{ReadRequest: read, Flags: reportcore.Flags{Check: "important", Live: "skip"}}
}

func digestOf(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func crossEntryJSON(severity, cross string) string {
	return `{"kind":"inline","path":"notes.txt","side":"RIGHT","line":1,` +
		`"anchored":true,"body":"Usable body.","suggestion":null,` +
		`"inBounds":true,"rigor":"walked","severity":"` + severity + `",` +
		`"sig":"` + crossSig + `","sig_version":"1",` +
		`"firstSeen":"aaaaaaa","lastSeen":"aaaaaaa","status":"open",` +
		`"rationale":"","history":[],"verification":{"quote":"verified"` + cross + `}}`
}

func crossBundleBase(t *testing.T, entry string) {
	t.Helper()
	t.Chdir(t.TempDir())
	writeFile(t, crossStore+"/PR.json",
		`{"state":"OPEN","headRefOid":"`+storeHeadSHA+`","baseRefOid":"`+crossBase+`"}`)
	writeFile(t, crossStore+"/findings.json", "["+entry+"]")
	writeRecordWithEvidence(t, &core.EvidenceReceipt{
		Head:       storeHeadSHA,
		DiffSHA256: digestOf(crossDiff),
		Receipts:   core.EvidenceReceipts{Complete: true},
		Spec:       core.EvidenceSpec{Min: 80, Met: true},
	})
}

func writeCrossCapture(t *testing.T, rs *config.RunState) {
	t.Helper()
	rs.BaseSHA, rs.Trusted = crossBase, true
	if err := config.WriteRunState(crossStore, rs); err != nil {
		t.Fatalf("WriteRunState: %v", err)
	}
	if _, ref := controls.Resolve(t.Context(), nil, &controls.Request{
		BundleDir: crossStore, Root: ".", BaseSHA: rs.BaseSHA, AllowHead: true,
	}); ref != nil {
		t.Fatalf("controls.Resolve: %v", ref)
	}
}

func crossBundle(t *testing.T, entry string) {
	t.Helper()
	crossBundleBase(t, entry)
	writeFile(t, crossStore+"/full.diff", crossDiff)
	writeFile(t, crossStore+"/review.json", crossReview)
	plan := `{"checks":[{"sig":"` + crossSig + `","origin":"finder-1","checker":"finder-2"}]}`
	writeFile(t, crossStore+"/verification/plan.json", plan)
	bindings := `"head_sha":"` + storeHeadSHA + `","diff_sha256":"` + digestOf(crossDiff) + `",` +
		`"review_sha256":"` + digestOf(crossReview) + `","plan_sha256":"` + digestOf(plan) + `"`
	writeFile(t, crossStore+"/launcher.json",
		`{"schema_version":"2","execution_id":"execution-A","status":"complete",`+bindings+`}`)
	writeFile(t, crossStore+"/verification/verdicts.json",
		`{"schema_version":"2","execution_id":"execution-A",`+bindings+`,`+
			`"results":[{"sig":"`+crossSig+`","checker":"finder-2","verdict":"confirmed",`+
			`"evidence":"The selected branch changes the return value.",`+
			`"quote":{"path":"notes.txt","side":"RIGHT","line":1,"text":"return unsafeValue"}}]}`)
	writeCrossCapture(t, &config.RunState{
		Execution: &core.ExecutionReference{ID: "execution-A", Finders: 2},
		Finders:   2,
	})
}

func incompleteBundle(t *testing.T, entry string) {
	t.Helper()
	crossBundleBase(t, entry)
	writeFile(t, crossStore+"/full.diff", crossDiff)
	writeFile(t, crossStore+"/review.json", crossReview)
	plan := `{"checks":[{"sig":"` + crossSig + `","origin":"finder-1","checker":"finder-2"}]}`
	writeFile(t, crossStore+"/verification/plan.json", plan)
	bindings := `"head_sha":"` + storeHeadSHA + `","diff_sha256":"` + digestOf(crossDiff) + `",` +
		`"review_sha256":"` + digestOf(crossReview) + `","plan_sha256":"` + digestOf(plan) + `"`
	writeFile(t, crossStore+"/launcher.json",
		`{"schema_version":"2","execution_id":"execution-A","status":"partial",`+bindings+`,`+
			`"failures":[{"phase":"x-cross-2","code":"cross-incomplete"}]}`)
	writeFile(t, crossStore+"/verification/verdicts.json",
		`{"schema_version":"2","execution_id":"execution-A",`+bindings+`,"results":[]}`)
	writeCrossCapture(t, &config.RunState{
		Execution: &core.ExecutionReference{ID: "execution-A", Finders: 2},
		Finders:   2,
	})
	sealResume(t)
}

func sealResume(t *testing.T) {
	t.Helper()
	sealed := func(name string) string {
		raw, err := os.ReadFile(crossStore + "/" + name)
		if errors.Is(err, fs.ErrNotExist) {
			return "absent"
		}
		if err != nil {
			t.Fatal(err)
		}
		return digestOf(string(raw))
	}
	prompts := provenance.PromptsHash()
	editLauncher(t, `"failures":`, `"resume":{"schema_version":"3",`+
		`"full_diff_sha256":"`+sealed("full.diff")+`","run_json_sha256":"`+sealed("run.json")+`",`+
		`"context_txt_sha256":"`+sealed("context.txt")+`","threads_json_sha256":"`+sealed("threads.json")+`",`+
		`"prompts_hash":"`+prompts+`","binary_prompts_hash":"`+prompts+`",`+
		`"head_sha":"`+storeHeadSHA+`"},"failures":`)
}

func editLauncher(t *testing.T, old, replacement string) {
	t.Helper()
	launcher := crossStore + "/launcher.json"
	raw, err := os.ReadFile(launcher)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), old) {
		t.Fatalf("launcher.json carries no %q: %s", old, raw)
	}
	writeFile(t, launcher, strings.Replace(string(raw), old, replacement, 1))
}

func TestCrossGateIncompleteExecutionNeverReadsAsNoFindings(t *testing.T) {
	incompleteBundle(t, crossEntryJSON("important", ""))
	resp := runCross(t)
	if !resp.GateFailed {
		t.Fatalf("GateFailed = false, want true\n%s", dimSummary(resp))
	}
	findings := dimOf(t, resp, "findings")
	wantFindings := "1 open finding(s) at-or-above important await the cross checks of an incomplete " +
		"execution (execution manifest is incomplete) — unknown, never a pass"
	if findings.Status != "unknown" || findings.Count == nil || *findings.Count != 1 || findings.Detail != wantFindings {
		t.Fatalf("findings = %+v, want unknown 1 %q", findings, wantFindings)
	}
	evidence := findEvidenceDim(t, resp)
	if evidence.Status != "fail" || evidence.Detail != crossLine+" (the execution is incomplete)" {
		t.Fatalf("evidence = %+v", evidence)
	}
}

func TestCrossIncompleteNamesTheExecutionEvidenceError(t *testing.T) {
	incompleteBundle(t, "")
	check, ref := repair.Check(crossStore, []byte(crossReview))
	if ref != nil || check.Evidence == nil {
		t.Fatalf("check = %+v, refusal = %v; want an evidence check", check, ref)
	}
	const gap = "execution manifest is incomplete"
	ref = repair.InsufficientRefusal(check, "")
	if ref == nil || !strings.HasPrefix(ref.Message, "1 evidence error(s): "+gap) {
		t.Errorf("refusal = %v, want one evidence error naming the execution gap", ref)
	}
	if ref != nil && (len(ref.Problems) < 2 || ref.Problems[0].Code != "execution-incomplete" ||
		ref.Problems[0].Level != "error" || ref.Problems[1].Level != "warning") {
		t.Errorf("problems = %+v, want the execution error followed by a receipt warning", ref.Problems)
	}
	receipt := check.Evidence.Receipt
	receipt.Gaps = []string{"hunk notes.txt\tNEW\t1\t1 has no matched receipt", "execution: " + gap}
	writeRecordWithEvidence(t, receipt)
	requireApproval(t, runCross(t), false, true,
		"review-insufficient: execution: "+gap+" blocking cross check missing, unverified or contested")
}

func TestCrossGateIncompleteExecutionResumesInEveryMode(t *testing.T) {
	tier := reportcore.Flags{Check: "important", Live: "skip"}
	for _, tc := range []struct {
		prepare  func(t *testing.T)
		name     string
		entry    string
		flags    reportcore.Flags
		findings bool
	}{
		{name: "below the tier", entry: crossEntryJSON("informational", ""), flags: tier, findings: true},
		{
			name: "outside the category", entry: crossEntryJSON("important", ""), findings: true,
			flags: reportcore.Flags{Check: "important", Category: "security", Live: "skip"},
		},
		{name: "absent", flags: tier, findings: true},
		{
			name: "plan missing", entry: crossEntryJSON("important", ""), flags: tier, findings: true,
			prepare: func(t *testing.T) { t.Helper(); removeFile(t, crossStore+"/verification/plan.json") },
		},
		{
			name: "receipt missing", entry: crossEntryJSON("important", ""), flags: tier, findings: true,
			prepare: func(t *testing.T) { t.Helper(); removeFile(t, crossStore+"/verification/verdicts.json") },
		},
		{name: "head only", entry: crossEntryJSON("important", ""), flags: reportcore.Flags{Completeness: true, Live: "skip"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			incompleteBundle(t, tc.entry)
			if tc.prepare != nil {
				tc.prepare(t)
			}
			assertResumeGate(t, &tc.flags, tc.findings)
		})
	}
}

func assertResumeGate(t *testing.T, flags *reportcore.Flags, findings bool) {
	t.Helper()
	req := crossRequest()
	req.Flags = *flags
	resp, ref := reportcore.Run(context.Background(), req)
	if ref != nil {
		t.Fatalf("Run refusal: %v", ref)
	}
	if !resp.GateFailed || resp.Gate == nil || !resp.Gate.Resume {
		t.Fatalf("gate = %+v, want failed and marked for resume\n%s", resp.Gate, dimSummary(resp))
	}
	if !findings {
		return
	}
	if dim := dimOf(t, resp, "findings"); dim.Status != "unknown" {
		t.Fatalf("findings = %+v, want unknown", dim)
	}
}

func TestCrossGateDriftRestartsNamingTheInput(t *testing.T) {
	prompts := provenance.PromptsHash()
	for _, tc := range []struct {
		move func(t *testing.T)
		name string
		want string
	}{
		{
			name: "context.txt appeared", want: "context.txt changed",
			move: func(t *testing.T) { t.Helper(); writeFile(t, crossStore+"/context.txt", "moved\n") },
		},
		{
			name: "threads.json appeared", want: "threads.json changed",
			move: func(t *testing.T) { t.Helper(); writeFile(t, crossStore+"/threads.json", "[]\n") },
		},
		{
			name: "run.json edited", want: "run.json changed",
			move: func(t *testing.T) {
				t.Helper()
				raw, err := os.ReadFile(crossStore + "/run.json")
				if err != nil {
					t.Fatal(err)
				}
				writeFile(t, crossStore+"/run.json", string(raw)+"\n")
			},
		},
		{
			name: "verdict upgraded", want: "this binary's Procedure prompts differ",
			move: func(t *testing.T) {
				t.Helper()
				editLauncher(t, `"binary_prompts_hash":"`+prompts+`"`, `"binary_prompts_hash":"older"`)
			},
		},
		{
			name: "bundle prompts moved", want: "the bundle's prompts_hash changed",
			move: func(t *testing.T) {
				t.Helper()
				writeFile(t, crossStore+"/provenance.json", `{"prompts_hash":"other"}`)
			},
		},
		{
			name: "head moved", want: "the reviewed head changed",
			move: func(t *testing.T) {
				t.Helper()
				editLauncher(t, `"head_sha":"`+storeHeadSHA+`"},"failures"`, `"head_sha":"older"},"failures"`)
			},
		},
		{
			name: "no resume block", want: "no resume fingerprint",
			move: func(t *testing.T) { t.Helper(); editLauncher(t, `"resume":`, `"retired":`) },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			incompleteBundle(t, crossEntryJSON("important", ""))
			tc.move(t)
			assertDriftGate(t, runCross(t), tc.want)
		})
	}
}

func assertDriftGate(t *testing.T, resp *reportcore.Response, want string) {
	t.Helper()
	if !resp.GateFailed || resp.Gate == nil || resp.Gate.Resume || resp.Gate.Blocked != "" ||
		!strings.Contains(resp.Gate.Restart, want) {
		t.Fatalf("gate = %+v, want a fresh run naming %q\n%s", resp.Gate, want, dimSummary(resp))
	}
	fix := panelcore.CheckExecution(crossStore, nil).EvidenceProblem().Fix
	if strings.Contains(fix, "run --resume") || !strings.Contains(fix, want) {
		t.Errorf("evidence fix = %q, want a fresh run naming %q", fix, want)
	}
}

func TestCrossGateUnreadableInputIsNamedNotDrift(t *testing.T) {
	for _, tc := range []struct {
		make func(t *testing.T, path string)
		name string
	}{
		{name: "directory", make: func(t *testing.T, path string) {
			t.Helper()
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "link to a file", make: func(t *testing.T, path string) {
			t.Helper()
			writeFile(t, crossStore+"/elsewhere", "text\n")
			if err := os.Symlink("elsewhere", path); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			incompleteBundle(t, crossEntryJSON("important", ""))
			tc.make(t, crossStore+"/context.txt")
			assertBlockedGate(t, runCross(t), "context.txt cannot be read")
		})
	}
}

func TestCrossGateUnreadableReceiptIsNamedNotDrift(t *testing.T) {
	const unreadable = "provenance.json cannot be read"
	const noHash = "provenance.json records no prompts_hash"
	prompts := provenance.PromptsHash()
	for _, tc := range []struct {
		name, receipt, sealed, want string
		contextMoved                bool
	}{
		{name: "directory", want: unreadable, sealed: "sealed"},
		{name: "not JSON", receipt: "{", want: unreadable, sealed: "sealed"},
		{name: "not an object", receipt: "[]", want: unreadable, sealed: "sealed"},
		{name: "no prompts_hash", receipt: `{"schema_version":"1"}`, want: noHash, sealed: prompts},
		{name: "empty prompts_hash", receipt: `{"prompts_hash":""}`, want: noHash, sealed: prompts},
		{name: "beside a moved input", receipt: "{", want: unreadable, sealed: prompts, contextMoved: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			incompleteBundle(t, crossEntryJSON("important", ""))
			editLauncher(t, `"prompts_hash":"`+prompts+`","binary`, `"prompts_hash":"`+tc.sealed+`","binary`)
			writeReceipt(t, tc.receipt)
			if tc.contextMoved {
				writeFile(t, crossStore+"/context.txt", "moved\n")
			}
			assertBlockedGate(t, runCross(t), tc.want)
		})
	}
}

func writeReceipt(t *testing.T, content string) {
	t.Helper()
	path := crossStore + "/provenance.json"
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	if content != "" {
		writeFile(t, path, content)
		return
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
}

func assertBlockedGate(t *testing.T, resp *reportcore.Response, want string) {
	t.Helper()
	if !resp.GateFailed || resp.Gate == nil || resp.Gate.Resume || resp.Gate.Restart != "" ||
		!strings.Contains(resp.Gate.Blocked, want) {
		t.Fatalf("gate = %+v, want blocked naming %q\n%s", resp.Gate, want, dimSummary(resp))
	}
	fix := panelcore.CheckExecution(crossStore, nil).EvidenceProblem().Fix
	if !strings.Contains(fix, want) || strings.Contains(fix, "without --resume") {
		t.Errorf("evidence fix = %q, want the unreadable input named and no fresh run", fix)
	}
}

func TestCrossGatePartialExecutionResumeRefusesNeverPasses(t *testing.T) {
	incompleteBundle(t, crossEntryJSON("informational", ""))
	tamperManifest(t, `"plan_sha256":"`)
	resp := runCross(t)
	if !resp.GateFailed || resp.Gate == nil || resp.Gate.Resume ||
		resp.Gate.Restart != "execution manifest binding mismatch: plan_sha256" {
		t.Fatalf("gate = %+v, want failed and marked for a fresh run\n%s", resp.Gate, dimSummary(resp))
	}
	if dim := dimOf(t, resp, "findings"); dim.Status != "unknown" {
		t.Fatalf("findings = %+v, want unknown", dim)
	}
}

func TestCrossGateStoppedExecutionGapsAreNamed(t *testing.T) {
	for _, tc := range []struct {
		prepare func(t *testing.T)
		name    string
		restart string
	}{
		{name: "diff missing", restart: "execution manifest or diff missing", prepare: func(t *testing.T) {
			t.Helper()
			removeFile(t, crossStore+"/full.diff")
		}},
		{
			name: "plan missing beside a binding mismatch", restart: "execution manifest binding mismatch: review_sha256",
			prepare: func(t *testing.T) {
				t.Helper()
				removeFile(t, crossStore+"/verification/plan.json")
				tamperManifest(t, `"review_sha256":"`)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			incompleteBundle(t, crossEntryJSON("informational", ""))
			tc.prepare(t)
			assertRestartGate(t, tc.restart)
		})
	}
}

func assertRestartGate(t *testing.T, gap string) {
	t.Helper()
	resp := runCross(t)
	if !resp.GateFailed || resp.Gate == nil || resp.Gate.Resume || resp.Gate.Restart != gap {
		t.Fatalf("gate = %+v, want failed with restart %q\n%s", resp.Gate, gap, dimSummary(resp))
	}
	if dim := dimOf(t, resp, "findings"); dim.Status != "unknown" {
		t.Fatalf("findings = %+v, want unknown", dim)
	}
}

func tamperManifest(t *testing.T, key string) {
	t.Helper()
	launcher := crossStore + "/launcher.json"
	raw, err := os.ReadFile(launcher)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, launcher, strings.Replace(string(raw), key, key+"0", 1))
}

func TestCrossGateCompleteExecutionNeverResumes(t *testing.T) {
	crossBundle(t, crossEntryJSON("important", ""))
	if resp := runCross(t); resp.Gate == nil || resp.Gate.Resume {
		t.Fatalf("gate = %+v, want no resume marker", resp.Gate)
	}
}

func removeFile(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}

func recordedBundle(t *testing.T, entry string) {
	t.Helper()
	crossBundleBase(t, entry)
	writeFile(t, crossStore+"/record.json", `{"schema_version":"1","status":"pr","head":"`+storeHeadSHA+`",`+
		`"verification":{"finders":{"completed":2,"confirmed":1,"contested":0,"pending":0}},`+
		`"evidence":{"head":"`+storeHeadSHA+`","diff_sha256":"`+digestOf(crossDiff)+`",`+
		`"receipts":{"total":0,"covered":0,"exempt":0,"complete":true},`+
		`"spec":{"total":0,"covered":0,"min":80,"met":true},"insufficient":false}}`)
}

func runCross(t *testing.T) *reportcore.Response {
	t.Helper()
	resp, ref := reportcore.Run(context.Background(), crossRequest())
	if ref != nil {
		t.Fatalf("Run refusal: %v", ref)
	}
	return resp
}

func TestCrossGateFailsStrippedCrossAfterRecordedExecution(t *testing.T) {
	for _, severity := range []string{"important", ""} {
		t.Run("severity "+severity, func(t *testing.T) { requireStrippedCrossFails(t, severity) })
	}
}

func requireStrippedCrossFails(t *testing.T, severity string) {
	t.Helper()
	recordedBundle(t, crossEntryJSON(severity, ""))
	resp := runCross(t)
	if !resp.GateFailed {
		t.Fatal("GateFailed = false, want true for an unresolvable cross check")
	}
	if dim := findEvidenceDim(t, resp); dim.Status != "fail" || dim.Detail != crossLine {
		t.Fatalf("evidence = %s %q, want fail %q", dim.Status, dim.Detail, crossLine)
	}
	requireApproval(t, resp, false, true,
		"review-insufficient: execution: captured execution artifacts missing blocking cross check missing, unverified or contested")
}

func TestCrossGateIgnoresForgedStamp(t *testing.T) {
	recordedBundle(t, crossEntryJSON("important", `,"cross":{"execution_id":"execution-A","status":"confirmed",`+
		`"expected":["finder-2"],"checks":[{"checker":"finder-2","verdict":"confirmed","quote_status":"verified"}]}`))
	resp := runCross(t)
	if !resp.GateFailed {
		t.Fatal("GateFailed = false, want true for a forged cross stamp")
	}
	if dim := findEvidenceDim(t, resp); dim.Status != "fail" || dim.Detail != crossLine {
		t.Fatalf("evidence = %s %q, want fail %q", dim.Status, dim.Detail, crossLine)
	}
	requireApproval(t, resp, false, true,
		"review-insufficient: execution: captured execution artifacts missing blocking cross check missing, unverified or contested")
}

func TestCrossGateRestoresStrippedCrossFromBindings(t *testing.T) {
	crossBundle(t, crossEntryJSON("important", ""))
	resp := runCross(t)
	if !resp.GateFailed {
		t.Fatal("GateFailed = false, want true for an eligible gating finding")
	}
	if dim := findEvidenceDim(t, resp); dim.Status != "pass" {
		t.Fatalf("evidence = %s %q, want pass (restored confirmation)", dim.Status, dim.Detail)
	}
	requireApproval(t, resp, false, false, "open findings at-or-above important")
	if got := resp.Data.Approval.GatingSigs; len(got) != 1 || got[0] != crossSig {
		t.Fatalf("gating sigs = %v, want [%s]", got, crossSig)
	}
	cross := readcommon.FieldOf(readcommon.FieldOf(resp.Data.Items[0].Raw, "verification"), "cross")
	if readcommon.FieldOf(cross, "status") != "confirmed" {
		t.Fatalf("stamped cross = %v, want the bound confirmation restored", cross)
	}
}

func TestCrossGateManualCaptureNeedsNoCross(t *testing.T) {
	crossBundleBase(t, crossEntryJSON("informational", ""))
	writeCrossCapture(t, &config.RunState{Finders: 1})
	resp := runCross(t)
	if resp.GateFailed {
		t.Fatalf("GateFailed = true for a manual capture (gate %+v)", resp.Gate.Dimensions)
	}
	requireApproval(t, resp, true, false, "no gating findings")
}
