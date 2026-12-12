package lsp

import (
	"context"
	"encoding/json"
	"slices"
)

// positionEncodingUTF16 is LSP's mandatory default: every conforming client
// speaks it, so the server never negotiates another.
const positionEncodingUTF16 = "utf-16"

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
	_ = err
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

func (s *Server) clientReads() clientSupport {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.client
}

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

func decodeOption[T any](wire map[string]json.RawMessage, key string, into *T) {
	var v T
	if raw, ok := wire[key]; ok && json.Unmarshal(raw, &v) == nil {
		*into = v
	}
}

func (s *Server) handleInitialized(ctx context.Context) {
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
	s.writeResult(id, nil)
}

func (s *Server) exitResult() error {
	s.callMu.Lock()
	defer s.callMu.Unlock()
	s.exited = true
	if !s.shutdown {
		return ErrExitWithoutShutdown
	}
	return nil
}
