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

// readyCommander answers the three live reads ready performs.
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

// writeReadyBundle writes the PR bundle and the typed capture for one run.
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

// complianceResolved builds a genuine resolution carrying one critical
// security clause and the head-current required check.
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

// TestReadyCapturedComplianceBlocks proves ready reflects captured policy in
// its boolean and blockers: a pending required check and an open critical
// finding block readiness, and --check fails.
func TestReadyCapturedComplianceBlocks(t *testing.T) {
	_, rs := complianceResolved(t)
	bundle := writeReadyBundle(t, rs)
	write(t, filepath.Join(bundle, "findings.json"), `[`+securityFinding+`]`)
	req := &readycore.Request{Check: true}
	req.ReadRequest = core.ReadRequest{
		Runtime: &core.Runtime{Commander: &readyCommander{head: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}},
		Repo:    "acme/app", Pr: "5201",
	}
	resp, ref := readycore.Run(context.Background(), req)
	if ref != nil {
		t.Fatalf("ready refusal: %v", ref)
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

// TestReadySatisfiedCaptureStaysReady proves a fully observed capture with no
// blocking finding stays ready and --check does not fail.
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

// TestReadyUnverifiedFindingIsNoComplianceBlocker proves R4: a stored finding
// whose quote does not verify never becomes a readiness blocker, the same rule
// that keeps it out of a post's compliance gate.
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

// unverifiedSecurityFinding is the same finding with the standing the evidence
// pass stamps when it cannot verify the quote.
const unverifiedSecurityFinding = `{"kind":"inline","path":"notes.txt","side":"RIGHT","line":2,` +
	`"anchored":true,"body":"Body.","suggestion":null,"inBounds":true,"rigor":"walked",` +
	`"severity":"critical","category":"security","sig":"d111111111111111111111111111111111111111","sig_version":"1",` +
	`"verification":{"quote":"unverified"},` +
	`"firstSeen":"aaaaaaa","lastSeen":"aaaaaaa","status":"open","rationale":"","history":[]}`

// securityFinding is the open critical finding the captured clauses block. It
// carries the verified quote standing record stamps, because readiness reads
// the same verified view a post does: an unverified finding is refused at the
// approval decision, never as a compliance blocker.
const securityFinding = `{"kind":"inline","path":"notes.txt","side":"RIGHT","line":2,` +
	`"anchored":true,"body":"Body.","suggestion":null,"inBounds":true,"rigor":"walked",` +
	`"severity":"critical","category":"security","sig":"c111111111111111111111111111111111111111","sig_version":"1",` +
	`"verification":{"quote":"verified"},` +
	`"firstSeen":"aaaaaaa","lastSeen":"aaaaaaa","status":"open","rationale":"","history":[]}`

// resolveReadyCapture resolves one repository configuration over notes.txt.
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

// readyWithCapture runs ready over a real captured run with no findings.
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

// readyOverStore runs ready on a freshly fetched bundle whose captured policy
// states one block clause and no required check; seed writes the findings
// store, or leaves it absent as a bundle nothing has reviewed does.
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

// TestReadyUnreviewedBundleIsNotBlocked proves a bundle with no findings store
// yet reads as not reviewed: nothing to nudge the author about.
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

// TestReadyUnreadableStoreBlocksWithItsRefusal proves a store that exists but
// cannot be read fails closed and names its own refusal, not the capture's.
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

// assertStoreBlocks holds resp to one blocker that carries the store's own
// refusal, and to a failed gate: record and post refuse the same store, so a
// review spent on it could never be recorded.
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

// TestReadyUnverifiedCaptureLeavesTheGateOpen proves the other half of the
// unknown: a capture that no longer verifies (here, run.json deleted from its
// snapshot) is compliance-unknown, which the fetch before the review redoes,
// so --check passes and the recommendation stays review.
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

// TestReadyDeepGroupWithoutReceiptBlocks proves a deep-only group is required
// work: readiness fails with a profile-work blocker instead of passing.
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

// TestReadyRecommendsWhoeverOwnsTheBlockers proves a PR held back only by work
// the review itself still owes asks for the review, and one blocker the author
// owns turns that into a nudge. Neither reads as ready.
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

// assertRecommendation runs ready on a never-reviewed bundle captured under
// repo and holds it to exactly the blocker kinds and the advice named.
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

// TestReadyPrivacyConflictBlocks proves withheld required review blocks ready.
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

func TestReadyWithholdsOnPriorPanelRefutation(t *testing.T) {
	resolved, rs := complianceResolved(t)
	const head = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const signature = "1fd35ceaaa1fc0a98e1486617b35249c646ee577"
	rs.Execution = &core.ExecutionReference{ID: "execution-A", Finders: 2}
	rs.Outcomes = []config.CheckObservation{{Check: "head-current", Group: resolved.Plan.Groups[0].ID, Head: head, Passed: true}}
	bundle := writeReadyBundle(t, rs)
	const review = `{"schema_version":"2","execution":{"id":"execution-A","finders":2},"findings":[{"path":"notes.txt","line":1,"side":"RIGHT","severity":"important","claim":"Unhandled await error path here.","quote":"return unsafeValue","confidence":"high"}]}`
	const diff = "diff --git a/notes.txt b/notes.txt\n--- a/notes.txt\n+++ b/notes.txt\n@@ -1 +1 @@\n-return safeValue\n+return unsafeValue\n"
	const plan = `{"checks":[{"sig":"` + signature + `","origin":"finder-1","checker":"finder-2"}]}`
	binding := fmt.Sprintf(`"schema_version":"2","execution_id":"execution-A","head_sha":"%s","diff_sha256":"%x","review_sha256":"%x","plan_sha256":"%x"`,
		head, sha256.Sum256([]byte(diff)), sha256.Sum256([]byte(review)), sha256.Sum256([]byte(plan)))
	mkdir(t, filepath.Join(bundle, "verification"))
	write(t, filepath.Join(bundle, "review.json"), review)
	write(t, filepath.Join(bundle, "full.diff"), diff)
	write(t, filepath.Join(bundle, "verification", "plan.json"), plan)
	write(t, filepath.Join(bundle, "launcher.json"), "{"+binding+`,"status":"complete"}`)
	write(t, filepath.Join(bundle, "verification", "verdicts.json"), "{"+binding+`,"results":[{"sig":"`+signature+`","checker":"finder-2","verdict":"confirmed","evidence":"The selected branch changes the return value.","quote":{"path":"notes.txt","side":"RIGHT","line":1,"text":"return unsafeValue"}}]}`)
	write(t, filepath.Join(bundle, "findings.json"), `[{"sig":"`+signature+`","status":"open","kind":"inline","severity":"important","verification":{"quote":"verified","panel":[{"model":"finder-2","verdict":"refuted","evidence":"Earlier live dispute."}]}}]`)
	req := &readycore.Request{Check: true}
	req.ReadRequest = core.ReadRequest{
		Runtime: &core.Runtime{Commander: &readyCommander{head: head}}, Repo: "acme/app", Pr: "5201",
	}
	resp, ref := readycore.Run(t.Context(), req)
	if ref != nil {
		t.Fatal(ref)
	}
	if resp.Ready || resp.GateFailed || !slices.ContainsFunc(resp.Data.Blockers, func(b readycore.Blocker) bool { return b.Kind == "review-insufficient" }) {
		t.Fatalf("prior refutation ready = %v gateFailed = %v, blockers = %+v", resp.Ready, resp.GateFailed, resp.Data.Blockers)
	}
	if resp.Data.Recommendation != "review" {
		t.Errorf("recommendation = %q, want review: the cross checks are the review's own work", resp.Data.Recommendation)
	}
}

// checkGateCommanders are the live states an author, or nobody, can clear:
// each must fail the --check gate whether or not the review owes work.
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

// runReadyCheck runs ready --check over a fresh bundle captured under repo.
func runReadyCheck(t *testing.T, repo *core.Config, cmdr *readyCommander) *readycore.Response {
	t.Helper()
	return runReady(t, repo, cmdr, true)
}

// runReady runs ready, gated or advisory, over a fresh bundle captured
// under repo.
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

// TestReadyCheckPassesWhenOnlyTheReviewIsOwed proves the gate follows the
// recommendation: a fresh bundle that requires head-current has no check
// outcome yet, which only the review can supply, so it must reach the review
// rather than fail the step that guards it. The full answer stays in `ready`.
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

// TestReadyCheckStillFailsWhatTheAuthorOrTheHostOwns proves the other
// direction: each of these keeps the gate failed, alone and beside the pending
// check the review owes.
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

// assertCheckGateFails holds one --check run to a failed gate and the
// recommendation that explains it.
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

// TestReadyAdvisoryNeverFailsTheGate proves the gate belongs to --check: a
// draft pull request is not ready, and the plain run still reports success.
func TestReadyAdvisoryNeverFailsTheGate(t *testing.T) {
	resp := runReady(t, &core.Config{SchemaVersion: "1"}, &readyCommander{draft: true}, false)
	if resp.GateFailed || resp.Ready {
		t.Fatalf("gateFailed = %v ready = %v, want an advisory answer that is not ready", resp.GateFailed, resp.Ready)
	}
}
