// Package archtest holds repository-wide architecture guards. The tests read
// the package graph with `go list` and fail when a layering boundary is
// crossed; they build no production code.
package archtest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const modulePath = "github.com/stainless-code/verdict/"

var forbiddenDeps = []string{
	"internal/cli",
	"internal/acp",
	"internal/lsp",
	"internal/dashboard",
	"internal/drain",
	"internal/extension",
	"internal/mcp",
	"internal/schemagen",
	"internal/golden",
	"internal/readgolden",
	"cmd/verdict",
	"internal/report",
	"internal/record",
	"internal/fetch",
	"internal/verify",
	"internal/triage",
	"internal/adopt",
	"internal/ingest",
	"internal/fix",
	"internal/gate",
	"internal/learn",
	"internal/pack",
	"internal/ready",
	"internal/prwait",
	"internal/threads",
	"internal/trend",
	"internal/risk",
	"internal/handoff",
	"internal/panel",
	"internal/calibrate",
	"internal/index",
	"internal/journal",
	"internal/doctor",
	"internal/checktree",
	"internal/scaffold",
	"internal/run",
	"internal/demo",
	"internal/loop",
	"internal/backtest",
	"internal/serve",
}

var facadeAllowedDeps = map[string]bool{
	"internal/codeplace":       true,
	"":                         true,
	"internal/agentcatalog":    true,
	"internal/argvshape":       true,
	"internal/atomic":          true,
	"internal/azure":           true,
	"internal/bitbucket":       true,
	"internal/brief":           true,
	"internal/config":          true,
	"internal/controls":        true,
	"internal/contenttree":     true,
	"internal/exclude":         true,
	"internal/core":            true,
	"internal/core/adopt":      true,
	"internal/core/approval":   true,
	"internal/core/budget":     true,
	"internal/core/calibrate":  true,
	"internal/core/checktree":  true,
	"internal/core/corpus":     true,
	"internal/core/coverage":   true,
	"internal/core/doctor":     true,
	"internal/core/exec":       true,
	"internal/core/extension":  true,
	"internal/core/fetch":      true,
	"internal/core/fix":        true,
	"internal/core/handoff":    true,
	"internal/core/init":       true,
	"internal/core/index":      true,
	"internal/core/ingest":     true,
	"internal/core/journal":    true,
	"internal/core/learn":      true,
	"internal/core/pack":       true,
	"internal/core/monthspend": true,
	"internal/core/panel":      true,
	"internal/core/post":       true,
	"internal/core/ready":      true,
	"internal/core/recipe":     true,
	"internal/core/record":     true,
	"internal/core/report":     true,
	"internal/core/reviewdoc":  true,
	"internal/core/risk":       true,
	"internal/core/threads":    true,
	"internal/core/trend":      true,
	"internal/core/triage":     true,
	"internal/core/verify":     true,
	"internal/childenv":        true,
	"internal/curlauth":        true,
	"internal/diagram":         true,
	"internal/envsecret":       true,
	"internal/evidence":        true,
	"internal/fence":           true,
	"internal/forgejo":         true,
	"internal/gitcmd":          true,
	"internal/gitsource":       true,
	"internal/hostsandbox":     true,
	"internal/hunks":           true,
	"internal/identity":        true,
	"internal/incident":        true,
	"internal/spend":           true,
	"internal/jq":              true,
	"internal/kb":              true,
	"internal/noblock":         true,
	"internal/overrides":       true,
	"internal/provenance":      true,
	"internal/readcommon":      true,
	"internal/repro":           true,
	"internal/reviewstate":     true,
	"internal/secretfiles":     true,
	"internal/retry":           true,
	"internal/reverts":         true,
	"internal/sarif":           true,
	"internal/schemacheck":     true,
	"internal/shellquote":      true,
	"internal/sig":             true,
	"internal/storelock":       true,
	"internal/storepath":       true,
	"internal/strictjson":      true,
	"internal/trigger":         true,
	"internal/untrusted":       true,
	"internal/validation":      true,
	"pkg/verdict":              true,
}

const confinementRule = "internal/storepath"

var leafHelpers = []string{
	"internal/exclude", "internal/gitcmd", "internal/gitsource", "internal/noblock", "internal/shellquote", "internal/storelock", "internal/storepath", "internal/strictjson",
}

var coreSubpackages = []string{
	"adopt", "approval", "backtest", "budget", "calibrate", "checktree", "corpus", "corpus/corpustest", "coverage", "demo", "doctor", "drain", "exec",
	"extension", "fetch", "fix", "handoff", "index", "ingest", "init", "journal", "learn", "loop", "monthspend", "pack", "panel", "post", "quality", "query", "ready", "recipe",
	"record", "repair", "report", "reviewdoc", "reviewflow", "risk", "run", "skill", "threads", "trend", "triage", "upgrade", "verify",
}

var readcommonDeniedCoreDeps = func() []string {
	deny := make([]string, 0, len(coreSubpackages))
	for _, name := range coreSubpackages {
		if name != "exec" {
			deny = append(deny, "internal/core/"+name)
		}
	}
	return deny
}()

type boundary struct {
	allow   map[string]bool
	name    string
	pattern string
	deny    []string
}

var boundaries = []boundary{
	{
		name:    "core",
		pattern: "./internal/core/...",
		deny:    forbiddenDeps,
	},
	{
		name:    "mcp",
		pattern: "./internal/mcp",
		deny:    forbiddenDeps,
	},
	{
		name:    "acp",
		pattern: "./internal/acp",
		deny:    forbiddenDeps,
	},
	{
		name:    "lsp",
		pattern: "./internal/lsp",
		deny:    forbiddenDeps,
	},
	{
		name:    "core root",
		pattern: "./internal/core",
		deny:    []string{"internal/readcommon"},
	},
	{
		name:    "readcommon",
		pattern: "./internal/readcommon",
		deny:    readcommonDeniedCoreDeps,
	},
	{
		name:    "facade",
		pattern: "./pkg/verdict",
		allow:   facadeAllowedDeps,
	},
}

type listedPackage struct {
	ImportPath string   `json:"ImportPath"`
	Deps       []string `json:"Deps"`
}

func TestImportBoundaries(t *testing.T) {
	repo := loadRepoGraph(t)
	for _, b := range boundaries {
		t.Run(b.name, func(t *testing.T) {
			b.check(t, repo)
		})
	}
	t.Run("core coverage", func(t *testing.T) {
		checkCoreCoverage(t, repo)
	})
	t.Run("verb adapter coverage", func(t *testing.T) {
		checkVerbAdapterCoverage(t, repo)
	})
	t.Run("leaf helpers", func(t *testing.T) {
		checkLeafHelpers(t, repo)
	})
}

func checkLeafHelpers(t *testing.T, repo map[string]listedPackage) {
	t.Helper()
	for _, rel := range leafHelpers {
		pkg, ok := repo[rel]
		if !ok {
			t.Fatalf("leaf helper %s is not in the package graph", rel)
		}
		checkNoRepoDeps(t, rel, pkg)
	}
}

func checkNoRepoDeps(t *testing.T, rel string, pkg listedPackage) {
	t.Helper()
	for _, dep := range pkg.Deps {
		if inner, ok := strings.CutPrefix(dep, modulePath); ok && inner != confinementRule {
			t.Errorf("leaf helper %s depends on %s", rel, inner)
		}
	}
}

func loadRepoGraph(t *testing.T) map[string]listedPackage {
	t.Helper()
	cmd := exec.CommandContext(context.Background(), "go", "list", "-deps", "-json", "./...")
	cmd.Dir = moduleRoot(t)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("go list -deps -json ./...: %v\n%s", err, stderr.String())
	}
	repo := decodeRepoPackages(t, &stdout)
	if len(repo) == 0 {
		t.Fatal("go list returned no repository packages")
	}
	return repo
}

func decodeRepoPackages(t *testing.T, r io.Reader) map[string]listedPackage {
	t.Helper()
	repo := make(map[string]listedPackage)
	dec := json.NewDecoder(r)
	for {
		pkg, ok := nextListedPackage(t, dec)
		if !ok {
			return repo
		}
		rel, ok := strings.CutPrefix(pkg.ImportPath, modulePath)
		if !ok {
			continue
		}
		repo[rel] = pkg
	}
}

func nextListedPackage(t *testing.T, dec *json.Decoder) (listedPackage, bool) {
	t.Helper()
	var pkg listedPackage
	err := dec.Decode(&pkg)
	if errors.Is(err, io.EOF) {
		return listedPackage{}, false
	}
	if err != nil {
		t.Fatalf("decode go list output: %v", err)
	}
	return pkg, true
}

func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found above test working directory")
		}
		dir = parent
	}
}

func (b boundary) check(t *testing.T, repo map[string]listedPackage) {
	t.Helper()
	if (b.deny == nil) == (b.allow == nil) {
		t.Fatalf("boundary %q must set exactly one of deny and allow", b.name)
	}
	matched := 0
	for _, rel := range sortedRepoKeys(repo) {
		if !matchPattern(b.pattern, rel) {
			continue
		}
		matched++
		for _, dep := range repo[rel].Deps {
			b.checkDep(t, rel, dep)
		}
	}
	if matched == 0 {
		t.Fatalf("boundary %q matched no packages", b.name)
	}
}

func (b boundary) checkDep(t *testing.T, rel, dep string) {
	t.Helper()
	if b.deny != nil {
		if forbiddenDep(dep, b.deny) {
			t.Errorf("%s depends on forbidden package %s", rel, dep)
		}
		return
	}
	depRel, ok := strings.CutPrefix(dep, modulePath)
	if !ok {
		return
	}
	if !b.allow[depRel] {
		t.Errorf("%s depends on non-allowlisted package %s", rel, dep)
	}
}

func sortedRepoKeys(repo map[string]listedPackage) []string {
	return slices.Sorted(maps.Keys(repo))
}

func matchPattern(pattern, rel string) bool {
	pattern = strings.TrimPrefix(pattern, "./")
	if subtree, ok := strings.CutSuffix(pattern, "/..."); ok {
		return rel == subtree || strings.HasPrefix(rel, subtree+"/")
	}
	return rel == pattern
}

func forbiddenDep(dep string, deny []string) bool {
	for _, prefix := range deny {
		if dep == prefix || strings.HasSuffix(dep, "/"+prefix) {
			return true
		}
		if strings.HasPrefix(dep, modulePath+prefix+"/") {
			return true
		}
	}
	return false
}

func checkCoreCoverage(t *testing.T, repo map[string]listedPackage) {
	t.Helper()
	classified := classifyCore(t, repo)
	for _, rel := range sortedRepoKeys(repo) {
		sub, ok := strings.CutPrefix(rel, "internal/core/")
		if ok && !classified[sub] {
			t.Errorf("core package %s is not classified in coreSubpackages", rel)
		}
	}
	if _, ok := repo["internal/core"]; !ok {
		t.Error("internal/core is not listed by go list")
	}
}

func classifyCore(t *testing.T, repo map[string]listedPackage) map[string]bool {
	t.Helper()
	classified := make(map[string]bool, len(coreSubpackages))
	for _, name := range coreSubpackages {
		if classified[name] {
			t.Errorf("core subpackage %q is classified more than once", name)
		}
		classified[name] = true
		if _, ok := repo["internal/core/"+name]; !ok {
			t.Errorf("classified core subpackage internal/core/%s is not listed by go list", name)
		}
	}
	return classified
}

func checkVerbAdapterCoverage(t *testing.T, repo map[string]listedPackage) {
	t.Helper()
	for _, rel := range sortedRepoKeys(repo) {
		name, ok := verbAdapterName(rel, repo)
		if !ok {
			continue
		}
		if !slices.Contains(forbiddenDeps, "internal/"+name) {
			t.Errorf("verb adapter internal/%s is not covered by forbiddenDeps", name)
		}
	}
}

func verbAdapterName(rel string, repo map[string]listedPackage) (string, bool) {
	name, ok := strings.CutPrefix(rel, "internal/")
	if !ok || strings.Contains(name, "/") {
		return "", false
	}
	if _, ok := repo["internal/core/"+name]; !ok {
		return "", false
	}
	return name, true
}
