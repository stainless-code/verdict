package recordcore_test

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	skillfs "github.com/stainless-code/verdict"
	recordcore "github.com/stainless-code/verdict/internal/core/record"
)

var (
	writesReview   = regexp.MustCompile(`(?i)\bwrite\b.{0,80}?review\.json`)
	forbidsReview  = regexp.MustCompile("(?i)\\bno `?review\\.json")
	namedVersion   = regexp.MustCompile("(?:schema_version[\"`]*\\s*:\\s*|\\bversion )[\"`]+(\\d+)")
	commentMargin  = regexp.MustCompile(`(?m)^[ \t]*#?[ \t]*`)
	sentenceBreaks = regexp.MustCompile(`\.\s+`)
)

// procedureText reads one Procedure file with its line wraps and shell comment
// margins folded away, so a sentence reads as one.
func procedureText(t *testing.T, raw []byte) string {
	t.Helper()
	return strings.Join(strings.Fields(commentMargin.ReplaceAllString(string(raw), "")), " ")
}

func procedureFile(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := skillfs.Read(name)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// TestReportOnlyWritesTheReviewEverywhere proves the report-only mode and the
// two Procedures an agent reads beside it agree: report-only writes
// review.json, then records and renders it, and never posts.
func TestReportOnlyWritesTheReviewEverywhere(t *testing.T) {
	t.Parallel()
	bundleProcedure, err := skillfs.ReviewProcedure()
	if err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string][]byte{
		"procedure.md":  bundleProcedure,
		"PROCEDURE.md":  procedureFile(t, "PROCEDURE.md"),
		"prompts/ci.md": procedureFile(t, "prompts/ci.md"),
	} {
		text := procedureText(t, raw)
		if !writesReview.MatchString(text) || forbidsReview.MatchString(text) {
			t.Errorf("%s does not tell the agent to write review.json", name)
		}
	}
	assertReportOnlySteps(t, procedureText(t, procedureFile(t, "prompts/ci.md")))
	row := routerRow(t, "| Draft a review report without posting ")
	if !strings.Contains(row, "`record`, then `report` — never `post`") {
		t.Errorf("router row for report without posting = %q", row)
	}
}

func assertReportOnlySteps(t *testing.T, ci string) {
	t.Helper()
	for _, step := range []string{
		"`verdict record owner/repo N --dry-run`",
		"`verdict record owner/repo N`",
		"`verdict report owner/repo N --output .verdict/state/N/report.md`",
		"Never call `post`",
	} {
		if !strings.Contains(ci, step) {
			t.Errorf("prompts/ci.md lacks %q", step)
		}
	}
	if strings.Contains(ci, "verdict post") {
		t.Error("prompts/ci.md names a post command")
	}
}

// routerRow is the PROCEDURE.md table row that starts with prefix, "" for none.
func routerRow(t *testing.T, prefix string) string {
	t.Helper()
	for line := range strings.Lines(string(procedureFile(t, "PROCEDURE.md"))) {
		if strings.HasPrefix(line, prefix) {
			return line
		}
	}
	return ""
}

// TestProcedureNamesOnlyVersionsRecordAccepts holds every sentence that names a
// schema_version for review.json to what record takes: a sentence that also
// names `execution` describes the aggregate review, and any other describes the
// review an agent writes.
func TestProcedureNamesOnlyVersionsRecordAccepts(t *testing.T) {
	t.Parallel()
	named := checkProcedureVersions(t)
	for _, name := range []string{
		"PROCEDURE.md", "prompts/handoff/findings-contract.md",
		"prompts/incremental-review.md", "prompts/review.md",
	} {
		if !slices.Contains(named, name) {
			t.Errorf("no review.json schema_version was read from %s", name)
		}
	}
}

// checkProcedureVersions checks every Procedure sentence an agent reads and
// returns the files that name a version.
func checkProcedureVersions(t *testing.T) []string {
	t.Helper()
	paths, err := skillfs.Paths()
	if err != nil {
		t.Fatal(err)
	}
	var named []string
	for _, name := range paths {
		if name == "PROCEDURE.md" || strings.HasPrefix(name, "prompts/") {
			named = append(named, checkFileVersions(t, name)...)
		}
	}
	return named
}

func checkFileVersions(t *testing.T, name string) []string {
	t.Helper()
	var named []string
	for _, sentence := range sentenceBreaks.Split(procedureText(t, procedureFile(t, name)), -1) {
		if !strings.Contains(sentence, "review.json") {
			continue
		}
		for _, match := range namedVersion.FindAllStringSubmatch(sentence, -1) {
			named = append(named, name)
			checkVersion(t, name, sentence, match[1])
		}
	}
	return named
}

// checkVersion runs record's check over a review carrying version, in the shape
// sentence describes.
func checkVersion(t *testing.T, name, sentence, version string) {
	t.Helper()
	execution := ""
	if strings.Contains(sentence, "execution") {
		execution = `"execution":{"id":"execution-A","finders":2},`
	}
	review := `{"schema_version":"` + version + `",` + execution + `"summary":"Clean.","findings":[]}`
	for _, problem := range recordcore.CheckReview([]byte(review), "").Problems {
		if problem.Path == "$.schema_version" {
			t.Errorf("%s names schema_version %q, which record rejects (%s): %q",
				name, version, problem.Message, sentence)
		}
	}
}
