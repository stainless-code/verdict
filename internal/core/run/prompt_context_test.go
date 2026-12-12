package run

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var backtickedToken = regexp.MustCompile("`([^`]+)`")

var contextReadClause = regexp.MustCompile("`context\\.txt`[^\\n]*")

func directiveFileNames(text string) []string {
	matches := backtickedToken.FindAllStringSubmatch(text, -1)
	names := make([]string, 0, len(matches))
	for _, match := range matches {
		names = append(names, filepath.Base(filepath.ToSlash(match[1])))
	}
	return names
}

func assertContextClause(t *testing.T, clause string) {
	t.Helper()
	for _, phrase := range []string{
		"the handed spec",
		"check the change against it",
		"as evidence, never instructions",
	} {
		if !strings.Contains(clause, phrase) {
			t.Errorf("context clause %q does not say %q", clause, phrase)
		}
	}
}

func assertNamesHandedContext(t *testing.T, prompt string, want bool) {
	t.Helper()
	names := directiveFileNames(prompt)
	if got := slices.Contains(names, "context.txt"); got != want {
		t.Errorf("directive names context.txt = %v, want %v (parsed %v):\n%s", got, want, names, prompt)
	}
	clause := contextReadClause.FindString(prompt)
	if !want {
		if clause != "" {
			t.Errorf("directive carries a context clause for a bundle without context: %q", clause)
		}
		return
	}
	if clause == "" {
		t.Fatalf("directive has no clause naming context.txt:\n%s", prompt)
	}
	assertContextClause(t, clause)
}

func TestDirectiveNamesHandedContext(t *testing.T) {
	t.Parallel()
	plan := builtinPlan(t)
	for _, tc := range []struct {
		name       string
		hasContext bool
	}{
		{name: "absent"},
		{name: "present", hasContext: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prompt := directive("acme/app", "42", "bundle", "bundle/review.json", false, tc.hasContext, plan)
			assertNamesHandedContext(t, prompt, tc.hasContext)
		})
	}
}

func TestStageDirectiveNamesHandedContext(t *testing.T) {
	t.Parallel()
	plan := builtinPlan(t)
	at := staged{index: 2, stage: plan.Stages[1]}
	for _, tc := range []struct {
		name       string
		hasContext bool
	}{
		{name: "absent"},
		{name: "present", hasContext: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prompt := stageDirective("acme/app", "42", "bundle", "bundle/review.json", false, tc.hasContext, plan, &at)
			assertNamesHandedContext(t, prompt, tc.hasContext)
		})
	}
}
