package readycore_test

import (
	"cmp"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/controls"
	"github.com/stainless-code/verdict/internal/core"
	readycore "github.com/stainless-code/verdict/internal/core/ready"
	"github.com/stainless-code/verdict/internal/jq"
)

type readyCommander struct {
	head      string
	mergeable string
	state     string
	body      string
	checks    string
	draft     bool
	checksErr bool
}

func (c *readyCommander) LookPath(string) error { return nil }

func (c *readyCommander) Run(_ context.Context, cmd *core.Command) (core.Result, error) {
	joined := strings.Join(cmd.Argv, " ")
	switch {
	case strings.Contains(joined, "pr checks"):
		if c.checksErr {
			return core.Result{Stderr: "HTTP 502: bad gateway", ExitCode: 1}, nil
		}
		return core.Result{Stdout: cmp.Or(c.checks, `[]`)}, nil
	case strings.Contains(joined, "pr view"):
		return core.Result{Stdout: `{"isDraft":` + strconv.FormatBool(c.draft) +
			`,"mergeable":"` + cmp.Or(c.mergeable, "MERGEABLE") +
			`","mergeStateStatus":"CLEAN",` +
			`"body":"` + cmp.Or(c.body, "A description that is long enough to pass the thin check easily here.") + `",` +
			`"state":"` + cmp.Or(c.state, "OPEN") + `","headRefOid":"` + c.head + `"}`}, nil
	case strings.Contains(joined, "graphql"):
		return core.Result{Stdout: `{"data":{"repository":{"pullRequest":{"reviewThreads":{"pageInfo":{"hasNextPage":false},"nodes":[]}}}}}`}, nil
	}
	return core.Result{Stderr: "unstubbed", ExitCode: 1}, nil
}

func writeReadyBundle(t *testing.T, rs *config.RunState) string {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	bundle := filepath.Join(".verdict", "state", "5201")
	mkdir(t, bundle)
	head := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	write(t, filepath.Join(bundle, "PR.json"),
		`{"state":"OPEN","headRefOid":"`+head+`","baseRefOid":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}`)
	if err := config.WriteRunState(bundle, rs); err != nil {
		t.Fatalf("WriteRunState: %v", err)
	}
	if _, ref := controls.Resolve(t.Context(), nil, &controls.Request{
		BundleDir: bundle, Root: ".", BaseSHA: rs.BaseSHA, AllowHead: true,
	}); ref != nil {
		t.Fatalf("controls.Resolve: %v", ref)
	}
	return bundle
}

func mkdir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func complianceResolved(t *testing.T) (*config.Resolved, *config.RunState) {
	t.Helper()
	repo := &core.Config{
		SchemaVersion: "1",
		Requirements: &core.ConfigRequirements{
			BlockClauses: []core.BlockClause{{
				Name: "security-critical", Threshold: "critical", Categories: []string{"security"},
			}},
			RequireChecks: []string{"head-current"},
		},
	}
	resolved, ref := config.Resolve(&config.Inputs{
		Repo:  repo,
		Files: []config.FileInput{{Path: "notes.txt"}},
	})
	if ref != nil {
		t.Fatalf("Resolve: %v", ref)
	}
	rs := &config.RunState{
		BaseSHA:  "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		Trusted:  true,
		Resolved: resolved,
		Root:     config.RootSet(repo, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"),
	}
	return resolved, rs
}

func TestReadyCapturedComplianceBlocks(t *testing.T) {
	_, rs := complianceResolved(t)
	bundle := writeReadyBundle(t, rs)
	write(t, filepath.Join(bundle, "findings.json"), `[`+securityFinding+`]`)
	var human humanLines
	req := &readycore.Request{Check: true}
	req.ReadRequest = core.ReadRequest{
		Runtime: &core.Runtime{Commander: &readyCommander{head: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}, Progress: &human},
		Repo:    "acme/app", Pr: "5201",
	}
	resp, ref := readycore.Run(context.Background(), req)
	if ref != nil {
		t.Fatalf("ready refusal: %v", ref)
	}
	if !slices.ContainsFunc(human, func(line string) bool {
		return strings.HasPrefix(line, "not a real problem? verdict triage acme/app 5201 --sig ")
	}) {
		t.Errorf("ready names no command to dismiss the finding:\n%s", strings.Join(human, "\n"))
	}
	if resp.Ready {
		t.Fatal("ready passed with a blocking captured finding and pending check")
	}
	if !resp.GateFailed {
		t.Fatal("ready --check passed while captured requirements are unmet")
	}
	kinds := make([]string, 0, len(resp.Data.Blockers))
	for _, blocker := range resp.Data.Blockers {
		kinds = append(kinds, blocker.Kind)
	}
	if !slices.Contains(kinds, "compliance") {
		t.Fatalf("blockers = %v, want a compliance blocker", kinds)
	}
}

func TestReadySatisfiedCaptureStaysReady(t *testing.T) {
	resolved, rs := complianceResolved(t)
	rs.Outcomes = []config.CheckObservation{{
		Check: "head-current", Group: resolved.Plan.Groups[0].ID,
		Head: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Passed: true,
	}}
	bundle := writeReadyBundle(t, rs)
	write(t, filepath.Join(bundle, "findings.json"), `[]`)
	req := &readycore.Request{Check: true}
	req.ReadRequest = core.ReadRequest{
		Runtime: &core.Runtime{Commander: &readyCommander{head: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}},
		Repo:    "acme/app", Pr: "5201",
	}
	resp, ref := readycore.Run(context.Background(), req)
	if ref != nil {
		t.Fatalf("ready refusal: %v", ref)
	}
	if !resp.Ready || resp.GateFailed {
		t.Fatalf("ready = %v gateFailed = %v blockers = %+v warnings = %v, want ready and passing",
			resp.Ready, resp.GateFailed, resp.Data.Blockers, resp.Warnings)
	}
}

func TestReadyUnverifiedFindingIsNoComplianceBlocker(t *testing.T) {
	resolved, rs := complianceResolved(t)
	rs.Outcomes = []config.CheckObservation{{
		Check: "head-current", Group: resolved.Plan.Groups[0].ID,
		Head: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Passed: true,
	}}
	bundle := writeReadyBundle(t, rs)
	write(t, filepath.Join(bundle, "findings.json"), `[`+unverifiedSecurityFinding+`]`)
	req := &readycore.Request{Check: true}
	req.ReadRequest = core.ReadRequest{
		Runtime: &core.Runtime{Commander: &readyCommander{head: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}},
		Repo:    "acme/app", Pr: "5201",
	}
	resp, ref := readycore.Run(context.Background(), req)
	if ref != nil {
		t.Fatalf("ready refusal: %v", ref)
	}
	if !resp.Ready || resp.GateFailed {
		t.Fatalf("ready = %v gateFailed = %v blockers = %+v, want ready for an unverified finding",
			resp.Ready, resp.GateFailed, resp.Data.Blockers)
	}
	for _, blocker := range resp.Data.Blockers {
		if blocker.Kind == "compliance" {
			t.Fatalf("blockers = %+v, want no compliance blocker", resp.Data.Blockers)
		}
	}
}

const unverifiedSecurityFinding = `{"kind":"inline","path":"notes.txt","side":"RIGHT","line":2,` +
	`"anchored":true,"body":"Body.","suggestion":null,"inBounds":true,"rigor":"walked",` +
	`"severity":"critical","category":"security","sig":"d111111111111111111111111111111111111111","sig_version":"1",` +
	`"verification":{"quote":"unverified"},` +
	`"firstSeen":"aaaaaaa","lastSeen":"aaaaaaa","status":"open","rationale":"","history":[]}`

const securityFinding = `{"kind":"inline","path":"notes.txt","side":"RIGHT","line":2,` +
	`"anchored":true,"body":"Body.","suggestion":null,"inBounds":true,"rigor":"walked",` +
	`"severity":"critical","category":"security","sig":"c111111111111111111111111111111111111111","sig_version":"1",` +
	`"verification":{"quote":"verified"},` +
	`"firstSeen":"aaaaaaa","lastSeen":"aaaaaaa","status":"open","rationale":"","history":[]}`

func resolveReadyCapture(t *testing.T, repo *core.Config, personal *config.PersonalSettings) *config.Resolved {
	t.Helper()
	resolved, ref := config.Resolve(&config.Inputs{
		Repo: repo, Personal: personal,
		Files: []config.FileInput{{Path: "notes.txt"}},
	})
	if ref != nil {
		t.Fatalf("Resolve: %v", ref)
	}
	return resolved
}

func readyWithCapture(t *testing.T, resolved *config.Resolved) *readycore.Response {
	t.Helper()
	rs := &config.RunState{
		BaseSHA: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Trusted: true, Resolved: resolved,
	}
	bundle := writeReadyBundle(t, rs)
	write(t, filepath.Join(bundle, "findings.json"), `[]`)
	req := &readycore.Request{Check: true}
	req.ReadRequest = core.ReadRequest{
		Runtime: &core.Runtime{Commander: &readyCommander{head: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}},
		Repo:    "acme/app", Pr: "5201",
	}
	resp, ref := readycore.Run(context.Background(), req)
	if ref != nil {
		t.Fatalf("ready refusal: %v", ref)
	}
	return resp
}

func readyOverStore(t *testing.T, seed func(path string)) *readycore.Response {
	t.Helper()
	resolved := resolveReadyCapture(t, &core.Config{SchemaVersion: "1", Requirements: &core.ConfigRequirements{
		BlockClauses: []core.BlockClause{{Name: "open-important", Threshold: "important"}},
	}}, nil)
	bundle := writeReadyBundle(t, &config.RunState{
		BaseSHA: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Trusted: true, Resolved: resolved,
	})
	if seed != nil {
		seed(filepath.Join(bundle, "findings.json"))
	}
	req := &readycore.Request{Check: true}
	req.ReadRequest = core.ReadRequest{
		Runtime: &core.Runtime{Commander: &readyCommander{head: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}},
		Repo:    "acme/app", Pr: "5201",
	}
	resp, ref := readycore.Run(t.Context(), req)
	if ref != nil {
		t.Fatalf("ready refusal: %v", ref)
	}
	return resp
}

func TestReadyUnreviewedBundleIsNotBlocked(t *testing.T) {
	resp := readyOverStore(t, nil)
	if !resp.Ready || resp.GateFailed || len(resp.Data.Blockers) != 0 {
		t.Fatalf("ready = %v gateFailed = %v blockers = %+v, want ready with no blockers",
			resp.Ready, resp.GateFailed, resp.Data.Blockers)
	}
	if resp.Data.Recommendation != "review" {
		t.Errorf("recommendation = %q, want review", resp.Data.Recommendation)
	}
	if len(resp.Warnings) != 0 {
		t.Errorf("warnings = %v, want none", resp.Warnings)
	}
}

func TestReadyUnreadableStoreBlocksWithItsRefusal(t *testing.T) {
	const corrupt = "findings store .verdict/state/5201/findings.json is unreadable or" +
		" not a findings array (re-run post/record to rebuild, or restore the file)"
	for name, tc := range map[string]struct {
		seed   func(t *testing.T, path string)
		detail string
	}{
		"corrupt":   {seedCorruptStore, corrupt},
		"oversized": {seedOversizedStore, corrupt},
		"directory": {seedDirectoryStore, corrupt},
		"outdated": {
			seedOutdatedStore,
			"findings store .verdict/state/5201/findings.json was written by an older verdict (a finding's " +
				"verification is a bare array) — re-run the review and record to rebuild it",
		},
	} {
		t.Run(name, func(t *testing.T) {
			assertStoreBlocks(t, readyOverStore(t, func(path string) { tc.seed(t, path) }), tc.detail)
		})
	}
}

func seedCorruptStore(t *testing.T, path string) {
	t.Helper()
	write(t, path, `{broken`)
}

func seedOversizedStore(t *testing.T, path string) {
	t.Helper()
	write(t, path, `[]`)
	if err := os.Truncate(path, jq.MaxFindingsBytes+1); err != nil {
		t.Fatal(err)
	}
}

func seedDirectoryStore(t *testing.T, path string) {
	t.Helper()
	mkdir(t, path)
}

func seedOutdatedStore(t *testing.T, path string) {
	t.Helper()
	write(t, path, `[{"sig":"s","status":"open","verification":[]}]`)
}

func assertStoreBlocks(t *testing.T, resp *readycore.Response, detail string) {
	t.Helper()
	if resp.Ready || !resp.GateFailed {
		t.Fatalf("ready = %v gateFailed = %v, want blocked with the gate failed: the review cannot clear the store",
			resp.Ready, resp.GateFailed)
	}
	want := []readycore.Blocker{{
		Kind: "store-unreadable", Detail: detail,
		Action: "restore or rebuild the findings store, then re-run ready",
	}}
	if !slices.Equal(resp.Data.Blockers, want) {
		t.Errorf("blockers = %+v, want %+v", resp.Data.Blockers, want)
	}
	if warn := []string{"compliance unknown: " + detail}; !slices.Equal(resp.Warnings, warn) {
		t.Errorf("warnings = %q, want %q", resp.Warnings, warn)
	}
	if resp.Data.Recommendation != "wait" {
		t.Errorf("recommendation = %q, want wait: neither the author nor the review can restore the store",
			resp.Data.Recommendation)
	}
}

func TestReadyUnverifiedCaptureLeavesTheGateOpen(t *testing.T) {
	resp := readyOverStore(t, func(path string) {
		if err := os.Remove(filepath.Join(filepath.Dir(path), "run.json")); err != nil {
			t.Fatal(err)
		}
	})
	if resp.Ready || resp.GateFailed {
		t.Fatalf("ready = %v gateFailed = %v, want blocked with the gate open", resp.Ready, resp.GateFailed)
	}
	want := []readycore.Blocker{{
		Kind: "compliance-unknown", Detail: "captured provenance unavailable",
		Action: "re-fetch the bundle so captured requirements verify",
	}}
	if !slices.Equal(resp.Data.Blockers, want) {
		t.Errorf("blockers = %+v, want %+v", resp.Data.Blockers, want)
	}
	if resp.Data.Recommendation != "review" {
		t.Errorf("recommendation = %q, want review", resp.Data.Recommendation)
	}
}

func TestReadyDeepGroupWithoutReceiptBlocks(t *testing.T) {
	deep := "deep"
	resolved := resolveReadyCapture(t, &core.Config{
		SchemaVersion: "1",
		Profiles:      map[string]core.ConfigProfile{"deep": {Depth: &deep}},
		Scopes:        []core.ConfigScope{{Name: "deep", Include: []string{"notes.txt"}, Profile: &deep}},
	}, nil)
	resp := readyWithCapture(t, resolved)
	if resp.Ready || resp.GateFailed {
		t.Fatalf("deep gap: ready=%v gateFailed=%v blockers=%+v, want blocked with the gate open",
			resp.Ready, resp.GateFailed, resp.Data.Blockers)
	}
	if !hasBlocker(resp.Data.Blockers, "profile-work") {
		t.Fatalf("blockers = %+v, want profile-work", resp.Data.Blockers)
	}
}

func TestReadyRecommendsWhoeverOwnsTheBlockers(t *testing.T) {
	deep := "deep"
	captures := map[string]*core.Config{
		"compliance-pending": {SchemaVersion: "1", Requirements: &core.ConfigRequirements{
			RequireChecks: []string{"head-current"},
		}},
		"profile-work": {
			SchemaVersion: "1",
			Profiles:      map[string]core.ConfigProfile{"deep": {Depth: &deep}},
			Scopes:        []core.ConfigScope{{Name: "deep", Include: []string{"notes.txt"}, Profile: &deep}},
		},
	}
	for kind, repo := range captures {
		t.Run(kind+"/reviewer-only", func(t *testing.T) {
			assertRecommendation(t, repo, "MERGEABLE", []string{kind}, "review", "fetch + review")
		})
		t.Run(kind+"/with-conflict", func(t *testing.T) {
			assertRecommendation(t, repo, "CONFLICTING", []string{kind, "conflict"},
				"nudge-author", "nudge the author instead of reviewing")
		})
	}
}

func assertRecommendation(t *testing.T, repo *core.Config, mergeable string, kinds []string, rec, next string) {
	t.Helper()
	writeReadyBundle(t, &config.RunState{
		BaseSHA: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Trusted: true,
		Resolved: resolveReadyCapture(t, repo, nil),
	})
	var human humanLines
	req := &readycore.Request{Check: true}
	req.ReadRequest = core.ReadRequest{
		Runtime: &core.Runtime{Commander: &readyCommander{
			head: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", mergeable: mergeable,
		}, Progress: &human},
		Repo: "acme/app", Pr: "5201",
	}
	resp, ref := readycore.Run(t.Context(), req)
	if ref != nil {
		t.Fatalf("ready refusal: %v", ref)
	}
	got := make([]string, 0, len(resp.Data.Blockers))
	for _, blocker := range resp.Data.Blockers {
		got = append(got, blocker.Kind)
	}
	if resp.Ready || resp.GateFailed != (rec != "review") || !slices.Equal(got, kinds) {
		t.Fatalf("ready = %v gateFailed = %v blockers = %v, want %v blocking and the gate failed only off review",
			resp.Ready, resp.GateFailed, got, kinds)
	}
	if resp.Data.Recommendation != rec || resp.Next != next {
		t.Errorf("recommendation = %q next = %q, want %q and %q", resp.Data.Recommendation, resp.Next, rec, next)
	}
	if want := "recommendation: " + rec + " — " + next; !slices.Contains(human, want) {
		t.Errorf("human = %q, want the line %q", []string(human), want)
	}
}

type humanLines []string

func (h *humanLines) Human(line string) { *h = append(*h, line) }
func (h *humanLines) Warn(string)       {}
func (h *humanLines) Diag(string)       {}

func TestReadyPrivacyConflictBlocks(t *testing.T) {
	resolved := resolveReadyCapture(t, &core.Config{SchemaVersion: "1", Requirements: &core.ConfigRequirements{
		BlockClauses: []core.BlockClause{{Name: "secret", Threshold: "critical", Paths: []string{"notes.txt"}}},
	}}, &config.PersonalSettings{Privacy: config.PersonalPrivacy{Exclusions: []string{"notes.txt"}}})
	resp := readyWithCapture(t, resolved)
	if resp.Ready {
		t.Fatal("ready passed while required review is withheld")
	}
	if !hasBlocker(resp.Data.Blockers, "compliance-conflict") {
		t.Fatalf("blockers = %+v, want compliance-conflict", resp.Data.Blockers)
	}
	if resp.Data.Recommendation != "review" {
		t.Errorf("recommendation = %q, want review: the exclusion is the reviewer's to settle", resp.Data.Recommendation)
	}
}

func hasBlocker(blockers []readycore.Blocker, kind string) bool {
	for i := range blockers {
		if blockers[i].Kind == kind {
			return true
		}
	}
	return false
}

const readyCrossReview = `{"schema_version":"2","execution":{"id":"execution-A","finders":2},"findings":[{"path":"notes.txt","line":1,"side":"RIGHT","severity":"important","claim":"Unhandled await error path here.","quote":"return unsafeValue","confidence":"high"}]}`

func TestReadyWithholdsOnPriorPanelRefutation(t *testing.T) {
	resp := readyWithCrossReview(t, readyCrossReview,
		`,"panel":[{"model":"finder-2","verdict":"refuted","evidence":"Earlier live dispute."}]`)
	if resp.Ready || resp.GateFailed || !slices.ContainsFunc(resp.Data.Blockers, func(b readycore.Blocker) bool { return b.Kind == "review-insufficient" }) {
		t.Fatalf("prior refutation ready = %v gateFailed = %v, blockers = %+v", resp.Ready, resp.GateFailed, resp.Data.Blockers)
	}
	if resp.Data.Recommendation != "review" {
		t.Errorf("recommendation = %q, want review: the cross checks are the review's own work", resp.Data.Recommendation)
	}
}

// Both reviewers agreeing that a point is not met is no reason to be ready.
func TestReadyNamesAPointAReviewerCallsNotMet(t *testing.T) {
	review := strings.TrimSuffix(readyCrossReview, "}") +
		`,"spec_checks":[{"item":"Page numbers start at 1","status":"violated"}]}`
	resp := readyWithCrossReview(t, review, "")
	want := readycore.Blocker{
		Kind:   "review-insufficient",
		Detail: "execution: a reviewer says this point of the issue is not met: Page numbers start at 1",
		Action: "change the code so it meets the point, or correct the point in the issue, then fetch, review and record again",
	}
	if resp.Ready || !slices.Contains(resp.Data.Blockers, want) {
		t.Fatalf("ready = %v, blockers = %+v\nwant %+v", resp.Ready, resp.Data.Blockers, want)
	}
}

// A bundle with a stored review of its head, as record leaves it.
func readyWithReceipt(t *testing.T, findings, receipt string) *readycore.Response {
	t.Helper()
	bundle := writeReadyBundle(t, &config.RunState{
		BaseSHA: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Trusted: true, Resolved: resolveReadyCapture(t, nil, nil),
	})
	const head = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	write(t, filepath.Join(bundle, "record.json"), strings.ReplaceAll(receipt, "HEAD", head))
	if findings != "" {
		write(t, filepath.Join(bundle, "findings.json"), findings)
	}
	req := &readycore.Request{Check: true}
	req.ReadRequest = core.ReadRequest{
		Runtime: &core.Runtime{Commander: &readyCommander{head: head}}, Repo: "acme/app", Pr: "5201",
	}
	resp, ref := readycore.Run(t.Context(), req)
	if ref != nil {
		t.Fatal(ref)
	}
	return resp
}

// ready lists the findings gate stops on, without any block clause.
func TestReadyListsTheFindingsBehindItsNo(t *testing.T) {
	bundle := writeReadyBundle(t, &config.RunState{
		BaseSHA: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Trusted: true, Resolved: resolveReadyCapture(t, nil, nil),
	})
	const head = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	write(t, filepath.Join(bundle, "record.json"), strings.ReplaceAll(`{"head":"HEAD",`+readyEvidence+`}`, "HEAD", head))
	write(t, filepath.Join(bundle, "findings.json"), `[{"sig":"1111111111111111111111111111111111111111","status":"open","kind":"inline",`+
		`"path":"notes.txt","line":2,"body":"The end is lost. Always.","severity":"important","verification":{"quote":"verified"}}]`)
	var human humanLines
	req := &readycore.Request{}
	req.ReadRequest = core.ReadRequest{
		Runtime: &core.Runtime{Commander: &readyCommander{head: head}, Progress: &human}, Repo: "acme/app", Pr: "5201",
	}
	if _, ref := readycore.Run(t.Context(), req); ref != nil {
		t.Fatal(ref)
	}
	for _, want := range []string{
		"  important  notes.txt:2  The end is lost. (11111111)",
		"not a real problem? verdict triage acme/app 5201 --sig 11111111 --status false-positive --rationale \"<why, 30 characters or more>\"",
	} {
		if n := len(slices.DeleteFunc(slices.Clone(human), func(line string) bool { return line != want })); n != 1 {
			t.Errorf("ready says %q %d time(s):\n%s", want, n, strings.Join(human, "\n"))
		}
	}
}

const readyEvidence = `"evidence":{"head":"HEAD","diff_sha256":"0000000000000000000000000000000000000000000000000000000000000000",` +
	`"receipts":{"total":0,"covered":0,"exempt":0,"complete":true},"spec":{"total":1,"covered":1,"min":80,"met":true},"insufficient":false}`

// ready says no to a review gate says no to, and lets the next review start.
func TestReadySaysNoWhereGateDoes(t *testing.T) {
	const (
		covered = `"coverage":{"percent":100,"attested":1,"total":1,"files":1,"exempt":0,"gaps":0}`
		met     = `"spec_checks":[{"item":"Pages start at 1","status":"met"}]`
	)
	receipt := func(parts ...string) string {
		return `{"head":"HEAD","recorded_at":"2026-01-01T00:00:00Z",` + strings.Join(parts, ",") + `}`
	}
	for _, tc := range []struct {
		name, findings, receipt, rec string
		kinds                        string
	}{
		{name: "a clean review", findings: "[]", receipt: receipt(readyEvidence, covered, met), rec: "review"},
		{
			name: "no evidence and no coverage is one blocker", findings: "[]", receipt: receipt(met),
			kinds: "review-insufficient", rec: "review",
		},
		{
			name: "a point is not met", findings: "[]", rec: "review", kinds: "spec-not-met",
			receipt: receipt(readyEvidence, covered, `"spec_checks":[{"item":"Pages start at 1","status":"unmet"}]`),
		},
		{
			name: "an open finding", rec: "review", kinds: "findings-open", receipt: receipt(readyEvidence, covered, met),
			findings: `[{"sig":"1111111111111111111111111111111111111111","status":"open","kind":"inline","severity":"important","verification":{"quote":"verified"}}]`,
		},
		{name: "the findings are gone", receipt: receipt(readyEvidence, covered, met), rec: "review", kinds: "review-insufficient"},
		{name: "the receipt is cut", findings: "[]", receipt: `{"head":"HE`, rec: "review", kinds: "review-insufficient"},
		{name: "a broken store", findings: "[{", receipt: receipt(readyEvidence, covered, met), rec: "wait", kinds: "store-unreadable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := readyWithReceipt(t, tc.findings, tc.receipt)
			kinds := blockerKinds(resp.Data.Blockers)
			if kinds != tc.kinds || resp.Ready != (tc.kinds == "") || resp.Data.Recommendation != tc.rec {
				t.Fatalf("ready = %v rec = %q blockers = %+v, want %q and %q",
					resp.Ready, resp.Data.Recommendation, resp.Data.Blockers, tc.kinds, tc.rec)
			}
		})
	}
}

func readyWithCrossReview(t *testing.T, review, verification string) *readycore.Response {
	t.Helper()
	resolved, rs := complianceResolved(t)
	const head = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const signature = "1fd35ceaaa1fc0a98e1486617b35249c646ee577"
	rs.Execution = &core.ExecutionReference{ID: "execution-A", Finders: 2}
	rs.Outcomes = []config.CheckObservation{{Check: "head-current", Group: resolved.Plan.Groups[0].ID, Head: head, Passed: true}}
	bundle := writeReadyBundle(t, rs)
	const diff = "diff --git a/notes.txt b/notes.txt\n--- a/notes.txt\n+++ b/notes.txt\n@@ -1 +1 @@\n-return safeValue\n+return unsafeValue\n"
	const plan = `{"checks":[{"sig":"` + signature + `","origin":"finder-1","checker":"finder-2"}]}`
	binding := fmt.Sprintf(`"schema_version":"2","execution_id":"execution-A","head_sha":"%s","diff_sha256":"%x","review_sha256":"%x","plan_sha256":"%x"`,
		head, sha256.Sum256([]byte(diff)), sha256.Sum256([]byte(review)), sha256.Sum256([]byte(plan)))
	mkdir(t, filepath.Join(bundle, "verification"))
	write(t, filepath.Join(bundle, "review.json"), review)
	write(t, filepath.Join(bundle, "full.diff"), diff)
	write(t, filepath.Join(bundle, "verification", "plan.json"), plan)
	if strings.Contains(review, "spec_checks") {
		write(t, filepath.Join(bundle, "context.json"), `[{"source":"issue-1","role":"spec"}]`)
	}
	write(t, filepath.Join(bundle, "launcher.json"), "{"+binding+`,"status":"complete"}`)
	write(t, filepath.Join(bundle, "verification", "verdicts.json"), "{"+binding+`,"results":[{"sig":"`+signature+`","checker":"finder-2","verdict":"confirmed","evidence":"The selected branch changes the return value.","quote":{"path":"notes.txt","side":"RIGHT","line":1,"text":"return unsafeValue"}}]}`)
	write(t, filepath.Join(bundle, "findings.json"), `[{"sig":"`+signature+`","status":"open","kind":"inline","severity":"important","verification":{"quote":"verified"`+verification+`}}]`)
	req := &readycore.Request{Check: true}
	req.ReadRequest = core.ReadRequest{
		Runtime: &core.Runtime{Commander: &readyCommander{head: head}}, Repo: "acme/app", Pr: "5201",
	}
	resp, ref := readycore.Run(t.Context(), req)
	if ref != nil {
		t.Fatal(ref)
	}
	return resp
}

var checkGateCommanders = map[string]struct {
	cmdr *readyCommander
	rec  string
}{
	"draft":          {&readyCommander{draft: true}, "wait"},
	"failing CI":     {&readyCommander{checks: `[{"bucket":"fail","name":"ci","state":"FAILURE"}]`}, "nudge-author"},
	"unreadable CI":  {&readyCommander{checksErr: true}, "wait"},
	"conflict":       {&readyCommander{mergeable: "CONFLICTING"}, "nudge-author"},
	"thin body":      {&readyCommander{body: "thin"}, "nudge-author"},
	"closed request": {&readyCommander{state: "CLOSED"}, "wait"},
}

func runReadyCheck(t *testing.T, repo *core.Config, cmdr *readyCommander) *readycore.Response {
	t.Helper()
	return runReady(t, repo, cmdr, true)
}

func runReady(t *testing.T, repo *core.Config, cmdr *readyCommander, check bool) *readycore.Response {
	t.Helper()
	writeReadyBundle(t, &config.RunState{
		BaseSHA: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Trusted: true,
		Resolved: resolveReadyCapture(t, repo, nil),
	})
	live := *cmdr
	live.head = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	req := &readycore.Request{Check: check}
	req.ReadRequest = core.ReadRequest{Runtime: &core.Runtime{Commander: &live}, Repo: "acme/app", Pr: "5201"}
	resp, ref := readycore.Run(t.Context(), req)
	if ref != nil {
		t.Fatalf("ready refusal: %v", ref)
	}
	return resp
}

func TestReadyCheckPassesWhenOnlyTheReviewIsOwed(t *testing.T) {
	repo := &core.Config{SchemaVersion: "1", Requirements: &core.ConfigRequirements{
		RequireChecks: []string{"head-current"},
	}}
	resp := runReadyCheck(t, repo, &readyCommander{})
	if resp.GateFailed {
		t.Fatalf("gateFailed with blockers %+v: the review that clears them never runs", resp.Data.Blockers)
	}
	if resp.Ready || !hasBlocker(resp.Data.Blockers, "compliance-pending") {
		t.Errorf("ready = %v blockers = %+v, want not ready with compliance-pending", resp.Ready, resp.Data.Blockers)
	}
	if resp.Data.Recommendation != "review" {
		t.Errorf("recommendation = %q, want review", resp.Data.Recommendation)
	}
}

func TestReadyCheckStillFailsWhatTheAuthorOrTheHostOwns(t *testing.T) {
	for name, tc := range checkGateCommanders {
		t.Run(name+"/alone", func(t *testing.T) {
			assertCheckGateFails(t, &core.Config{SchemaVersion: "1"}, tc.cmdr, tc.rec)
		})
		t.Run(name+"/beside compliance-pending", func(t *testing.T) {
			assertCheckGateFails(t, &core.Config{SchemaVersion: "1", Requirements: &core.ConfigRequirements{
				RequireChecks: []string{"head-current"},
			}}, tc.cmdr, tc.rec)
		})
	}
}

func assertCheckGateFails(t *testing.T, repo *core.Config, cmdr *readyCommander, rec string) {
	t.Helper()
	resp := runReadyCheck(t, repo, cmdr)
	if !resp.GateFailed || resp.Ready {
		t.Fatalf("gateFailed = %v ready = %v blockers = %+v, want a failed gate",
			resp.GateFailed, resp.Ready, resp.Data.Blockers)
	}
	if resp.Data.Recommendation != rec {
		t.Errorf("recommendation = %q, want %q", resp.Data.Recommendation, rec)
	}
}

func TestReadyAdvisoryNeverFailsTheGate(t *testing.T) {
	resp := runReady(t, &core.Config{SchemaVersion: "1"}, &readyCommander{draft: true}, false)
	if resp.GateFailed || resp.Ready {
		t.Fatalf("gateFailed = %v ready = %v, want an advisory answer that is not ready", resp.GateFailed, resp.Ready)
	}
}
