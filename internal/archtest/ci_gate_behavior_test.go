package archtest

import (
	"encoding/json"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

const ciGateStep = "Required lanes succeeded, advisory lanes reported"

type gateCase struct {
	name     string
	event    string
	full     string
	base     string
	results  map[string]string
	silent   []string
	wantLog  []string
	wantPass bool
}

func TestCICompleteGateBehavior(t *testing.T) {
	workflow := readCIWorkflow(t)
	gate := parseCIGate(t, workflow)
	script := gateStepScript(t, workflow)
	sh := posixShell(t)
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("jq not installed: the ci-complete gate is a jq program")
	}
	for _, tc := range gateCases() {
		t.Run(tc.name, func(t *testing.T) {
			runGateCase(t, script, sh, &gate, &tc)
		})
	}
}

func runGateCase(t *testing.T, script, sh string, gate *ciGate, tc *gateCase) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), sh, "-c", script)
	cmd.Env = append(os.Environ(), gateEnv(t, gate, tc)...)
	out, err := cmd.CombinedOutput()
	if passed := err == nil; passed != tc.wantPass {
		t.Fatalf("gate passed = %v, want %v\n%s", passed, tc.wantPass, out)
	}
	for _, want := range tc.wantLog {
		if !strings.Contains(string(out), want) {
			t.Errorf("gate output lost %q:\n%s", want, out)
		}
	}
}

func gateCases() []gateCase {
	canceled := map[string]string{
		"installers-macos": "canceled",
		"go-macos":         "canceled",
		"evals-macos":      "canceled",
	}
	skipped := map[string]string{
		"installers-macos": "skipped",
		"go-macos":         "skipped",
		"evals-macos":      "skipped",
	}
	return []gateCase{
		{
			name: "push with every lane green", event: "push", full: "true",
			wantPass: true,
			wantLog: []string{
				"required go-macos: success (macOS leg, a non-success result does not block on push)",
			},
		},
		{
			name: "push with the macOS legs canceled", event: "push", full: "true",
			results: canceled, wantPass: true,
			wantLog: []string{"required go-macos: canceled (macOS leg"},
		},
		{
			name: "push with a macOS leg failed", event: "push", full: "true",
			results: map[string]string{"go-macos": "failure"}, wantPass: true,
			wantLog: []string{"required go-macos: failure (macOS leg"},
		},
		{
			name:  "workflow_dispatch with a macOS leg canceled",
			event: "workflow_dispatch", full: "true",
			results: canceled, wantPass: true,
		},
		{
			name: "push with a macOS leg reporting nothing", event: "push", full: "true",
			silent:   []string{"go-macos"},
			wantPass: false,
			wantLog:  []string{"required but nothing: go-macos"},
		},
		{
			name: "push with a Linux lane canceled", event: "push", full: "true",
			results:  map[string]string{"go": "canceled"},
			wantPass: false,
			wantLog:  []string{"required but canceled: go"},
		},
		{
			name: "push with the advisory lane silent", event: "push", full: "true",
			silent:   []string{"fuzz"},
			wantPass: false,
			wantLog:  []string{"advisory but silent: fuzz"},
		},
		{
			name: "nightly with a macOS leg failed", event: "schedule", full: "true",
			results:  map[string]string{"evals-macos": "failure"},
			wantPass: false,
			wantLog:  []string{"required but failure: evals-macos"},
		},
		{
			name: "nightly with a macOS leg canceled", event: "schedule", full: "true",
			results: canceled, wantPass: false,
			wantLog: []string{"required but canceled: "},
		},
		{
			name: "nightly with every lane green", event: "schedule", full: "true",
			wantPass: true,
			wantLog:  []string{"required go-macos: success"},
		},
		{
			name:  "pull request with the macOS legs skipped",
			event: "pull_request", full: "true",
			results: skipped, wantPass: true,
			wantLog: []string{
				"required go-macos: skipped (macOS leg, not scheduled on a pull request)",
			},
		},
		{
			name:  "pull request with a macOS leg failed",
			event: "pull_request", full: "true",
			results:  map[string]string{"go-macos": "failure"},
			wantPass: false,
			wantLog:  []string{"required but failure: go-macos"},
		},
		{
			name:  "pull request on the docs-only fast path",
			event: "pull_request", full: "false", base: "skipped",
			results: map[string]string{
				"changes": "success", "format": "success", "docs": "success", "audit": "success",
			},
			wantPass: true,
		},
	}
}

func gateStepScript(t *testing.T, workflow string) string {
	t.Helper()
	lines := strings.Split(workflow, "\n")
	start := slices.Index(lines, "      - name: "+ciGateStep)
	if start < 0 {
		t.Fatalf("ci-complete has no %q step", ciGateStep)
	}
	run := slices.Index(lines[start:], "        run: |")
	if run < 0 {
		t.Fatalf("the %q step has no run block", ciGateStep)
	}
	var body []string
	for _, line := range lines[start+run+1:] {
		if line != "" && !strings.HasPrefix(line, "          ") {
			break
		}
		body = append(body, strings.TrimPrefix(line, "          "))
	}
	if strings.TrimSpace(strings.Join(body, "\n")) == "" {
		t.Fatalf("the %q step has an empty run block", ciGateStep)
	}
	return strings.Join(body, "\n")
}

func gateEnv(t *testing.T, gate *ciGate, tc *gateCase) []string {
	t.Helper()
	base := tc.base
	if base == "" {
		base = "success"
	}
	needs := make(map[string]map[string]string, len(gate.needs))
	for _, lane := range gate.needs {
		result, ok := tc.results[lane]
		if !ok {
			result = base
		}
		if slices.Contains(tc.silent, lane) {
			needs[lane] = map[string]string{}
			continue
		}
		needs[lane] = map[string]string{"result": result}
	}
	raw, err := json.Marshal(needs)
	if err != nil {
		t.Fatalf("render needs: %v", err)
	}
	return []string{
		"NEEDS=" + string(raw),
		"FULL=" + tc.full,
		"EVENT=" + tc.event,
		"REQUIRED_JOBS=" + strings.Join(gate.required, " "),
		"MACOS_JOBS=" + strings.Join(gate.macOS, " "),
		"MACOS_ADVISORY_EVENTS=" + strings.Join(gate.advisoryEvents, " "),
		"ADVISORY_JOBS=" + strings.Join(gate.advisory, " "),
	}
}
