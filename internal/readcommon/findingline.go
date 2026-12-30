package readcommon

import (
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/shellquote"
	"github.com/stainless-code/verdict/internal/untrusted"
)

const (
	maxSentenceRunes = 200
	maxBlockingLines = 10
)

// FindingLine is one finding for a person: how bad it is, where it is, its
// first sentence, and the id every command takes.
func FindingLine(entry any) string {
	severity := jq.StrOf(FieldOf(entry, keySeverity))
	if severity == "" {
		severity = "no severity"
	}
	line := severity + "  " + Locator(entry)
	if text := firstSentence(jq.StrOf(FieldOf(entry, "body"))); text != "" {
		line += "  " + text
	}
	return untrusted.Line(line + " (" + Prefix(jq.StrOf(FieldOf(entry, "sig"))) + ")")
}

func firstSentence(body string) string {
	paragraph, _, _ := strings.Cut(strings.TrimSpace(strings.ReplaceAll(body, "\r\n", "\n")), "\n\n")
	words := strings.Fields(paragraph)
	for i, word := range words[:max(len(words)-1, 0)] {
		if endsSentence(word, words[i+1]) {
			words = words[:i+1]
			break
		}
	}
	return untrusted.CapRunes(strings.Join(words, " "), maxSentenceRunes)
}

func endsSentence(word, next string) bool {
	switch strings.ToLower(strings.TrimLeft(word, "(")) {
	case "e.g.", "i.e.", "vs.", "cf.", "etc.":
		return false
	}
	bare := strings.TrimRight(word, "`\"')*_")
	return strings.LastIndexAny(bare, ".!?") == len(bare)-1 && !unicode.IsLower([]rune(next)[0])
}

const keySeverity = "severity"

// WorstFirst orders findings by severity and keeps the order within one.
func WorstFirst(entries []any) []any {
	sorted := slices.Clone(entries)
	slices.SortStableFunc(sorted, func(a, b any) int {
		return core.GateRank(FieldOf(a, keySeverity)) - core.GateRank(FieldOf(b, keySeverity))
	})
	return sorted
}

// BlockingLines lists the findings behind a no, the worst first.
func BlockingLines(entries []any, repo, pr string) []string {
	if len(entries) == 0 {
		return nil
	}
	target := shellquote.Arg(repo) + " " + shellquote.Arg(pr)
	lines := make([]string, 0, len(entries)+1)
	for _, entry := range WorstFirst(entries)[:min(len(entries), maxBlockingLines)] {
		lines = append(lines, "  "+FindingLine(entry))
	}
	if more := len(entries) - maxBlockingLines; more > 0 {
		lines = append(lines, fmt.Sprintf("  and %d more: verdict report %s --status open", more, target))
	}
	return lines
}

// DismissLine is the command that closes one of the findings above it as no
// real problem.
func DismissLine(entries []any, repo, pr string) string {
	id := "<the id at the end of its line>"
	if len(entries) == 1 {
		id = Prefix(jq.StrOf(FieldOf(entries[0], "sig")))
	}
	return "not a real problem? verdict triage " + shellquote.Arg(repo) + " " + shellquote.Arg(pr) + " --sig " + id +
		` --status false-positive --rationale "<why, 30 characters or more>"`
}

// OpenAtOrAbove are the visible open findings at tier or worse.
func OpenAtOrAbove(entries []any, tier string) []any {
	var out []any
	for _, entry := range VisibleFindings(entries) {
		if StatusOf(entry) == StatusOpen && core.GateRank(FieldOf(entry, keySeverity)) <= core.TierRank(tier) {
			out = append(out, entry)
		}
	}
	return out
}
