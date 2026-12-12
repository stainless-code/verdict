package archtest

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const fuzzCondition = "    if: needs.changes.outputs.full == 'true' && github.event_name == 'schedule'"

var fuzzTargetDecl = regexp.MustCompile(`^func (Fuzz\w+)\(f \*testing\.F\) \{`)

var fuzzEntry = regexp.MustCompile(`^\t(\./\S+):(Fuzz\w+)(?: \\)?$`)

func TestCIFuzzLane(t *testing.T) {
	t.Parallel()
	workflow := readCIWorkflow(t)
	jobs := workflowJobs(t, "ci.yml", workflow)
	block, ok := jobs["fuzz"]
	if !ok {
		t.Fatal("ci.yml has no fuzz job: nothing would run the targets in the tree")
	}
	joined := strings.Join(block, "\n")
	if !strings.Contains(joined, fuzzCondition) {
		t.Errorf("fuzz lost %q: a pull request would pay for the nightly run", strings.TrimSpace(fuzzCondition))
	}
	if !strings.Contains(joined, "run: make fuzz") {
		t.Error("fuzz no longer runs `make fuzz`: its target list would drift from the suite")
	}
	gate := parseCIGate(t, workflow)
	if slices.Contains(gate.required, "fuzz") {
		t.Error("fuzz is a required lane: it skips on every pull request, so the gate would hold every PR shut")
	}
	if !slices.Contains(gate.advisory, "fuzz") {
		t.Errorf("fuzz is undeclared in ADVISORY_JOBS (advisory = %v): a failing nightly run would fail ci-complete", gate.advisory)
	}
}

func TestFuzzTargetsAreAllInTheLane(t *testing.T) {
	t.Parallel()
	root := moduleRoot(t)
	compareFuzzTargets(t, fuzzTargetsInTree(t, root), fuzzTargetsInMakefile(t, root))
}

func compareFuzzTargets(t *testing.T, tree, lane map[string]string) {
	t.Helper()
	reportUntestedTargets(t, tree, lane)
	reportUnbackedEntries(t, tree, lane)
}

func reportUntestedTargets(t *testing.T, tree, lane map[string]string) {
	t.Helper()
	for name, dir := range tree {
		got, ok := lane[name]
		switch {
		case !ok:
			t.Errorf("%s in %s is missing from Makefile FUZZ_TARGETS: it never fuzzes", name, dir)
		case got != dir:
			t.Errorf("Makefile runs %s in %s, but the tree declares it in %s", name, got, dir)
		}
	}
}

func reportUnbackedEntries(t *testing.T, tree, lane map[string]string) {
	t.Helper()
	for name, dir := range lane {
		if _, ok := tree[name]; !ok {
			t.Errorf("Makefile FUZZ_TARGETS names %s in %s, which the tree does not declare", name, dir)
		}
	}
}

func fuzzTargetsInTree(t *testing.T, root string) map[string]string {
	t.Helper()
	targets := make(map[string]string)
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		return recordFuzzDecls(root, path, d, walkErr, targets)
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	if len(targets) == 0 {
		t.Fatal("no fuzz target found in the tree: the scan, not the list, is what broke")
	}
	return targets
}

func recordFuzzDecls(root, path string, d fs.DirEntry, walkErr error, targets map[string]string) error {
	if walkErr != nil {
		return walkErr
	}
	if d.IsDir() {
		if skipFuzzDir(root, path, d.Name()) {
			return fs.SkipDir
		}
		return nil
	}
	if !strings.HasSuffix(path, "_test.go") {
		return nil
	}
	return recordFuzzFile(root, path, targets)
}

func recordFuzzFile(root, path string, targets map[string]string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	pkg, err := filepath.Rel(root, filepath.Dir(path))
	if err != nil {
		return err
	}
	for _, name := range fuzzDecls(raw) {
		targets[name] = "./" + filepath.ToSlash(pkg)
	}
	return nil
}

func skipFuzzDir(root, path, name string) bool {
	return path != root && (strings.HasPrefix(name, ".") || name == "node_modules" || name == "testdata")
}

func fuzzDecls(raw []byte) []string {
	var names []string
	for line := range strings.SplitSeq(string(raw), "\n") {
		if m := fuzzTargetDecl.FindStringSubmatch(line); m != nil {
			names = append(names, m[1])
		}
	}
	return names
}

func fuzzTargetsInMakefile(t *testing.T, root string) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	lane := make(map[string]string)
	for line := range strings.SplitSeq(string(raw), "\n") {
		m := fuzzEntry.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		if prev, dup := lane[m[2]]; dup {
			t.Fatalf("Makefile FUZZ_TARGETS lists %s twice (%s and %s)", m[2], prev, m[1])
		}
		lane[m[2]] = m[1]
	}
	if len(lane) == 0 {
		t.Fatal("Makefile FUZZ_TARGETS is empty or unparseable: make fuzz runs nothing")
	}
	return lane
}
