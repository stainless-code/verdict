package archtest

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type ciGate struct {
	jobs           []string
	needs          []string
	required       []string
	macOS          []string
	advisoryEvents []string
	advisory       []string
}

func TestCICompleteGateDeclaration(t *testing.T) {
	root := moduleRoot(t)
	path := filepath.Join(root, ".github", "workflows", "ci.yml")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	gate := parseCIGate(t, string(raw))
	checkGateCoverage(t, &gate)
	checkGateLanes(t, &gate)
	checkGateWiring(t, string(raw))
}

func checkGateCoverage(t *testing.T, gate *ciGate) {
	t.Helper()
	if missing := diff(gate.jobs, gate.needs); len(missing) != 0 {
		t.Errorf("jobs missing from ci-complete needs (an unlisted job is silently optional): %v", missing)
	}
	if extra := diff(gate.needs, gate.jobs); len(extra) != 0 {
		t.Errorf("ci-complete needs lists unknown jobs: %v", extra)
	}
	declared := union(gate.required, gate.advisory)
	if missing := diff(declared, gate.needs); len(missing) != 0 {
		t.Errorf("declared lanes absent from needs (the gate could not see them): %v", missing)
	}
	if extra := diff(gate.needs, declared); len(extra) != 0 {
		t.Errorf("needs jobs with no required/advisory lane: %v", extra)
	}
}

func checkGateLanes(t *testing.T, gate *ciGate) {
	t.Helper()
	if len(gate.required) == 0 {
		t.Fatal("REQUIRED_JOBS is empty: the gate would pass with no merge blocker")
	}
	checkNoLaneDeclaredTwice(t, gate)
	if !slices.Contains(gate.required, "go-windows") {
		t.Errorf("go-windows is not required any more (required = %v)", gate.required)
	}
	checkMacOSLanesAreRequired(t, gate)
}

func checkNoLaneDeclaredTwice(t *testing.T, gate *ciGate) {
	t.Helper()
	for _, job := range union(gate.required, gate.advisory) {
		if slices.Contains(gate.required, job) && slices.Contains(gate.advisory, job) {
			t.Errorf("%s is both required and advisory", job)
		}
	}
}

func checkMacOSLanesAreRequired(t *testing.T, gate *ciGate) {
	t.Helper()
	if len(gate.macOS) == 0 {
		t.Fatal("MACOS_JOBS is empty: the gate would reject the macOS skip on every PR")
	}
	for _, job := range gate.macOS {
		if !slices.Contains(gate.required, job) {
			t.Errorf("%s is a macOS lane but not required (required = %v)", job, gate.required)
		}
		if !slices.Contains(gate.jobs, job) {
			t.Errorf("MACOS_JOBS names %s, which is no job in this workflow", job)
		}
	}
}

func checkGateWiring(t *testing.T, workflow string) {
	t.Helper()
	for _, want := range []string{
		"$REQUIRED_JOBS", "$MACOS_JOBS", "$MACOS_ADVISORY_EVENTS", "$EVENT",
		"EVENT: ${{ github.event_name }}",
	} {
		if !strings.Contains(workflow, want) {
			t.Errorf("workflow no longer reads %s", want)
		}
	}
}

func parseCIGate(t *testing.T, workflow string) ciGate {
	t.Helper()
	lines := strings.Split(workflow, "\n")
	start, end := ciCompleteSpan(t, lines)
	block := lines[start:end]
	return ciGate{
		jobs:           jobIDs(lines),
		needs:          parseNeeds(t, block),
		required:       parseDeclared(t, block, "REQUIRED_JOBS"),
		macOS:          parseDeclared(t, block, "MACOS_JOBS"),
		advisoryEvents: parseDeclared(t, block, "MACOS_ADVISORY_EVENTS"),
		advisory:       parseDeclared(t, block, "ADVISORY_JOBS"),
	}
}

func jobIDs(lines []string) []string {
	start := slices.Index(lines, "jobs:")
	if start < 0 {
		return nil
	}
	var out []string
	for _, line := range lines[start+1:] {
		if endsJobsSection(line) {
			break
		}
		if name, ok := jobID(line); ok && name != "ci-complete" {
			out = append(out, name)
		}
	}
	return out
}

func endsJobsSection(line string) bool {
	return !strings.HasPrefix(line, " ") && strings.TrimSpace(line) != ""
}

func ciCompleteSpan(t *testing.T, lines []string) (int, int) {
	t.Helper()
	start := slices.IndexFunc(lines, func(line string) bool {
		name, ok := jobID(line)
		return ok && name == "ci-complete"
	})
	if start < 0 {
		t.Fatal("no ci-complete job in the workflow")
	}
	for i := start + 1; i < len(lines); i++ {
		if _, ok := jobID(lines[i]); ok {
			return start, i
		}
	}
	return start, len(lines)
}

func jobID(line string) (string, bool) {
	rest, ok := strings.CutPrefix(line, "  ")
	if !ok || strings.HasPrefix(rest, " ") {
		return "", false
	}
	name, ok := strings.CutSuffix(rest, ":")
	if !ok || name == "" || strings.ContainsAny(name, " #:\"'") {
		return "", false
	}
	return name, true
}

const needsEnd = "      ]"

func parseNeeds(t *testing.T, block []string) []string {
	t.Helper()
	for i, line := range block {
		if strings.TrimSpace(line) == "needs:" {
			return needsTokens(t, block[i+1:])
		}
	}
	t.Fatal("ci-complete has no needs block")
	return nil
}

func needsTokens(t *testing.T, list []string) []string {
	t.Helper()
	var out []string
	for _, line := range list {
		if line == needsEnd {
			return out
		}
		out = append(out, bareNames(line)...)
	}
	t.Fatal("ci-complete needs list is unterminated")
	return nil
}

func parseDeclared(t *testing.T, block []string, key string) []string {
	t.Helper()
	for _, line := range block {
		value, ok := strings.CutPrefix(strings.TrimSpace(line), key+":")
		if !ok {
			continue
		}
		return bareNames(strings.Trim(strings.TrimSpace(value), `"'`))
	}
	t.Fatalf("ci-complete declares no %s", key)
	return nil
}

func bareNames(line string) []string {
	var out []string
	for field := range strings.FieldsSeq(line) {
		if field = strings.Trim(field, `",`); field != "" && field != "[" && field != "]" {
			out = append(out, field)
		}
	}
	return out
}

func diff(want, have []string) []string {
	var out []string
	for _, entry := range want {
		if !slices.Contains(have, entry) {
			out = append(out, entry)
		}
	}
	return out
}

func union(a, b []string) []string {
	out := slices.Clone(a)
	for _, entry := range b {
		if !slices.Contains(out, entry) {
			out = append(out, entry)
		}
	}
	return out
}
