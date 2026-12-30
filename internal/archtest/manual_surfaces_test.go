package archtest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type manualSurface struct {
	section string
	heading string
	terms   []string
}

var manualSurfaces = []manualSurface{
	{
		section: "every PR",
		heading: "### Every PR",
		terms: []string{
			"verdict init --ci github", ".github/workflows/verdict-review.yml",
			"VERDICT_MODEL", "ANTHROPIC_API_KEY", "OPENAI_API_KEY", "--key-secret",
			"verdict gate --max-severity important --require-head --live auto",
			"if: github.event.pull_request.head.repo.full_name == github.repository",
			"a skipped job reads as a pass", "VERDICT_VERSION",
		},
	},
	{
		section: "forgejo actions",
		heading: "### Forgejo Actions",
		terms: []string{
			"verdict init --ci forgejo", ".forgejo/workflows/verdict-review.yml",
			"FORGEJO_HOST", "FORGEJO_TOKEN", "github.server_url", "--provider forgejo",
			"cosign", "ubuntu-latest", "reads as a pass",
		},
	},
	{
		section: "gitlab ci",
		heading: "### GitLab CI",
		terms: []string{
			"verdict init --ci gitlab", ".gitlab/ci/verdict-review.yml",
			".gitlab-ci.yml", "include:", "- local: .gitlab/ci/verdict-review.yml",
			"GITLAB_TOKEN", "GITLAB_HOST", "CI_SERVER_FQDN", "--provider gitlab",
			"CI_JOB_TOKEN", "glab", "merge_request_event", "--key-secret",
		},
	},
	{
		section: "policy engine",
		heading: "## Policy engine (scopes, profiles, deep validation)",
		terms:   []string{"scopes[]", "max_lenses", "default_profile", "controls-stale"},
	},
	{
		section: "path scopes and profiles",
		heading: "### Path scopes and profiles",
		terms:   []string{"scopes[]", "profiles", "max_lenses", "plan.txt", "bad-scope"},
	},
	{
		section: "deep validation",
		heading: "### Deep validation",
		terms:   []string{"verify --group", "--command", "validation-<group>.json", "head-mismatch", "requirement-unmet"},
	},
	{
		section: "readiness blockers",
		heading: "### Readiness blockers",
		terms:   []string{"ci-failing", "signal-unknown", "profile-work", "compliance-pending"},
	},
	{
		section: "severity floors",
		heading: "### Severity floors",
		terms:   []string{"post_min_severity", "display_min_severity", "below_floor_excluded", "post_floor_scoped"},
	},
	{
		section: "evidence ledger",
		heading: "### Evidence ledger",
		terms: []string{
			"run.json", "validation-<group>.json", "filesource.json", "full.raw.diff",
			"sensitive.txt", "incremental.diff.note", "plan.txt",
		},
	},
	{
		section: "guarded submission and operator surfaces",
		heading: "### Guarded submission and operator surfaces",
		terms: []string{
			"post --review-file", "triage --dry-run", "check-tree --expect",
			"upgrade --version", "upgrade-bad-version", "scripts/verdict-complete.sh",
			"Retry-After", "upstream-diff-too-large", "300-file", "3000",
			"post-secret-shaped", "--allow-secret-values", "secret_shapes_allowed",
		},
	},
	{
		section: "recipes",
		heading: "### Recipes (declared review pipelines)",
		terms: []string{
			"--recipe", ".verdict/recipes.json", "data.recipe", "launcher.json",
			"bad-recipe", "unknown-recipe", "--stage <n>", "data.stage",
		},
	},
	{
		section: "review budget",
		heading: "### Review budget (`--budget auto`)",
		terms: []string{
			"--budget", "defaults.budget", "defaults.sensitive_paths", "data.budget",
			"launcher.json", "overridden_by", "**/migrations/**",
		},
	},
	{
		section: "MCP prompts and resources",
		heading: "### MCP server (stdio)",
		terms: []string{
			"prompts/list", "prompts/get", "resources/list", "resources/read",
			"verdict://skill/<path>", "byte-identical to `verdict skill show`",
			"every server mode", "verdict://skill/PROCEDURE.md",
		},
	},
	{
		section: "serve local HTTP surface",
		heading: "## Serve (local HTTP surface)",
		terms: []string{
			"verdict serve", "--root", "--host", "--port", "--token", "--check",
			"verdict_session_<port>", "/v1/health", "/v1/roots", "/v1/bundles",
			"/v1/roots/{root}/bundles/{bundle}", "/findings/{sig}", "?token=",
			"127.0.0.1", "token-in-query", "bad-glob",
		},
	},
}

var currentDocs = []string{
	"README.md",
	filepath.Join("docs", "ci-recipe.md"),
	filepath.Join("docs", "manual.md"),
	filepath.Join("docs", "config.md"),
	filepath.Join("docs", "policy-contract.md"),
}

var legacyGuidance = []string{
	"legacy", "pre-0.5", "pre-policy", "pre-snapshot", "before 0.", "migration note",
}

func TestCurrentDocsHaveNoLegacyGuidance(t *testing.T) {
	t.Parallel()
	root := moduleRoot(t)
	for _, rel := range currentDocs {
		checkDocForLegacyGuidance(t, root, rel)
	}
}

func checkDocForLegacyGuidance(t *testing.T, root, rel string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, rel))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	for i, line := range strings.Split(string(raw), "\n") {
		checkLegacyTerms(t, rel, i+1, line)
	}
}

func checkLegacyTerms(t *testing.T, rel string, lineNo int, line string) {
	t.Helper()
	lower := strings.ToLower(line)
	for _, term := range legacyGuidance {
		if strings.Contains(lower, term) {
			t.Errorf("%s:%d explains %q; document current behavior only", rel, lineNo, term)
		}
	}
}

func TestManualKeepsOperatorSurfaces(t *testing.T) {
	t.Parallel()
	root := moduleRoot(t)
	raw, err := os.ReadFile(filepath.Join(root, "docs", "manual.md"))
	if err != nil {
		t.Fatalf("read docs/manual.md: %v", err)
	}
	manual := string(raw)
	for _, surface := range manualSurfaces {
		assertManualSurface(t, manual, surface)
	}
}

func assertManualSurface(t *testing.T, manual string, surface manualSurface) {
	t.Helper()
	body, ok := manualSection(manual, surface.heading)
	if !ok {
		t.Errorf("docs/manual.md lost the %q heading; the %s section is gone", surface.heading, surface.section)
		return
	}
	for _, term := range surface.terms {
		if !strings.Contains(body, term) {
			t.Errorf("docs/manual.md no longer names %q in the %s section (%q)", term, surface.section, surface.heading)
		}
	}
}

func manualSection(manual, heading string) (string, bool) {
	lines := strings.Split(manual, "\n")
	start, rank, ok := headingLine(lines, heading)
	if !ok {
		return "", false
	}
	return strings.Join(sectionLines(lines, start, rank), "\n"), true
}

func headingLine(lines []string, heading string) (int, int, bool) {
	for i, line := range lines {
		if line == heading {
			return i, headingRank(line), true
		}
	}
	return 0, 0, false
}

func sectionLines(lines []string, start, rank int) []string {
	body := make([]string, 0, len(lines)-start)
	fence := ""
	for _, line := range lines[start+1:] {
		if fence != "" {
			body, fence = consumeFencedLine(body, line, fence)
			continue
		}
		if marker := fenceMarker(line); marker != "" {
			fence = marker
			body = append(body, line)
			continue
		}
		if isSectionHeading(line, rank) {
			break
		}
		body = append(body, line)
	}
	return body
}

func consumeFencedLine(body []string, line, fence string) ([]string, string) {
	if strings.HasPrefix(strings.TrimSpace(line), fence) {
		fence = ""
	}
	return append(body, line), fence
}

func isSectionHeading(line string, rank int) bool {
	level := headingRank(line)
	return level > 0 && level <= rank
}

func fenceMarker(line string) string {
	trimmed := strings.TrimLeft(line, " \t")
	switch {
	case strings.HasPrefix(trimmed, "```"):
		return "```"
	case strings.HasPrefix(trimmed, "~~~"):
		return "~~~"
	default:
		return ""
	}
}

func TestSectionLinesIgnoreFencedHeadings(t *testing.T) {
	t.Parallel()
	lines := []string{
		"### Section",
		"```sh",
		"# Example",
		"term",
		"```",
		"### Next",
		"outside",
	}
	got := strings.Join(sectionLines(lines, 0, 3), "\n")
	if !strings.Contains(got, "# Example") || !strings.Contains(got, "term") {
		t.Fatalf("fenced body lost: %q", got)
	}
	if strings.Contains(got, "### Next") || strings.Contains(got, "outside") {
		t.Fatalf("section ran past the next heading: %q", got)
	}
}

func headingRank(line string) int {
	n := 0
	for n < len(line) && line[n] == '#' {
		n++
	}
	if n == 0 || n >= len(line) || line[n] != ' ' {
		return 0
	}
	return n
}
