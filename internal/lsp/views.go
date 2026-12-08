package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/query"
	"github.com/stainless-code/verdict/internal/jq"
)

// The finding states and the untagged tier a list command filters by.
const (
	stateAll         = "all"
	stateTriaged     = "triaged"
	severityUntagged = "untagged"
)

// listArgument names the served bundle a list command reads, with the
// findings filters.
type listArgument struct {
	Root     string   `json:"root"`
	Bundle   string   `json:"bundle"`
	State    string   `json:"state"`
	Severity []string `json:"severity"`
}

// keeps reports whether a finding passes the filters. Triaged is every status
// but open, and an untagged finding has no severity.
func (a *listArgument) keeps(rec *record) bool {
	switch {
	case a.State == statusOpen && rec.Status != statusOpen:
		return false
	case a.State == stateTriaged && rec.Status == statusOpen:
		return false
	case len(a.Severity) == 0:
		return true
	case rec.Severity == "":
		return slices.Contains(a.Severity, severityUntagged)
	}
	return slices.Contains(a.Severity, rec.Severity)
}

// handleBundles answers every served bundle as `serve` lists it, plus the
// bundle each root publishes.
func (s *Server) handleBundles(ctx context.Context, msg *rpcMessage, params *executeCommandParams) {
	if len(params.Arguments) != 0 {
		s.refuseParams(msg.ID, params.Command+" takes no argument")
		return
	}
	s.stateMu.Lock()
	layer := s.layer
	selected := make([]any, 0, len(s.roots))
	for i := range s.roots {
		if state := s.states[s.roots[i].ID]; state != nil && state.bundle != "" && !state.absent {
			selected = append(selected, jq.NewObj("root", s.roots[i].ID, "bundle", state.bundle))
		}
	}
	s.stateMu.Unlock()
	view, err := layer.Bundles(ctx, "")
	if err != nil {
		s.failRead(ctx, msg.ID, err)
		return
	}
	view.Data.Set("selected", selected)
	s.writeEnvelope(msg.ID, core.RenderEnvelope(verbName, "", "", view.At, "", view.Warnings, view.Data, nil))
}

// handleFindings answers one bundle's findings grouped by file, each as
// `report` states it, with the range its diagnostic would carry.
func (s *Server) handleFindings(ctx context.Context, msg *rpcMessage, params *executeCommandParams) {
	arg, layer, root, ok := s.listTarget(msg, params)
	if !ok {
		return
	}
	detail, err := layer.Detail(ctx, root.ID, arg.Bundle)
	if err != nil {
		s.failList(ctx, msg.ID, &arg, err)
		return
	}
	var wire struct {
		Report struct {
			Items []json.RawMessage `json:"items"`
		} `json:"report"`
	}
	if err := decodeView(detail, &wire); err != nil {
		s.fail(msg.ID, err)
		return
	}
	diffs, err := (&job{s: s, layer: layer}).diffFiles(ctx, &root, arg.Bundle)
	if err != nil {
		s.failList(ctx, msg.ID, &arg, err)
		return
	}
	list := findingList{root: &root, byPath: map[string]int{}}
	for _, raw := range wire.Report.Items {
		if err := list.add(raw, &arg, diffs); err != nil {
			s.fail(msg.ID, err)
			return
		}
	}
	data := jq.NewObj(
		"root", root.ID,
		"bundle", arg.Bundle,
		"files", list.wire(),
		"matched", list.matched,
		"total", len(wire.Report.Items),
	)
	s.writeEnvelope(msg.ID, core.RenderEnvelope(verbName, detail.Repo, arg.Bundle, detail.At, "",
		detail.Warnings, data, nil))
}

// findingList groups report items by file, keeping the report's order.
type findingList struct {
	root    *servedRoot
	byPath  map[string]int
	files   []listedFile
	matched int
}

type listedFile struct {
	path     string
	findings []any
}

// add files one report item under its path. A finding with no file groups
// under the empty path; one whose path leaves the root is left out, as it is
// never published.
func (l *findingList) add(raw json.RawMessage, arg *listArgument, diffs map[string]diffFile) error {
	var rec record
	if err := json.Unmarshal(raw, &rec); err != nil {
		return &ioError{op: "decode finding", err: err}
	}
	if !arg.keeps(&rec) || unconfined(&rec) > 0 {
		return nil
	}
	item, err := jq.DecodeOrdered(raw)
	if err != nil {
		return &ioError{op: "decode finding", err: err}
	}
	var at any
	if f, ok := joinFinding(&rec, diffs); ok {
		at = lineRange(f.start, f.line)
	}
	i, seen := l.byPath[rec.Path]
	if !seen {
		i = len(l.files)
		l.byPath[rec.Path] = i
		l.files = append(l.files, listedFile{path: rec.Path})
	}
	l.files[i].findings = append(l.files[i].findings, jq.NewObj("range", at, "finding", item))
	l.matched++
	return nil
}

func (l *findingList) wire() []any {
	out := make([]any, 0, len(l.files))
	for _, f := range l.files {
		var uri any
		if f.path != "" {
			uri = l.root.uriFor(f.path)
		}
		out = append(out, jq.NewObj("path", f.path, "uri", uri, "findings", f.findings))
	}
	return out
}

// lineRange is the whole-line range of a 1-based line span.
func lineRange(start, end int) *jq.Obj {
	return jq.NewObj(
		"start", jq.NewObj("line", start-1, "character", 0),
		"end", jq.NewObj("line", end, "character", 0),
	)
}

// handleThreads answers one bundle's unresolved review threads from the feed
// `fetch` or `threads` last wrote: no host is called.
func (s *Server) handleThreads(ctx context.Context, msg *rpcMessage, params *executeCommandParams) {
	arg, layer, root, ok := s.listTarget(msg, params)
	if !ok {
		return
	}
	stored, err := layer.Threads(ctx, root.ID, arg.Bundle)
	if err != nil {
		s.failList(ctx, msg.ID, &arg, err)
		return
	}
	data, err := threadList(&root, stored)
	if err != nil {
		s.fail(msg.ID, err)
		return
	}
	data.Set("bundle", arg.Bundle)
	s.writeEnvelope(msg.ID, core.RenderEnvelope(verbName, "", arg.Bundle, core.NowUTC(s.cfg.Now()), "",
		nil, data, nil))
}

// threadList is the stored feed cut to its open threads. A bundle with no feed
// has none, and was never fetched.
func threadList(root *servedRoot, stored any) (*jq.Obj, error) {
	var feed struct {
		FetchedAt string            `json:"fetched_at"`
		Threads   []json.RawMessage `json:"threads"`
		Truncated bool              `json:"truncated"`
	}
	var fetchedAt any
	if obj, ok := stored.(*jq.Obj); ok {
		if err := json.Unmarshal([]byte(obj.MarshalCompact()), &feed); err != nil {
			return nil, &ioError{op: "decode threads", err: err}
		}
		fetchedAt = feed.FetchedAt
	}
	open, err := openThreads(root, feed.Threads)
	if err != nil {
		return nil, err
	}
	return jq.NewObj("root", root.ID, "fetched_at", fetchedAt, "truncated", feed.Truncated, "threads", open), nil
}

// openThreads is each unresolved thread with where it sits.
func openThreads(root *servedRoot, raws []json.RawMessage) ([]any, error) {
	open := []any{}
	for _, raw := range raws {
		var t placedThread
		if err := json.Unmarshal(raw, &t); err != nil {
			return nil, &ioError{op: "decode thread", err: err}
		}
		if t.Resolved {
			continue
		}
		item, err := jq.DecodeOrdered(raw)
		if err != nil {
			return nil, &ioError{op: "decode thread", err: err}
		}
		uri, at := t.place(root)
		open = append(open, jq.NewObj("uri", uri, "range", at, "thread", item))
	}
	return open, nil
}

// placedThread is the part of a thread that says where it sits.
type placedThread struct {
	Line      *int   `json:"line"`
	StartLine *int   `json:"start_line"`
	Path      string `json:"path"`
	Resolved  bool   `json:"resolved"`
}

// place is the thread's document and range. A path that leaves the root has
// neither, and a thread on the whole file has no range.
func (t *placedThread) place(root *servedRoot) (uri, at any) {
	if t.Path == "" || confineRel(t.Path) != nil {
		return nil, nil
	}
	if t.Line == nil || *t.Line <= 0 {
		return root.uriFor(t.Path), nil
	}
	start := *t.Line
	if t.StartLine != nil && *t.StartLine > 0 {
		start = min(start, *t.StartLine)
	}
	return root.uriFor(t.Path), lineRange(start, *t.Line)
}

// listTarget reads a list command's one argument as strictly as a write's and
// finds the served root it names. ok is false once answered.
func (s *Server) listTarget(msg *rpcMessage, params *executeCommandParams) (listArgument, ReadModel, servedRoot, bool) {
	arg, problem := listArgumentOf(params)
	if problem != "" {
		s.refuseParams(msg.ID, problem)
		return arg, nil, servedRoot{}, false
	}
	s.stateMu.Lock()
	layer, roots := s.layer, s.rootsSnapshot()
	s.stateMu.Unlock()
	for i := range roots {
		if roots[i].ID == arg.Root {
			return arg, layer, roots[i], true
		}
	}
	s.refuseBundle(msg.ID, &arg)
	return arg, nil, servedRoot{}, false
}

// listArgumentOf reads a list command's one argument; problem says what is
// wrong with it, or is empty.
func listArgumentOf(params *executeCommandParams) (arg listArgument, problem string) {
	usage := params.Command + ` takes one argument {"root", "bundle"}`
	if params.Command == CommandFindings {
		usage = params.Command + ` takes one argument {"root", "bundle", "severity", "state"}`
	}
	if detail, ok := decodeArgument(params.Arguments, &arg); !ok {
		return arg, usage + detail
	}
	filtered := arg.State != "" || arg.Severity != nil
	if arg.Root == "" || arg.Bundle == "" || (params.Command == CommandThreads && filtered) {
		return arg, usage
	}
	return arg, arg.badFilter(params.Command)
}

// badFilter names a filter value no finding can match, so a typo is refused
// rather than answered with an empty list.
func (a *listArgument) badFilter(command string) string {
	if !slices.Contains([]string{"", stateAll, statusOpen, stateTriaged}, a.State) {
		return command + ` state is "open", "triaged", or "all", got ` + quote(a.State)
	}
	known := []string{"critical", "important", "informational", severityUntagged}
	for _, severity := range a.Severity {
		if !slices.Contains(known, severity) {
			return command + ` severity is "critical", "important", "informational", or "untagged", got ` +
				quote(severity)
		}
	}
	return ""
}

func (s *Server) refuseBundle(id json.RawMessage, arg *listArgument) {
	s.refuse(id, &core.RefusalError{
		Code:    codeMissingBundle,
		Message: core.Msgf("lsp: no bundle %q under served root %q", arg.Bundle, arg.Root),
	})
}

func (s *Server) failList(ctx context.Context, id json.RawMessage, arg *listArgument, err error) {
	if errors.Is(err, query.ErrNotFound) {
		s.refuseBundle(id, arg)
		return
	}
	s.failRead(ctx, id, err)
}

func (s *Server) failRead(ctx context.Context, id json.RawMessage, err error) {
	if ctx.Err() != nil {
		s.writeError(id, rpcRequestCancelled, "request canceled", nil)
		return
	}
	s.fail(id, err)
}
