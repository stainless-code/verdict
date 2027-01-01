package archtest

import (
	"cmp"
	"go/ast"
	"go/token"
	"regexp"
	"strconv"
	"testing"
)

var markdownShapes = regexp.MustCompile("(?m)\\A(#{1,6} |> |- )|\n(#{1,6} |> |- )|" +
	"\\A\\]\\(|\\]\\(\\z|\\]\\(%|\\]\\(http|\\]\\[ev-|```|<details|<summary|<!--")

type markdownSource struct {
	sweep string
	in    string
	inert string
}

var markdownSources = map[string]markdownSource{
	"internal/core/extension/evidence.go":   {sweep: "TestProgramTextStaysInertInTheEvidence"},
	"internal/core/handoff/render.go":       {sweep: "TestStoredTextStaysInertInTheHandoff"},
	"internal/core/post/messages.go":        {sweep: "TestStoredTextStaysInertInPostedBodies"},
	"internal/core/post/payload.go":         {sweep: "TestNoSplitPartLeavesTextLive"},
	"internal/core/post/service.go":         {sweep: "TestStoredTextStaysInertInPostedBodies"},
	"internal/core/post/summary_comment.go": {sweep: "TestStoredTextStaysInertInPostedBodies"},
	"internal/core/record/coverage.go":      {sweep: "TestStoredTextStaysInertInTheCoverageLine"},
	"internal/core/report/compare.go":       {sweep: "TestStoredTextStaysInertInTheReport"},
	"internal/core/report/output.go":        {sweep: "TestStoredTextStaysInertInTheReport"},
	"internal/core/report/overview.go":      {sweep: "TestStoredTextStaysInertInTheReport"},
	"internal/core/report/withheld.go":      {sweep: "TestStoredTextStaysInertInTheReport"},
	"internal/core/reviewdoc/cross.go":      {sweep: "TestStoredTextStaysInertInTheReviewBody"},
	"internal/core/reviewdoc/links.go":      {sweep: "TestStoredTextStaysInertInTheReviewBody"},
	"internal/core/reviewdoc/meta.go":       {sweep: "TestStoredTextStaysInertInTheReviewBody"},
	"internal/core/reviewdoc/render.go":     {sweep: "TestStoredTextStaysInertInTheReviewBody"},
	"internal/diagram/topology.go":          {sweep: "TestStoredTextStaysInertInTheReport", in: "internal/core/report"},
	"internal/acp/render.go":                {sweep: "TestStoredTextStaysInertInAnswers"},
	"internal/lsp/hover.go":                 {sweep: "TestStoredTextStaysInertInHover"},
	"internal/provenance/footer.go":         {sweep: "TestStoredTextStaysInertInProvenanceLines"},
	"internal/provenance/provenance.go":     {sweep: "TestStoredTextStaysInertInProvenanceLines"},
	"internal/provenance/receipt.go":        {sweep: "TestStoredTextStaysInertInProvenanceLines"},

	"internal/diagram/behavioral.go": {sweep: "TestHostileLabelsAreNeutralized"},

	"internal/untrusted/fence.go":    {sweep: "FuzzSanitizedJoin"},
	"internal/untrusted/markdown.go": {sweep: "FuzzSanitizedJoin"},
	"internal/untrusted/mentions.go": {sweep: "FuzzMarkdown"},
	"internal/untrusted/split.go":    {sweep: "FuzzSplit"},

	"internal/core/config.go":           {inert: "fixed marker and heading constants"},
	"internal/core/reviewdoc/review.go": {inert: "fixed lead lines"},
	"internal/provenance/basis.go":      {inert: "counts and fixed words; it reads the lines it matches"},

	"internal/core/backtest/reverts.go":    {inert: "agent input"},
	"internal/core/fetch/bundle.go":        {inert: "agent input"},
	"internal/core/fetch/cap.go":           {inert: "agent input"},
	"internal/core/fetch/chunkwrite.go":    {inert: "agent input"},
	"internal/core/fetch/context.go":       {inert: "agent input"},
	"internal/core/fetch/exclusion.go":     {inert: "agent input"},
	"internal/core/fetch/impact.go":        {inert: "agent input"},
	"internal/core/fetch/issue.go":         {inert: "agent input"},
	"internal/core/fetch/kbrecall.go":      {inert: "agent input"},
	"internal/core/fetch/lineslice.go":     {inert: "agent input"},
	"internal/core/fetch/local.go":         {inert: "agent input"},
	"internal/core/fetch/promptdump.go":    {inert: "agent input"},
	"internal/core/fetch/providers.go":     {inert: "agent input"},
	"internal/core/fetch/reverts.go":       {inert: "agent input"},
	"internal/core/fetch/sensitive.go":     {inert: "agent input"},
	"internal/core/pack/pack.go":           {inert: "agent input"},
	"internal/core/pack/set.go":            {inert: "agent input"},
	"internal/core/panel/plan.go":          {inert: "agent input"},
	"internal/core/panel/verdicts.go":      {inert: "agent input"},
	"internal/core/recipe/load.go":         {inert: "agent input"},
	"internal/core/run/finderprocedure.go": {inert: "agent input"},

	"internal/core/learn/propose.go": {inert: "fenced quote in a local file"},

	"internal/core/drain/drafts.go":       {inert: "matches markers"},
	"internal/core/post/live_reviews.go":  {inert: "the marker holds two hashes"},
	"internal/core/ready/service.go":      {inert: "strips comments"},
	"internal/core/record/checkreview.go": {inert: "refuses fences"},
	"internal/core/record/merge.go":       {inert: "looks for fences"},
	"internal/core/record/normalize.go":   {inert: "strips the fence around a document"},
	"internal/core/report/render.go":      {inert: "strips a quote prefix"},
	"internal/core/run/salvage.go":        {inert: "reads fences"},
	"internal/core/threads/threads.go":    {inert: "the marker holds one hash; CommentBody sanitizes through internal/untrusted"},
	"internal/lsp/join.go":                {inert: "matches the suggestion fence"},
	"internal/overrides/overrides.go":     {inert: "refuses machine markers"},

	"internal/config/state.go":         {inert: "gitignore comment"},
	"internal/core/demo/summary.go":    {inert: "shell comment"},
	"internal/demo/plain.go":           {inert: "terminal text; takes HTML out of a swept body and adds none"},
	"internal/core/fetch/scan.go":      {inert: "git porcelain header"},
	"internal/core/init/ci.go":         {inert: "YAML comments"},
	"internal/core/init/ciold.go":      {inert: "matches YAML comments"},
	"internal/core/report/coverage.go": {inert: "terminal message"},
	"internal/core/report/service.go":  {inert: "diff and list prefixes it reads"},
	"internal/core/upgrade/owner.go":   {inert: "matches YAML list entries"},
	"internal/core/upgrade/service.go": {inert: "shell comment"},
	"internal/evidence/spec.go":        {inert: "characters it trims"},
}

func TestEveryMarkdownRendererIsSwept(t *testing.T) {
	t.Parallel()
	found := markdownWriters(t)
	if len(found) < 10 {
		t.Fatalf("found only %v: the scan lost the renderers", found)
	}
	for name := range found {
		if _, ok := markdownSources[name]; !ok {
			t.Errorf("%s writes Markdown and has no row in markdownSources", name)
		}
	}
	tests := testFuncs(goSources(t, true))
	for name, row := range markdownSources {
		checkMarkdownRow(t, name, row, found[name], tests)
	}
}

func markdownWriters(t *testing.T) map[string]bool {
	t.Helper()
	found := map[string]bool{}
	for _, file := range goSources(t, false) {
		if !within(file.name, unshippedTrees) && writesMarkdown(file.tree) {
			found[file.name] = true
		}
	}
	return found
}

func checkMarkdownRow(t *testing.T, name string, row markdownSource, found bool, tests map[string]bool) {
	t.Helper()
	dir := cmp.Or(row.in, packageDir(name))
	switch {
	case !found:
		t.Errorf("markdownSources names %s, which writes no Markdown", name)
	case (row.sweep == "") == (row.inert == ""):
		t.Errorf("markdownSources[%q] needs a sweep or a reason, not both", name)
	case row.sweep != "" && !tests[dir+"."+row.sweep]:
		t.Errorf("markdownSources[%q] names %s, which %s does not declare", name, row.sweep, dir)
	}
}

func writesMarkdown(file *ast.File) bool {
	found := false
	ast.Inspect(file, func(node ast.Node) bool {
		if lit, ok := node.(*ast.BasicLit); ok && lit.Kind == token.STRING {
			value, err := strconv.Unquote(lit.Value)
			found = found || err == nil && markdownShapes.MatchString(value)
		}
		return !found
	})
	return found
}

func testFuncs(files []sourceFile) map[string]bool {
	out := map[string]bool{}
	for _, file := range files {
		for _, decl := range file.tree.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil {
				out[packageDir(file.name)+"."+fn.Name.Name] = true
			}
		}
	}
	return out
}
