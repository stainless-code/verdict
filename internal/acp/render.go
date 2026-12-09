package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/query"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/untrusted"
)

const (
	cmdBundles  = "bundles"
	cmdFindings = "findings"
	cmdFinding  = "finding"
	cmdCopy     = "copy"
	// The caps bound stored text before it is sanitized: a listing summary, a
	// finding body, a field, and a warning line.
	excerptRunes = 160
	bodyRunes    = 4000
	fieldRunes   = 200
	warnRunes    = 300
	// fenceMin is the shortest code fence Markdown allows.
	fenceMin = 3
	sigHint  = "bundle name and finding sig (a short prefix works)"
	// noFinding answers a sig the bundle does not hold; a withheld finding
	// answers the same, so the chat never says which of the two it was.
	noFinding = "no such finding (or it is withheld)"
)

// command is one slash command: the usage a user types, the hint an editor
// shows, and how many arguments it takes. The same table feeds the advertised
// commands, the help answer, and the dispatch.
type command struct {
	name, args, hint, desc string
	min, max               int
}

func commands() []command {
	return []command{
		{
			cmdBundles, "[pattern]", "bundle name pattern, e.g. local-*",
			"List the review bundles under the served root", 0, 1,
		},
		{
			cmdFindings, "<bundle>", "bundle name; optional when the root holds one bundle",
			"List a bundle's findings, ranked, with their evidence rungs", 0, 1,
		},
		{cmdFinding, "<bundle> <sig>", sigHint, "Show one finding in full", 2, 2},
		{
			cmdCopy, "<bundle> <sig>", sigHint,
			"Print a finding's Prompt for AI agent and its verdict triage command", 2, 2,
		},
	}
}

func (c *command) usage() string { return "/" + c.name + " " + c.args }

// availableCommands is the available_commands_update payload.
func availableCommands() []map[string]any {
	all := commands()
	out := make([]map[string]any, 0, len(all))
	for i := range all {
		out = append(out, map[string]any{
			"name": all[i].name, "description": all[i].desc, "input": map[string]string{"hint": all[i].hint},
		})
	}
	return out
}

// lookup finds the command a prompt's first word names.
func lookup(word string) (*command, bool) {
	all := commands()
	for i := range all {
		if "/"+all[i].name == word {
			return &all[i], true
		}
	}
	return nil, false
}

// compose answers one prompt as markdown chunks, by the same query-layer reads
// the extension methods make. Text that is not a command gets the help answer,
// and a refusal is an answer too: only a failed read returns an error.
func (s *Server) compose(ctx context.Context, text string) ([]string, error) {
	cmd, args, reply := parse(text)
	if cmd == nil {
		return reply, nil
	}
	if cmd.name == cmdFindings && len(args) == 0 {
		return s.defaultFindings(ctx)
	}
	view, err := s.read(ctx, cmd.name, args)
	if quiet(cmd.name, view, err) || s.missingFinding(ctx, cmd.name, args, err) {
		return refusedChunks("not-found", noFinding, ""), nil
	}
	ans, early, err := load(view, err)
	if ans == nil {
		return early, err
	}
	return ans.render(cmd.name), nil
}

// parse reads a prompt as a command with its arguments, or returns the answer
// to give instead: help for text that is no command, usage for a wrong arity.
func parse(text string) (*command, []string, []string) {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return nil, nil, helpChunks()
	}
	cmd, ok := lookup(fields[0])
	if !ok {
		return nil, nil, helpChunks()
	}
	args := fields[1:]
	if len(args) < cmd.min || len(args) > cmd.max {
		return nil, nil, []string{"Usage: " + value(cmd.usage()) + lineBreak}
	}
	return cmd, args, nil
}

// read makes the query-layer read one command names: the same read, with the
// same refusals, as the matching verdict/ extension method.
//
//nolint:wrapcheck // the layer's typed refusal is the product error load renders.
func (s *Server) read(ctx context.Context, name string, args []string) (*query.View, error) {
	switch name {
	case cmdFindings:
		return s.layer.Detail(ctx, s.rootID, args[0])
	case cmdFinding:
		return s.layer.Show(ctx, s.rootID, args[0], args[1])
	case cmdCopy:
		return s.layer.Copy(ctx, s.rootID, args[0], args[1])
	}
	pattern := ""
	if len(args) > 0 {
		pattern = args[0]
	}
	return s.layer.Bundles(ctx, pattern)
}

// quiet reports a /finding read of a policy-withheld finding. findings/get
// answers it for a named sig, but the chat refuses it as /copy does, so no
// chat answer ever prints a withheld finding's text.
func quiet(name string, view *query.View, err error) bool {
	if err != nil || name != cmdFinding {
		return false
	}
	item, _ := view.Data.Get("item")
	return readcommon.WithheldSource(item) != ""
}

// missingFinding reports a /finding or /copy whose read found no record in a
// bundle that exists: the layer answers not-found for both a missing bundle
// and an unknown or withheld sig, so one more read of the bundle tells them
// apart. A missing bundle keeps its own answer.
func (s *Server) missingFinding(ctx context.Context, name string, args []string, err error) bool {
	if name != cmdFinding && name != cmdCopy || !errors.Is(err, query.ErrNotFound) {
		return false
	}
	_, derr := s.layer.Detail(ctx, s.rootID, args[0])
	return !errors.Is(derr, query.ErrNotFound)
}

// defaultFindings serves /findings with no bundle. The query layer exposes no
// "latest" and a bundle row carries no timestamp, so none is invented: the
// only bundle is used, and several are listed for the user to choose from.
func (s *Server) defaultFindings(ctx context.Context) ([]string, error) {
	view, err := s.layer.Bundles(ctx, "")
	ans, early, err := load(view, err)
	if ans == nil {
		return early, err
	}
	// Only a complete listing of exactly one bundle names the default: a
	// capped or partial one may hide others, so it is shown, with its
	// warnings, for the user to choose from.
	if len(ans.Rows) != 1 || ans.incomplete() {
		chunks := ans.render(cmdBundles)
		if len(ans.Rows) > 0 {
			chunks = append(chunks, "Name one with "+value("/findings <bundle>")+".\n")
		}
		return chunks, nil
	}
	view, err = s.layer.Detail(ctx, s.rootID, ans.Rows[0].Bundle)
	ans, early, err = load(view, err)
	if ans == nil {
		return early, err
	}
	return ans.render(cmdFindings), nil
}

// load decodes one composed view into the fields the markdown reads. A typed
// refusal (a missing bundle, a traversal name, an unknown sig) comes back as
// the answer chunks; any other failure comes back as the error.
func load(view *query.View, err error) (*answer, []string, error) {
	if err != nil {
		if ref, ok := errors.AsType[*core.RefusalError](err); ok {
			return nil, refusedChunks(ref.Code, ref.Message, core.RefusalHint(ref)), nil
		}
		if errors.Is(err, query.ErrNotFound) {
			return nil, refusedChunks("not-found", notFoundMessage, ""), nil
		}
		return nil, nil, err
	}
	var ans answer
	if err := json.Unmarshal(viewResult(view), &ans); err != nil {
		return nil, nil, jq.Sealed("decode view", err)
	}
	return &ans, nil, nil
}

func refusedChunks(refCode, message, hint string) []string {
	text := "**Refused** — " + value(refCode) + ": " + untrusted.InlineProse(message) + lineBreak
	if hint != "" {
		text += lineBreak + untrusted.InlineProse(hint) + lineBreak
	}
	return []string{text}
}

func helpChunks() []string {
	chunks := []string{"I answer read-only questions about this checkout's review bundles, without calling a model. Commands:\n\n"}
	all := commands()
	for i := range all {
		chunks = append(chunks, "- "+value(all[i].usage())+" — "+all[i].desc+lineBreak)
	}
	return chunks
}

// answer is the union of the four views' fields the markdown reads.
type answer struct {
	Report struct {
		Items []findingRow `json:"items"`
	} `json:"report"`
	Item     *findingRow `json:"item"`
	Fix      *fixRow     `json:"fix"`
	Repo     string      `json:"repo"`
	Pr       string      `json:"pr"`
	Prompt   string      `json:"prompt"`
	Triage   string      `json:"triage"`
	Rows     []bundleRow `json:"rows"`
	Warnings []string    `json:"warnings"`
	// Truncated and Partial are the listing's completeness receipt: the bundle
	// cap or an unreadable bundle leaves rows out.
	Truncated bool `json:"truncated"`
	Partial   bool `json:"partial"`
}

// incomplete reports a listing that may hold bundles it does not show.
func (a *answer) incomplete() bool { return a.Truncated || a.Partial }

type bundleRow struct {
	Open      *int   `json:"open"`
	Deferred  *int   `json:"deferred"`
	Addressed *int   `json:"addressed"`
	Terminal  *int   `json:"terminal"`
	Bundle    string `json:"bundle"`
	Repo      string `json:"repo"`
}

// fixRow is the per-finding block /finding reads beside the record: the view
// already publishes the locator there, as it does on every listed item.
type fixRow struct {
	Locator string `json:"locator"`
}

type findingRow struct {
	Brief    *brief `json:"brief"`
	Locator  string `json:"locator"`
	Sig      string `json:"sig"`
	Severity string `json:"severity"`
	Rigor    string `json:"rigor"`
	Status   string `json:"status"`
	Body     string `json:"body"`
}

type brief struct {
	Outcome   string   `json:"outcome"`
	Approach  string   `json:"approach"`
	Questions []string `json:"questions"`
}

func (a *answer) render(name string) []string {
	var chunks []string
	switch name {
	case cmdBundles:
		chunks = a.bundleChunks()
	case cmdFindings:
		chunks = a.findingsChunks()
	case cmdFinding:
		chunks = a.findingChunks()
	case cmdCopy:
		chunks = a.copyChunks()
	}
	if len(a.Warnings) > 0 {
		chunks = append(chunks, "\n**Warnings**\n\n")
		for _, w := range a.Warnings {
			chunks = append(chunks, "- "+untrusted.InlineProse(untrusted.CapRunes(w, warnRunes))+lineBreak)
		}
	}
	return chunks
}

func (a *answer) bundleChunks() []string {
	if len(a.Rows) == 0 {
		return []string{"No review bundles under the served root.\n"}
	}
	chunks := []string{fmt.Sprintf("**Bundles** (%d)\n\n", len(a.Rows))}
	for i := range a.Rows {
		chunks = append(chunks, a.Rows[i].line())
	}
	return chunks
}

func (r *bundleRow) line() string {
	line := "- " + value(r.Bundle)
	if r.Repo != "" {
		line += " — " + untrusted.InlineProse(untrusted.CapRunes(r.Repo, fieldRunes))
	}
	if r.Open == nil {
		return line + " · unreadable\n"
	}
	return line + fmt.Sprintf(" · open %d · deferred %d · addressed %d · terminal %d\n",
		*r.Open, deref(r.Deferred), deref(r.Addressed), deref(r.Terminal))
}

func (a *answer) findingsChunks() []string {
	where := value(a.Pr)
	if a.Repo != "" {
		where += " (" + untrusted.InlineProse(untrusted.CapRunes(a.Repo, fieldRunes)) + ")"
	}
	items := a.Report.Items
	if len(items) == 0 {
		return []string{"No findings in " + where + ".\n"}
	}
	chunks := []string{fmt.Sprintf("**Findings in %s** — %d\n\n", where, len(items))}
	for i := range items {
		f := &items[i]
		chunks = append(chunks, fmt.Sprintf("%d. **%s** %s — %s\n   %s · %s · %s\n",
			i+1, word(f.Severity), value(locatorOf(f.Locator)), excerpt(f.Body),
			value(readcommon.Prefix(f.Sig)), word(f.Rigor), word(f.Status)))
	}
	return chunks
}

func (a *answer) findingChunks() []string {
	f := a.Item
	if f == nil {
		return refusedChunks("not-found", noFinding, "")
	}
	chunks := []string{
		fmt.Sprintf("**%s** finding %s in %s\n\n", word(f.Severity), value(readcommon.Prefix(f.Sig)), value(a.Pr)),
		fmt.Sprintf("%s · rigor %s · %s\n\n", value(locatorOf(a.fixLocator(f))), word(f.Rigor), word(f.Status)),
		prose(f.Body) + lineBreak,
	}
	if f.Brief != nil {
		chunks = append(chunks, f.Brief.chunks()...)
	}
	return chunks
}

func (b *brief) chunks() []string {
	var chunks []string
	if b.Outcome != "" {
		chunks = append(chunks, "\n**Required outcome:** "+prose(b.Outcome)+lineBreak)
	}
	if b.Approach != "" {
		chunks = append(chunks, "\n**Suggested approach:** "+prose(b.Approach)+lineBreak)
	}
	for _, q := range b.Questions {
		chunks = append(chunks, "\n**Open question:** "+prose(q)+lineBreak)
	}
	return chunks
}

func (a *answer) copyChunks() []string {
	chunks := []string{"**Prompt for AI agent**\n\n"}
	if a.Prompt == "" {
		chunks = append(chunks, "This finding records no brief, so there is no prompt.\n")
	} else {
		chunks = append(chunks, fence(a.Prompt, typeText))
	}
	return append(chunks, "\n**Triage command**\n\n", fence(a.Triage, "sh"))
}

// fixLocator is the locator the show view publishes for the finding, falling
// back to the item's own when a view carries no fix block.
func (a *answer) fixLocator(f *findingRow) string {
	if a.Fix != nil {
		return a.Fix.Locator
	}
	return f.Locator
}

// locatorOf reads one published locator: path[:line], a section's heading, or
// "?" when the view published none, so a code span is never empty.
func locatorOf(published string) string {
	if published == "" {
		return "?"
	}
	return published
}

func deref(n *int) int {
	if n == nil {
		return 0
	}
	return *n
}

// value renders one stored value as a capped code span.
func value(stored string) string {
	return untrusted.CodeSpan(untrusted.CapRunes(stored, fieldRunes))
}

// word renders a stored word (a severity, a rigor rung, a status) as is when
// it is a plain lowercase one, and as a code span when it is anything else.
func word(stored string) string {
	for _, r := range stored {
		if (r < 'a' || r > 'z') && r != '-' && r != '_' {
			return value(stored)
		}
	}
	if stored == "" {
		return "?"
	}
	return stored
}

// prose renders a stored body, one sanitized paragraph per line.
func prose(body string) string {
	var out []string
	for line := range strings.SplitSeq(untrusted.CapRunes(body, bodyRunes), lineBreak) {
		if text := untrusted.Paragraph(line); text != "" {
			out = append(out, text)
		}
	}
	return strings.Join(out, "\n\n")
}

// excerpt is a finding body's first non-blank line, capped, for a listing.
func excerpt(body string) string {
	for line := range strings.SplitSeq(body, lineBreak) {
		if strings.TrimSpace(line) != "" {
			return untrusted.InlineProse(untrusted.CapRunes(strings.TrimSpace(line), excerptRunes))
		}
	}
	return ""
}

// fence renders a fenced block whose delimiter is longer than any backtick run
// in the text, so stored content cannot close it early.
func fence(text, lang string) string {
	text = untrusted.Flatten(text)
	delim := untrusted.FenceFor(text, fenceMin)
	return delim + lang + lineBreak + text + lineBreak + delim + lineBreak
}
