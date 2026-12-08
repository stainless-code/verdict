package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	fixcore "github.com/stainless-code/verdict/internal/core/fix"
	"github.com/stainless-code/verdict/internal/jq"
)

// The workspace edit resource operations a patch can need.
const (
	resourceCreate = "create"
	resourceDelete = "delete"
)

const (
	applyLabel = "verdict: apply the fix patch"

	keyRoot   = "root"
	keyBundle = "bundle"
	keySHA256 = "sha256"
	keyPath   = "path"
	keyURI    = "uri"
	keyOp     = "op"
	keyState  = "state"
	keyPatch  = "patch"
)

// patchArgument names the bundle whose fix.patch a command reads.
type patchArgument struct {
	Root   string `json:"root"`
	Bundle string `json:"bundle"`
	// SHA256 holds an apply to the patch the client previewed.
	SHA256 string `json:"sha256,omitempty"`
}

// patchCall is one patch command planned against a served bundle.
type patchCall struct {
	plan *fixcore.Plan
	arg  patchArgument
	root servedRoot
}

type textEdit struct {
	NewText string   `json:"newText"`
	Range   lspRange `json:"range"`
}

type editedDocument struct {
	Version *int   `json:"version"`
	URI     string `json:"uri"`
}

type documentEdit struct {
	TextDocument editedDocument `json:"textDocument"`
	Edits        []textEdit     `json:"edits"`
}

type resourceOptions struct {
	Overwrite      bool `json:"overwrite"`
	IgnoreIfExists bool `json:"ignoreIfExists"`
}

type resourceEdit struct {
	Options *resourceOptions `json:"options,omitempty"`
	Kind    string           `json:"kind"`
	URI     string           `json:"uri"`
}

type workspaceEdit struct {
	DocumentChanges []any `json:"documentChanges"`
}

type applyEditParams struct {
	Label string        `json:"label"`
	Edit  workspaceEdit `json:"edit"`
}

// handlePatch answers what applying the bundle's fix.patch would do, each
// file's text before and after. It writes nothing.
func (s *Server) handlePatch(ctx context.Context, msg *rpcMessage, params *executeCommandParams) {
	call, ok := s.planPatch(ctx, msg, params)
	if !ok {
		return
	}
	files := make([]any, 0, len(call.plan.Files))
	for i := range call.plan.Files {
		files = append(files, call.previewRow(&call.plan.Files[i]))
	}
	data := jq.NewObj(keyRoot, call.root.ID, keyBundle, call.arg.Bundle, keySHA256, call.plan.SHA256,
		"ready", call.plan.Stale() == nil, keyPatch, files)
	s.writeEnvelope(msg.ID, core.RenderEnvelope(verbName, "", call.arg.Bundle, core.NowUTC(s.cfg.Now()), "",
		nil, data, nil))
}

func (c *patchCall) previewRow(f *fixcore.PlannedFile) any {
	row := jq.NewObj(keyPath, f.Path, keyURI, c.root.uriFor(f.Path), keyOp, f.Op, keyState, f.State)
	if f.Reason != "" {
		row.Set("reason", f.Reason)
	}
	if f.Before != nil {
		row.Set("before", *f.Before)
	}
	if f.After != nil {
		row.Set("after", *f.After)
	}
	return row
}

// handleApplyPatch hands the fix.patch to the editor as one
// workspace/applyEdit. The server writes no file: the editor does, into its own
// buffers.
func (s *Server) handleApplyPatch(ctx context.Context, msg *rpcMessage, params *executeCommandParams) {
	if !s.mayWrite(msg, params.Command) {
		return
	}
	client := s.clientReads()
	if !client.appliesPatches() {
		s.refuseParams(msg.ID, params.Command+
			" needs an editor that supports workspace/applyEdit with versioned documentChanges")
		return
	}
	call, ok := s.planPatch(ctx, msg, params)
	if !ok {
		return
	}
	if ref := call.refusal(); ref != nil {
		s.refuse(msg.ID, ref)
		return
	}
	edit, problem := s.editFor(client, call)
	if problem != "" {
		s.refuseParams(msg.ID, params.Command+": "+problem)
		return
	}
	reply, err := s.ask(ctx, methodApplyEdit, applyEditParams{Label: applyLabel, Edit: edit})
	if err != nil {
		s.writeError(msg.ID, rpcRequestCancelled, "request canceled", nil)
		return
	}
	if ref := unapplied(reply); ref != nil {
		s.refuse(msg.ID, ref)
		return
	}
	s.answerApplied(msg, call)
}

func (s *Server) answerApplied(msg *rpcMessage, call *patchCall) {
	files := make([]any, 0, len(call.plan.Files))
	for i := range call.plan.Files {
		f := &call.plan.Files[i]
		files = append(files, jq.NewObj(keyPath, f.Path, keyURI, call.root.uriFor(f.Path), keyOp, f.Op,
			keyState, fixcore.StateApplied))
	}
	s.showMessage(msgInfo, "verdict: applied the fix patch to "+countFiles(len(files))+"; review and save")
	data := jq.NewObj(keyRoot, call.root.ID, keyBundle, call.arg.Bundle, keySHA256, call.plan.SHA256,
		keyPatch, files)
	s.writeEnvelope(msg.ID, core.RenderEnvelope(verbName, "", call.arg.Bundle, core.NowUTC(s.cfg.Now()), "",
		nil, data, nil))
}

func countFiles(n int) string {
	if n == 1 {
		return "1 file"
	}
	return strconv.Itoa(n) + " files"
}

// refusal is why this plan must not be applied: it is not the patch the client
// previewed, or a file is not at the patch's base.
func (c *patchCall) refusal() *core.RefusalError {
	ref := c.moved()
	if ref != nil {
		ref.PatchApplied = c.plan.Applied()
	}
	return ref
}

func (c *patchCall) moved() *core.RefusalError {
	if c.arg.SHA256 != "" && c.arg.SHA256 != c.plan.SHA256 {
		return fixcore.StalePatch("lsp: fix.patch changed since it was previewed")
	}
	f := c.plan.Stale()
	if f == nil {
		return nil
	}
	why := f.Reason
	if f.State == fixcore.StateApplied {
		why = "already holds the patched content"
	}
	return fixcore.StalePatch(core.Msgf("lsp: nothing applied: %s %s", f.Path, why))
}

// unapplied is the refusal for an editor that did not take the edit.
func unapplied(reply rpcReply) *core.RefusalError {
	var result struct {
		FailureReason string `json:"failureReason"`
		Applied       bool   `json:"applied"`
	}
	var why string
	switch {
	case reply.Error != nil:
		why = reply.Error.Message
	case json.Unmarshal(reply.Result, &result) != nil:
		why = "its answer is not readable"
	case result.Applied:
		return nil
	default:
		why = result.FailureReason
	}
	if why == "" {
		why = "no reason given"
	}
	return fixcore.StalePatch(core.Msgf("lsp: the editor did not apply the patch (%s); check the files it names", why))
}

// planPatch reads a patch command's argument and plans the bundle's fix.patch
// against the checkout and the open buffers. false once answered.
func (s *Server) planPatch(
	ctx context.Context, msg *rpcMessage, params *executeCommandParams,
) (*patchCall, bool) {
	arg, ok := s.decodePatch(msg, params)
	if !ok {
		return nil, false
	}
	target, ok := s.writeTarget(msg, findingArgument{Root: arg.Root, Bundle: arg.Bundle})
	if !ok {
		return nil, false
	}
	s.stateMu.Lock()
	root := rootIn(s.rootsSnapshot(), arg.Root)
	s.stateMu.Unlock()
	if root.ID == "" {
		s.refuseBundle(msg.ID, &listArgument{Root: arg.Root, Bundle: arg.Bundle})
		return nil, false
	}
	if ref := fixcore.CheckLocalPatch(ctx, target.rootPath, target.dir); ref != nil {
		if ctx.Err() != nil {
			s.writeError(msg.ID, rpcRequestCancelled, "request canceled", nil)
			return nil, false
		}
		s.refuse(msg.ID, ref)
		return nil, false
	}
	plan, ref := fixcore.PlanPatch(target.rootPath, target.dir, func(rel string) []fixcore.Buffer {
		return s.buffersOf(&root, rel)
	})
	if ref != nil {
		s.refuse(msg.ID, ref)
		return nil, false
	}
	return &patchCall{plan: plan, arg: arg, root: root}, true
}

// decodePatch reads a patch command's argument. Only an apply takes sha256.
func (s *Server) decodePatch(msg *rpcMessage, params *executeCommandParams) (patchArgument, bool) {
	var arg patchArgument
	applies := params.Command == CommandApplyPatch
	detail, ok := decodeArgument(params.Arguments, &arg)
	if ok && arg.Root != "" && arg.Bundle != "" && (applies || arg.SHA256 == "") {
		return arg, true
	}
	fields := `{"root", "bundle"}`
	if applies {
		fields = `{"root", "bundle", "sha256"}`
	}
	s.refuseParams(msg.ID, params.Command+" takes one argument "+fields+detail)
	return patchArgument{}, false
}

// openCopy is one open document that may be the file a patch names.
type openCopy struct {
	// names are its root-relative spellings, as opened and as resolved.
	names   []string
	buffers []fixcore.Buffer
}

// buffersOf is every open buffer on one file of a root, the one an edit names
// first: a document spelled exactly so, else one the filesystem says is the
// same file, which a case-insensitive volume makes of two spellings.
func (s *Server) buffersOf(root *servedRoot, rel string) []fixcore.Buffer {
	var exact, aliased []fixcore.Buffer
	for _, c := range s.copiesFolding(root, rel) {
		switch {
		case slices.Contains(c.names, rel):
			exact = append(exact, c.buffers...)
		case mayBeSameFile(root.Path, rel, c.names):
			aliased = append(aliased, c.buffers...)
		}
	}
	return append(exact, aliased...)
}

// copiesFolding snapshots, under one lock, the open documents whose spelling
// matches rel ignoring case: candidates only.
func (s *Server) copiesFolding(root *servedRoot, rel string) []openCopy {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	folds := func(name string) bool { return strings.EqualFold(name, rel) }
	var out []openCopy
	for _, key := range slices.Sorted(maps.Keys(s.docs)) {
		doc := s.docs[key]
		if names := namesOf(root, doc); slices.ContainsFunc(names, folds) {
			out = append(out, openCopy{names: names, buffers: doc.copies()})
		}
	}
	return out
}

func namesOf(root *servedRoot, doc *document) []string {
	var names []string
	if spelled, err := root.relFromURI(doc.uri); err == nil {
		names = append(names, spelled)
	}
	if resolved, err := root.relFromPhysical(doc.physical); err == nil {
		names = append(names, resolved)
	}
	return names
}

// copies is every buffer an edit of this document must match, the publish
// spelling first. A merged spelling released its text; only the publish
// spelling without text means the buffer is unknown.
func (d *document) copies() []fixcore.Buffer {
	others := slices.DeleteFunc(slices.Sorted(maps.Keys(d.bufs)), func(uri string) bool { return uri == d.uri })
	var out []fixcore.Buffer
	for _, uri := range append([]string{d.uri}, others...) {
		if b := d.bufs[uri]; b != nil && (b.hasText || uri == d.uri) {
			out = append(out, fixcore.Buffer{URI: uri, Text: b.text, Version: b.version, Known: b.hasText})
		}
	}
	return out
}

// mayBeSameFile reports that one of names is the file at rel under root, or
// that the disk holds neither and so cannot say: an unsaved new file then
// refuses the create, whatever case it is spelled in.
func mayBeSameFile(root, rel string, names []string) bool {
	stat := func(name string) (os.FileInfo, error) { return os.Stat(filepath.Join(root, filepath.FromSlash(name))) }
	want, wantErr := stat(rel)
	return slices.ContainsFunc(names, func(name string) bool {
		got, err := stat(name)
		if errors.Is(wantErr, fs.ErrNotExist) && errors.Is(err, fs.ErrNotExist) {
			return true
		}
		return wantErr == nil && err == nil && os.SameFile(want, got)
	})
}

const noResourceOps = "this editor cannot create or delete files through workspace/applyEdit"

// editFor renders a ready plan as one versioned workspace edit; problem says
// what the client cannot do.
func (s *Server) editFor(client clientSupport, call *patchCall) (workspaceEdit, string) {
	var edit workspaceEdit
	for i := range call.plan.Files {
		f := &call.plan.Files[i]
		target := editedDocument{URI: call.root.uriFor(f.Path)}
		if f.Open != nil {
			target = editedDocument{URI: f.Open.URI, Version: &f.Open.Version}
		}
		if !edit.add(client, f, target) {
			return workspaceEdit{}, noResourceOps
		}
	}
	return edit, ""
}

// add appends one file's change; false means the client cannot make it.
func (w *workspaceEdit) add(client clientSupport, f *fixcore.PlannedFile, target editedDocument) bool {
	switch f.Op {
	case fixcore.OpCreate:
		if !client.createFiles {
			return false
		}
		w.create(*f.After, target)
	case fixcore.OpDelete:
		if !client.deleteFiles {
			return false
		}
		w.remove(target)
	default:
		w.DocumentChanges = append(w.DocumentChanges, documentEdit{
			TextDocument: target, Edits: []textEdit{{NewText: *f.After, Range: lspRange{End: endOf(*f.Before)}}},
		})
	}
	return true
}

func (w *workspaceEdit) create(text string, target editedDocument) {
	w.DocumentChanges = append(w.DocumentChanges, resourceEdit{
		Kind: resourceCreate, URI: target.URI, Options: &resourceOptions{},
	})
	if text != "" {
		w.DocumentChanges = append(w.DocumentChanges,
			documentEdit{TextDocument: target, Edits: []textEdit{{NewText: text}}})
	}
}

// remove deletes a file. The delete operation carries no version, so an open
// file's goes ahead of it on an edit that changes nothing.
func (w *workspaceEdit) remove(target editedDocument) {
	if target.Version != nil {
		w.DocumentChanges = append(w.DocumentChanges, documentEdit{TextDocument: target, Edits: []textEdit{}})
	}
	w.DocumentChanges = append(w.DocumentChanges, resourceEdit{Kind: resourceDelete, URI: target.URI})
}

// endOf is the position after a text's last character, counting the three line
// terminators LSP does.
func endOf(text string) position {
	line, start := 0, 0
	for i := 0; i < len(text); i++ {
		if text[i] != '\r' && text[i] != '\n' {
			continue
		}
		if text[i] == '\r' && i+1 < len(text) && text[i+1] == '\n' {
			i++
		}
		line, start = line+1, i+1
	}
	return position{Line: line, Character: utf16Len(text[start:])}
}

// patchActions offers, for each bundle whose fix.patch touches a finding's
// file, to apply it.
func (s *Server) patchActions(shown []shownFinding) []codeAction {
	s.stateMu.Lock()
	layer := s.layer
	s.stateMu.Unlock()
	seen := map[string]bool{}
	var out []codeAction
	for i := range shown {
		data := shown[i].diag.Data
		id := data.Root + "\x00" + data.Bundle
		if seen[id] {
			continue
		}
		paths := patchedPaths(layer, &data)
		if !touches(paths, &shown[i]) {
			continue
		}
		seen[id] = true
		title := "verdict: apply the fix patch (" + countFiles(len(paths)) + ")"
		out = append(out, codeAction{
			Title:       title,
			Kind:        kindQuickFix,
			Diagnostics: []Diagnostic{shown[i].diag},
			Command: command{
				Title: title, Command: CommandApplyPatch,
				Arguments: []actionArgument{{Root: data.Root, Bundle: data.Bundle}},
			},
		})
	}
	return out
}

// patchedPaths are the files the finding's bundle has a patch for, if any.
func patchedPaths(layer ReadModel, data *diagnosticData) []string {
	_, dir, err := layer.ResolveBundle(data.Root, data.Bundle)
	if err != nil {
		return nil
	}
	paths, ref := fixcore.PatchPaths(dir)
	if ref != nil {
		return nil
	}
	return paths
}

// touches reports a patch that changes the finding's file.
func touches(paths []string, shown *shownFinding) bool {
	found, ok := shown.finding.Record.Get(keyPath)
	file, text := found.(string)
	return ok && text && slices.Contains(paths, file)
}
