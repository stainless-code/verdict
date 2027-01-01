package report

import (
	"fmt"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
)

// showText is one finding for a person: what it says, where, on what evidence,
// and what became of it. --json has every field. A value on a line of its own
// name cannot begin another line.
func showText(rec any) string {
	var out strings.Builder
	field := func(name string) string { return jq.StrOf(readcommon.FieldOf(rec, name)) }
	title := nonEmpty(field("severity"), findingPlace(rec), field("heading"), field("status"))
	fmt.Fprintln(&out, "Finding: "+core.FoldLine(strings.Join(title, " · ")))
	paragraph(&out, "", field("body"))
	paragraph(&out, "suggestion:", field("suggestion"))
	paragraph(&out, "rationale:", field("rationale"))
	fmt.Fprintln(&out)
	line := func(name, value string) {
		if value != "" {
			_, _ = fmt.Fprintf(&out, "%-10s %s\n", name, core.FoldLine(value))
		}
	}
	line("files", joined(listOf(rec, "files")))
	line("evidence", evidenceText(rec))
	line("rules", joined(listOf(rec, "kb")))
	repro := readcommon.FieldOf(rec, "reproduction")
	line("artifact", jq.StrOf(readcommon.FieldOf(repro, "path")))
	line("command", jq.StrOf(readcommon.FieldOf(repro, "command")))
	line("first seen", shortSHA(field("firstSeen")))
	line("last seen", shortSHA(field("lastSeen")))
	for _, event := range listOf(rec, "history") {
		at, what := jq.StrOf(readcommon.FieldOf(event, "at")), jq.StrOf(readcommon.FieldOf(event, "event"))
		line("history", strings.Join(nonEmpty(at, what), "  "))
	}
	line("sig", field("sig"))
	return out.String()
}

func findingPlace(rec any) string {
	path, line := jq.StrOf(readcommon.FieldOf(rec, "path")), readcommon.FieldOf(rec, "line")
	n, ok := readcommon.NumVal(line)
	if !ok || path == "" {
		return path
	}
	path = fmt.Sprintf("%s:%d", path, int64(n))
	if jq.StrOf(readcommon.FieldOf(rec, "side")) == "LEFT" {
		path += " (old file)"
	}
	return path
}

var rungs = map[string]string{
	"said":       "said: the agent's word alone",
	"pointed":    "pointed: it names the place",
	"walked":     "walked: it followed the code there",
	"ran":        "ran: it ran something to see it",
	"reproduced": "reproduced: a kept artifact shows it",
}

func evidenceText(rec any) string {
	rung := jq.StrOf(readcommon.FieldOf(rec, "rigor"))
	if means, ok := rungs[rung]; ok {
		rung = means
	}
	if jq.StrOf(readcommon.FieldOf(readcommon.FieldOf(rec, "verification"), "quote")) == "verified" {
		return strings.Join(nonEmpty(rung, "the quoted line is in the diff"), "; ")
	}
	return rung
}

// paragraph leads each line with a mark. Blanks would not do: a CI runner looks
// for its commands behind them.
func paragraph(out *strings.Builder, title, text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	fmt.Fprintln(out)
	if title != "" {
		fmt.Fprintln(out, title)
	}
	for line := range strings.Lines(strings.TrimRight(text, "\n")) {
		fmt.Fprintln(out, strings.TrimRight("  | "+strings.TrimRight(line, "\r\n"), " "))
	}
}

// listOf is empty where the record has no such list.
func listOf(rec any, name string) []any {
	if list, ok := readcommon.FieldOf(rec, name).([]any); ok {
		return list
	}
	return nil
}

func joined(items []any) string {
	names := make([]string, 0, len(items))
	for _, item := range items {
		names = append(names, jq.StrOf(item))
	}
	return strings.Join(names, ", ")
}

func nonEmpty(parts ...string) []string {
	kept := parts[:0]
	for _, part := range parts {
		if part != "" {
			kept = append(kept, part)
		}
	}
	return kept
}

func shortSHA(sha string) string {
	const shown, whole = 12, 40
	if len(sha) == whole {
		return sha[:shown]
	}
	return sha
}
