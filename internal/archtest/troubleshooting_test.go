package archtest

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
)

var troubleshootingHeading = regexp.MustCompile("^## `([a-z0-9-]+)`$")

func TestTroubleshootingCoversRefusalCodes(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(filepath.Join(moduleRoot(t), "docs", "troubleshooting.md"))
	if err != nil {
		t.Fatal(err)
	}
	entries, order := troubleshootingEntries(t, string(raw))
	registered := core.RefusalCodes()
	checkSubset(t, "troubleshooting entry", order, "registered refusal code", registered)
	checkIncludes(t, "troubleshooting doc", order, "registered refusal code", registered)
	checkEntryOrder(t, order)
	for _, code := range registered {
		if body, ok := entries[code]; ok {
			checkEntryBody(t, code, body)
		}
	}
}

func troubleshootingEntries(t *testing.T, doc string) (map[string]string, []string) {
	t.Helper()
	entries := map[string]string{}
	var order []string
	for _, entry := range splitTroubleshooting(doc) {
		if _, dup := entries[entry.code]; dup {
			t.Errorf("docs/troubleshooting.md repeats the %q entry", entry.code)
		}
		entries[entry.code] = entry.body
		order = append(order, entry.code)
	}
	if len(entries) == 0 {
		t.Fatal("docs/troubleshooting.md carries no entry headings; the guard would pass vacuously")
	}
	return entries, order
}

type troubleshootingEntry struct {
	code string
	body string
}

type entryAccum struct {
	out     []troubleshootingEntry
	current string
	body    []string
}

func (a *entryAccum) flush() {
	if a.current == "" {
		return
	}
	a.out = append(a.out, troubleshootingEntry{a.current, strings.Join(a.body, "\n")})
}

func splitTroubleshooting(doc string) []troubleshootingEntry {
	a := &entryAccum{}
	for line := range strings.SplitSeq(doc, "\n") {
		if m := troubleshootingHeading.FindStringSubmatch(line); m != nil {
			a.flush()
			a.current, a.body = m[1], nil
			continue
		}
		if a.current != "" {
			a.body = append(a.body, line)
		}
	}
	a.flush()
	return a.out
}

func checkEntryOrder(t *testing.T, order []string) {
	t.Helper()
	if !slices.IsSorted(order) {
		t.Error("docs/troubleshooting.md entries are not sorted; keep registry order")
	}
}

func checkEntryBody(t *testing.T, code, body string) {
	t.Helper()
	if !hasPrefixedLine(body, "Cause: ") {
		t.Errorf("docs/troubleshooting.md entry %q has no Cause: line", code)
	}
	if !hasPrefixedLine(body, "Fix: ") {
		t.Errorf("docs/troubleshooting.md entry %q has no Fix: line", code)
	}
}

func hasPrefixedLine(body, prefix string) bool {
	for line := range strings.SplitSeq(body, "\n") {
		if v, ok := strings.CutPrefix(line, prefix); ok && strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

func TestTroubleshootingHeadingsPinTheParser(t *testing.T) {
	t.Parallel()
	doc := "## b-code is prose, not an entry\n\n## `b-code`\n\nCause: x\nFix: y\n## `a-code`\n\nCause: x\nFix: y\n"
	entries, order := troubleshootingEntries(t, doc)
	if !slices.Equal(order, []string{"b-code", "a-code"}) {
		t.Errorf("order = %v; want the two fixture headings in doc order", order)
	}
	for _, code := range []string{"a-code", "b-code"} {
		body, ok := entries[code]
		if !ok {
			t.Errorf("entries miss %q", code)
			continue
		}
		checkEntryBody(t, code, body)
	}
}
