package lsp

import (
	"context"
	"encoding/json"
	"slices"
)

// positionEncodingUTF16 is LSP's mandatory default: every conforming client
// speaks it, so the server never negotiates another.
const positionEncodingUTF16 = "utf-16"

// capabilities advertises exactly what this session implements. A session
// that may not write advertises no code action and no write command.
// Workspace folder support is advertised only when the client's folders are
// the served roots; with --root the operator's roots are authoritative.
func capabilities(workspace, writable bool, client clientSupport) serverCapabilities {
	caps := serverCapabilities{
		PositionEncoding: positionEncodingUTF16,
		TextDocumentSync: textDocumentSync{
			OpenClose: true,
			Change:    textDocumentSyncFull,
			Save:      saveOptions{IncludeText: true},
		},
		HoverProvider: true,
		ExecuteCommandProvider: executeCommandOptions{Commands: []string{
			CommandRefresh, CommandBundles, CommandFindings, CommandThreads, CommandPatch, CommandPackTest,
		}},
	}
	if writable {
		// The options form is only for a client with literal support.
		caps.CodeActionProvider = true
		if client.literals {
			caps.CodeActionProvider = codeActionOptions{CodeActionKinds: []string{kindQuickFix}}
		}
		caps.ExecuteCommandProvider.Commands = append(caps.ExecuteCommandProvider.Commands,
			CommandAccept, CommandDismiss, CommandVerify, CommandPromote)
		if client.appliesPatches() {
			caps.ExecuteCommandProvider.Commands = append(caps.ExecuteCommandProvider.Commands, CommandApplyPatch)
		}
	}
	if workspace {
		caps.Workspace = &workspaceOptions{WorkspaceFolders: workspaceFoldersOptions{
			Supported: true, ChangeNotifications: true,
		}}
	}
	return caps
}

func (s *Server) handleInitialize(msg *rpcMessage, initialized, shutdown bool) {
	if len(msg.ID) == 0 {
		return
	}
	if initialized || shutdown {
		s.writeError(msg.ID, rpcInvalidRequest, "initialize was already received", nil)
		return
	}
	params, err := decodeInitialize(msg.Params)
	if err != nil {
		s.writeError(msg.ID, rpcInvalidParams, "invalid initialize params: "+err.Error(), nil)
		return
	}
	// Client roots are validated and resolved (filesystem walks) before
	// stateMu is taken; only the install happens under it.
	plan, adopt := s.clientRootPlan(&params)
	s.stateMu.Lock()
	s.initOpts = decodeInitOptions(params.InitializationOptions)
	client := decodeClient(params.Capabilities)
	s.client = client
	if adopt {
		s.installRoots(plan)
	}
	s.stateMu.Unlock()
	if adopt {
		s.warnRoots()
	}
	s.callMu.Lock()
	s.initialized = true
	s.callMu.Unlock()
	s.writeResult(msg.ID, initializeResult{
		Capabilities: capabilities(s.workspace, s.writable(), client),
		ServerInfo:   serverInfo{Name: serverName, Version: s.cfg.Version},
	})
	s.flushLogs()
}

// decodeInitialize reads initialize params; absent or null params are an
// empty request.
func decodeInitialize(raw json.RawMessage) (initializeParams, error) {
	var params initializeParams
	if len(raw) == 0 || string(raw) == jsonNull {
		return params, nil
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return params, &ioError{op: "decode initialize", err: err}
	}
	return params, nil
}

// decodeClient reads the client capabilities leniently: a member of the wrong
// type reads as unsaid and never fails initialize.
func decodeClient(raw json.RawMessage) clientSupport {
	var wire struct {
		TextDocument struct {
			CodeAction struct {
				Literals json.RawMessage `json:"codeActionLiteralSupport"`
			} `json:"codeAction"`
			Hover struct {
				ContentFormat []string `json:"contentFormat"`
			} `json:"hover"`
		} `json:"textDocument"`
		Workspace struct {
			WorkspaceEdit struct {
				ResourceOperations []string `json:"resourceOperations"`
				DocumentChanges    bool     `json:"documentChanges"`
			} `json:"workspaceEdit"`
			ApplyEdit bool `json:"applyEdit"`
		} `json:"workspace"`
	}
	// Unmarshal fills every member it can and reports the first it cannot.
	err := json.Unmarshal(raw, &wire)
	_ = err // the unreadable member stays unsaid
	literals, formats := wire.TextDocument.CodeAction.Literals, wire.TextDocument.Hover.ContentFormat
	edit := wire.Workspace.WorkspaceEdit
	return clientSupport{
		literals:        len(literals) > 0 && literals[0] == '{',
		plainHover:      len(formats) > 0 && !slices.Contains(formats, markupMarkdown),
		applyEdit:       wire.Workspace.ApplyEdit,
		documentChanges: edit.DocumentChanges,
		createFiles:     slices.Contains(edit.ResourceOperations, resourceCreate),
		deleteFiles:     slices.Contains(edit.ResourceOperations, resourceDelete),
	}
}

// clientReads is what the client said at initialize.
func (s *Server) clientReads() clientSupport {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.client
}

// decodeInitOptions reads the optional session preferences leniently: an
// unreadable value or an unknown key never fails initialize, and a key of the
// wrong type is ignored on its own.
func decodeInitOptions(raw json.RawMessage) initOptions {
	var wire map[string]json.RawMessage
	var opts initOptions
	if json.Unmarshal(raw, &wire) != nil {
		return opts
	}
	decodeOption(wire, "bundle", &opts.Bundle)
	decodeOption(wire, "showDeferred", &opts.ShowDeferred)
	return opts
}

// decodeOption sets *into from one key when the value has the right type.
func decodeOption[T any](wire map[string]json.RawMessage, key string, into *T) {
	var v T
	if raw, ok := wire[key]; ok && json.Unmarshal(raw, &v) == nil {
		*into = v
	}
}

// handleInitialized composes every root, publishes every path that carries
// a finding, and starts the watch pump.
func (s *Server) handleInitialized(ctx context.Context) {
	// The watcher starts before the first compose, so a bundle write lands
	// on one side or the other (see settleRoots).
	s.startPump(ctx)
	s.composeMu.Lock()
	s.stateMu.Lock()
	roots := s.rootsSnapshot()
	s.stateMu.Unlock()
	for i := range roots {
		s.compose(ctx, &roots[i], true)
	}
	s.stateMu.Lock()
	s.republishAll()
	s.stateMu.Unlock()
	s.composeMu.Unlock()
}

// handleShutdown refuses new requests at once, then lets in-flight calls
// finish for the grace period on a background goroutine, so the read loop
// keeps reading `$/cancelRequest` and `exit` meanwhile. Calls still running
// when the grace period ends are canceled and answer RequestCancelled; the
// shutdown answer (null) follows the last of them. An `exit` read during the
// drain ends the read loop at once and the process leaves when the drain
// does, so the wait is bounded by the grace period either way.
func (s *Server) handleShutdown(msg *rpcMessage) {
	s.callMu.Lock()
	s.shutdown = true
	s.callMu.Unlock()
	id := msg.ID
	if s.goDrain(func() {
		s.drain()
		s.stopPump()
		s.writeResult(id, nil)
	}) {
		return
	}
	// The session is already tearing down (a frame the plain Serve's read
	// goroutine dispatched late): teardown cancels and awaits every call, so
	// there is nothing left to drain, but the request is still answered.
	s.writeResult(id, nil)
}

// exitResult is the session's result on `exit`: nil after shutdown, the LSP
// contract's abnormal exit otherwise.
func (s *Server) exitResult() error {
	s.callMu.Lock()
	defer s.callMu.Unlock()
	s.exited = true
	if !s.shutdown {
		return ErrExitWithoutShutdown
	}
	return nil
}
