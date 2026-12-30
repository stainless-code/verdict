package report

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/cli"
	"github.com/stainless-code/verdict/internal/gate"
)

const depHead = testRiskHeadSHA

func TestGatingFlagsAreNotReportFlags(t *testing.T) {
	for _, args := range [][]string{
		{"--check", "high"},
		{"--completeness"},
		{"--max-risk", "medium"},
		{"--live", "strict"},
	} {
		t.Run(args[0], func(t *testing.T) { assertUnknownReportFlag(t, args) })
	}
}

func assertUnknownReportFlag(t *testing.T, args []string) {
	t.Helper()
	t.Chdir(t.TempDir())
	var out, diag bytes.Buffer
	r := &cli.Runner{Out: &out, Human: &out, Diag: &diag, Cmd: "report"}
	code := Run(context.Background(), r, args, Request{Repo: "acme/app", Pr: "7"})
	if code != cli.ExitUsage {
		t.Fatalf("exit = %d, want %d; stderr=%q", code, cli.ExitUsage, diag.String())
	}
	if out.Len() != 0 {
		t.Errorf("a usage refusal printed on stdout: %q", out.String())
	}
	if want := "unknown flag '" + args[0] + "' for report"; !strings.Contains(diag.String(), want) {
		t.Errorf("stderr = %q, want it to contain %q", diag.String(), want)
	}
}

func depFinding(severity, category string) string {
	return `{"kind":"inline","path":"notes.txt","side":"RIGHT","line":2,"anchored":true,` +
		`"body":"Alias fixture body.","suggestion":null,"inBounds":true,"rigor":"walked",` +
		`"severity":"` + severity + `","category":"` + category + `","sig":"` + strings.Repeat("2", 40) + `",` +
		`"sig_version":"1","firstSeen":"aaaaaaa","lastSeen":"aaaaaaa","status":"open","rationale":"","history":[]}`
}

func TestRemovedFlagsGateEquivalents(t *testing.T) {
	post := `{"head":"` + depHead + `","coverage":{"gaps":0},"risk":{"level":"low","rationale":"Isolated.","assessed_head":"` + depHead + `"},` + passingEvidence() + `}`
	postHigh := strings.Replace(post, `"level":"low"`, `"level":"high"`, 1)
	critical := "[" + depFinding("critical", "security") + "]"
	tests := []equivCase{
		{
			name: "check-fails-on-an-open-critical", oldReport: "report --check critical", findings: critical, post: post,
			gateArgs: []string{"--max-severity", "critical", "--coverage", "warn", "--live", "skip"},
			wantExit: cli.ExitRefused, wantStatus: map[string]string{"findings": "fail", "spec": "pass", "evidence": "pass"},
		},
		{
			name: "check-passes-below-the-tier", oldReport: "report --check critical", post: post,
			findings: "[" + depFinding("informational", "style") + "]",
			gateArgs: []string{"--max-severity", "critical", "--coverage", "warn", "--live", "skip"},
			wantExit: cli.ExitOK, wantStatus: map[string]string{"findings": "pass"},
		},
		{
			name: "check-with-category-narrows-the-class", oldReport: "report --check critical --category style", findings: critical, post: post,
			gateArgs: []string{"--max-severity", "critical", "--category", "style", "--coverage", "warn", "--live", "skip"},
			wantExit: cli.ExitOK, wantStatus: map[string]string{"findings": "pass"},
		},
		{
			name: "completeness-passes-on-a-matching-post", oldReport: "report --completeness", findings: "[]", post: post,
			gateArgs: []string{"--require-head", "--coverage", "warn", "--live", "skip"},
			wantExit: cli.ExitOK, wantStatus: map[string]string{"head": "pass"},
		},
		{
			name: "completeness-fails-on-a-stale-post", oldReport: "report --completeness", findings: "[]",
			post:     `{"head":"` + strings.Repeat("c", 40) + `"}`,
			gateArgs: []string{"--require-head", "--coverage", "warn", "--live", "skip"},
			wantExit: cli.ExitRefused, wantStatus: map[string]string{"head": "fail"},
		},
		{
			name: "check-and-completeness-compose", oldReport: "report --check critical --completeness --live skip", findings: critical, post: post,
			gateArgs: []string{"--max-severity", "critical", "--require-head", "--coverage", "warn", "--live", "skip"},
			wantExit: cli.ExitRefused, wantStatus: map[string]string{"findings": "fail", "head": "pass"},
		},
		{
			name: "live-strict-rides-the-check", oldReport: "report --live strict --check important", findings: "[]", post: post,
			gateArgs: []string{"--max-severity", "important", "--coverage", "warn", "--live", "strict"},
			wantExit: cli.ExitOK, wantStatus: map[string]string{"findings": "pass"},
		},
		{
			name: "max-risk-passes-at-the-claim", oldReport: "report --max-risk low", findings: "[]", post: post,
			gateArgs: []string{"--max-risk", "low", "--coverage", "warn", "--live", "skip"},
			wantExit: cli.ExitOK, wantStatus: map[string]string{"risk": "pass"},
		},
		{
			name: "max-risk-fails-over-the-claim", oldReport: "report --max-risk medium", findings: "[]", post: postHigh,
			gateArgs: []string{"--max-risk", "medium", "--coverage", "warn", "--live", "skip"},
			wantExit: cli.ExitRefused, wantStatus: map[string]string{"risk": "fail"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { assertEquivalent(t, &tc) })
	}
}

type equivCase struct {
	wantStatus map[string]string
	name       string
	oldReport  string
	findings   string
	post       string
	gateArgs   []string
	wantExit   int
}

type gateEnvelope struct {
	Data struct {
		Dimensions []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"dimensions"`
		Passed bool `json:"passed"`
	} `json:"data"`
}

func assertEquivalent(t *testing.T, tc *equivCase) {
	t.Helper()
	setupRiskCLIBundle(t, tc.post)
	findings := filepath.Join(".verdict", "state", "local-risk-cli", "findings.json")
	if err := os.WriteFile(findings, []byte(tc.findings), 0o644); err != nil {
		t.Fatal(err)
	}
	bundle := bundleFor(t, tc.gateArgs)
	var out, diag bytes.Buffer
	r := cli.NewRunner("gate", "acme/app", bundle, &out, &diag, func(string) string { return "" })
	r.Effective = cli.Defaults()
	r.JSONMode = true
	r.RouteHuman()
	code := gate.Run(context.Background(), r, tc.gateArgs, Request{Repo: "acme/app", Pr: bundle})
	if code != tc.wantExit {
		t.Fatalf("%s as gate %v: exit = %d, want %d\nstdout: %s\nstderr: %s",
			tc.oldReport, tc.gateArgs, code, tc.wantExit, out.String(), diag.String())
	}
	env := decodeGate(t, out.Bytes())
	if env.Data.Passed != (tc.wantExit == cli.ExitOK) {
		t.Errorf("passed = %v for exit %d", env.Data.Passed, code)
	}
	got := map[string]string{}
	for _, d := range env.Data.Dimensions {
		got[d.ID] = d.Status
	}
	for id, want := range tc.wantStatus {
		if got[id] != want {
			t.Errorf("dimension %s = %q, want %q (all: %v)", id, got[id], want, got)
		}
	}
}

// bundleFor makes a pull request of the bundle where the gate asks for a
// completed post, because a local review has none.
func bundleFor(t *testing.T, gateArgs []string) string {
	t.Helper()
	const bundle = "local-risk-cli"
	if !slices.Contains(gateArgs, "--require-head") {
		return bundle
	}
	state := filepath.Join(".verdict", "state")
	if err := os.Rename(filepath.Join(state, bundle), filepath.Join(state, "7")); err != nil {
		t.Fatal(err)
	}
	meta := `{"state":"OPEN","headRefOid":"` + depHead + `","baseRefOid":"` + strings.Repeat("b", 40) + `"}`
	if err := os.WriteFile(filepath.Join(state, "7", "PR.json"), []byte(meta), 0o644); err != nil {
		t.Fatal(err)
	}
	return "7"
}

func decodeGate(t *testing.T, raw []byte) gateEnvelope {
	t.Helper()
	var env gateEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("gate stdout is not one envelope: %v\n%s", err, raw)
	}
	return env
}
