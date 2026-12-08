package packtest

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	skillfs "github.com/stainless-code/verdict"
	packcore "github.com/stainless-code/verdict/internal/core/pack"
)

// claimSource is one citation of an examples/SOURCES.md claim line, in a form
// docs/kb-pipeline.md publishes: a URL or a short source the file expands.
var claimSource = regexp.MustCompile("`(https://|CWE-|RFC[0-9]+#|API[0-9]|(owasp|go|godev|py|node|java|gh):)[^` ]*`")

// TestSourcedPacksCiteAndGradeEveryRule holds the pipeline's promise for the
// packs that went through it: pack test grades whatever rules and cases are
// left, so a rule added without a claim or a case of its own would pass it.
func TestSourcedPacksCiteAndGradeEveryRule(t *testing.T) {
	t.Parallel()
	origins, ref := packcore.BuiltinOrigins(skillfs.FS)
	if ref != nil {
		t.Fatalf("BuiltinOrigins: %s: %s", ref.Code, ref.Message)
	}
	for _, name := range []string{"verdict/security"} {
		at := slices.IndexFunc(origins, func(o packcore.Origin) bool { return o.Pack.Name == name })
		if at < 0 {
			t.Fatalf("no built-in pack %s", name)
		}
		requireEvidence(t, origins[at])
	}
}

func requireEvidence(t *testing.T, origin packcore.Origin) {
	t.Helper()
	payload := map[string]string{}
	for _, file := range origin.Pack.PayloadFiles() {
		payload[file.Path] = string(file.Body)
	}
	if payload["examples/ATTRIBUTION.md"] == "" {
		t.Errorf("%s has no examples/ATTRIBUTION.md", origin.Pack.Name)
	}
	if !strings.Contains(payload["examples/SOURCES.md"], "\nFact-check: ") {
		t.Errorf("%s does not say who fact-checked examples/SOURCES.md", origin.Pack.Name)
	}
	claims := claimSections(payload["examples/SOURCES.md"])
	graded := gradedRules(t, origin)
	for i := range origin.Pack.Rules {
		id := origin.Pack.Rules[i].ID
		if !graded[id] {
			t.Errorf("%s rule %s has no eval case that expects it", origin.Pack.Name, id)
		}
		requireClaims(t, id, claims[id])
		delete(claims, id)
	}
	for id := range claims {
		t.Errorf("%s records claims for %q, which is not a rule of the pack", origin.Pack.Name, id)
	}
}

func requireClaims(t *testing.T, id string, lines []string) {
	t.Helper()
	if len(lines) == 0 {
		t.Errorf("rule %s has no claim in examples/SOURCES.md", id)
	}
	for _, line := range lines {
		requireClaim(t, id, line)
	}
}

// claimSections returns the non-blank lines under each "## <rule-id>" heading.
func claimSections(records string) map[string][]string {
	sections := map[string][]string{}
	id := ""
	for line := range strings.SplitSeq(records, "\n") {
		if heading, ok := strings.CutPrefix(line, "## "); ok {
			id = heading
		} else if id != "" && line != "" {
			sections[id] = append(sections[id], line)
		}
	}
	return sections
}

func requireClaim(t *testing.T, id, line string) {
	t.Helper()
	text, isEntry := strings.CutPrefix(line, "- ")
	parts := strings.Split(text, " — ")
	switch {
	case !isEntry || len(parts) != 3 || parts[0] == "":
		t.Errorf("%s: not one `- claim — sources — check` line: %q", id, line)
	case !claimSource.MatchString(parts[1]):
		t.Errorf("%s: claim cites no source: %q", id, line)
	case parts[2] != "supported" && !strings.HasPrefix(parts[2], "supported: "):
		t.Errorf("%s: a claim the fact-check did not support is fixed or dropped: %q", id, line)
	}
}

func gradedRules(t *testing.T, origin packcore.Origin) map[string]bool {
	t.Helper()
	graded := map[string]bool{}
	for name, files := range packCases(origin) {
		for _, id := range caseRules(t, origin.Pack.Name, name, files) {
			graded[id] = true
		}
	}
	return graded
}
