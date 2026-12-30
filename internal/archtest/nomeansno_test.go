package archtest

import (
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
)

const noMeansNo = "evals/cases/no-means-no.sh"

// A reason starting with "row " names the row of the eval that holds it against
// every verb. Any other text says why no row can.
var gateDimensionRows = map[string]string{
	"findings":     "row finding",
	"spec":         "row violated",
	"evidence":     "row unread",
	"coverage":     "row uncovered",
	"head":         "only with --require-head: a review of an older head is no review of this one",
	"live_threads": "the host's threads, not the review: ready blocks on threads-open, post lists them again",
	"compliance":   "needs a policy: ready has blockers of its own, post a requirement gate",
	"risk":         "only with --max-risk",
}

const (
	refusedShape = "record and post refuse the whole review"
	onlyWarning  = "a warning or a repair, it withholds nothing"
)

var problemRows = map[string]string{
	"invalid-json":                 refusedShape,
	"wrong-type":                   refusedShape,
	"missing-field":                refusedShape,
	"bad-enum":                     refusedShape,
	"out-of-range":                 refusedShape,
	"empty-findings-needs-summary": refusedShape,
	"path-not-in-diff":             onlyWarning,
	"unknown-field":                onlyWarning,
	"anchor-outside-hunk":          onlyWarning,
	"rigor-unset":                  onlyWarning,
	"normalized-fence":             onlyWarning,
	"normalized-extracted":         onlyWarning,
	"normalized-trivia":            onlyWarning,
	"scalar-to-array":              onlyWarning,
	"key-alias":                    onlyWarning,
	"enum-synonym":                 onlyWarning,
	"risk-stale-head":              onlyWarning,
	"spec-na-unjustified":          onlyWarning,
	"diagram-invalid":              "only a drawing: it never changes the decision",
	"quote-mismatch":               "row misquoted",
	"quote-not-checkable":          "row misquoted",
	"receipt-missing":              "row unread",
	"receipt-hunk-unknown":         "row unread",
	"receipt-mismatch":             "row unread",
	"spec-check-missing":           "row ungraded",
	"spec-item-unknown":            "row ungraded",
	"spec-note-missing":            "row ungraded",
	"spec-evidence-not-code":       "row ungraded",
	"spec-evidence-mismatch":       "row ungraded",
	"spec-check-unmet":             "row unmet",
	"coverage-incomplete":          "row uncovered",
	"execution-incomplete":         "row interrupted",
}

// specStatusRows are the results a reviewer can give a point of the issue.
var specStatusRows = map[string]string{
	"met":      "row clean",
	"violated": "row violated",
	"unmet":    "row unmet",
	"n/a":      "the point does not apply to this change, so it holds nothing back",
}

// withheldRows are the reasons approval.go has to withhold an approval, as it
// spells them.
var withheldRows = map[string]string{
	`"open findings at-or-above " + in.threshold`: "row finding",
	`reason`: "row violated",
	`core.CodeReviewInsufficient + droppedClauseReason`:                                      "needs a policy with block clauses",
	`core.CodeReviewInsufficient + ": finding " + in.unbacked[0] + " has no verified quote"`: "row misquoted",
	`incompleteReceiptsReason(in.ev.Receipt)`:                                                "row unread",
	`core.CodeReviewInsufficient + ": " + reason`:                                            "a receipt without evidence: record and post always write it",
	`insufficientReason(ev.Receipt)`:                                                         "row unread",
}

// everydayRows are the reviews that must say yes. Without them a verb that
// always says no would pass.
var everydayRows = []string{"clean", "no-issue", "minor", "dismissed"}

func TestEveryReasonForANoIsHeldAgainstEveryVerb(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(filepath.Join(moduleRoot(t), filepath.FromSlash(noMeansNo)))
	if err != nil {
		t.Fatal(err)
	}
	listed := regexp.MustCompile(`(?s)\nROWS="(.*?)"`).FindStringSubmatch(string(raw))
	if listed == nil {
		t.Fatalf("%s lists no ROWS", noMeansNo)
	}
	rows := strings.Fields(listed[1])
	id, _ := reflect.TypeFor[core.GateDimension]().FieldByName("ID")
	requireRows(t, rows, "gate dimension", strings.Split(id.Tag.Get("enum"), "|"), gateDimensionRows)
	requireRows(t, rows, "problem code", core.ProblemCodes(), problemRows)
	status, _ := reflect.TypeFor[core.SpecCheck]().FieldByName("Status")
	requireRows(t, rows, "result for a point", strings.Split(status.Tag.Get("enum"), "|"), specStatusRows)
	requireRows(t, rows, "reason to withhold an approval", withheldReasons(t), withheldRows)
	for _, name := range everydayRows {
		if !hasRow(rows, name) {
			t.Errorf("%s has no everyday review %q that must say yes", noMeansNo, name)
		}
	}
}

// withheldReasons are the reasons of every outcome in approval.go that is no
// approval.
func withheldReasons(t *testing.T) []string {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filepath.Join(moduleRoot(t), "internal", "core", "approval", "approval.go"), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var reasons []string
	ast.Inspect(file, func(node ast.Node) bool {
		fields := outcomeFields(t, fset, node)
		if reason := fields["reason"]; reason != "" && fields["approved"] != "true" && !slices.Contains(reasons, reason) {
			reasons = append(reasons, reason)
		}
		return true
	})
	return reasons
}

// outcomeFields are the fields of an outcome literal as written, nil for any
// other node.
func outcomeFields(t *testing.T, fset *token.FileSet, node ast.Node) map[string]string {
	t.Helper()
	lit, ok := node.(*ast.CompositeLit)
	if !ok || lit.Type == nil || source(t, fset, lit.Type) != "outcome" {
		return nil
	}
	fields := make(map[string]string)
	for _, elt := range lit.Elts {
		if pair, isPair := elt.(*ast.KeyValueExpr); isPair {
			fields[source(t, fset, pair.Key)] = source(t, fset, pair.Value)
		}
	}
	return fields
}

func source(t *testing.T, fset *token.FileSet, node ast.Node) string {
	t.Helper()
	var out strings.Builder
	if err := printer.Fprint(&out, fset, node); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func requireRows(t *testing.T, rows []string, kind string, names []string, known map[string]string) {
	t.Helper()
	for _, name := range names {
		if _, ok := known[name]; !ok {
			t.Errorf("%s %q is new: give it a row in %s, or say here why it can be no reason for a no", kind, name, noMeansNo)
		}
	}
	for name := range known {
		if !slices.Contains(names, name) {
			t.Errorf("%s %q is gone: drop its entry here", kind, name)
		}
		requireRow(t, rows, name, known[name])
	}
}

func requireRow(t *testing.T, rows []string, name, reason string) {
	t.Helper()
	if row, isRow := strings.CutPrefix(reason, "row "); isRow && !hasRow(rows, row) {
		t.Errorf("%q points to row %q, which %s does not run", name, row, noMeansNo)
	}
}

func hasRow(rows []string, name string) bool {
	return slices.Contains(rows, name+":1") || slices.Contains(rows, name+":2")
}
