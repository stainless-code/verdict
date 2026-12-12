package lsp

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
)

type docRef struct {
	key      string
	physical string
	roots    []servedRoot
}

func (s *Server) refFor(uri, physical string) (docRef, bool) {
	host, p, err := absFromURI(uri, s.windows)
	if err != nil {
		return docRef{}, false
	}
	ref := docRef{key: pathIdentity(host, p, s.windows), physical: physical}
	first := true
	for i := range s.roots {
		root := &s.roots[i]
		rel, ok := s.relOf(root, uri, physical)
		if !ok {
			continue
		}
		if first {
			ref.key, first = root.fileKey(rel), false
		}
		ref.roots = append(ref.roots, *root)
	}
	return ref, true
}

func (s *Server) relOf(root *servedRoot, uri, physical string) (string, bool) {
	if rel, err := root.relFromURI(uri); err == nil {
		return rel, true
	}
	if rel, err := root.relFromPhysical(physical); err == nil {
		return rel, true
	}
	return "", false
}

func (s *Server) physicalOfURI(uri string) string {
	host, p, err := absFromURI(uri, s.windows)
	if err != nil || host != "" {
		return ""
	}
	phys, _ := s.physicalOf(p)
	return phys
}

func (s *Server) handleDidOpen(ctx context.Context, msg *rpcMessage) {
	var params didOpenParams
	if json.Unmarshal(msg.Params, &params) != nil {
		return
	}
	item := params.TextDocument
	physical := s.physicalOfURI(item.URI)
	defer s.flushLogs()
	s.stateMu.Lock()
	ref, ok := s.refFor(item.URI, physical)
	var doc *document
	if ok {
		doc = s.admitDoc(ref.key, item.URI)
	}
	if doc == nil {
		s.stateMu.Unlock()
		return
	}
	if physical != "" || doc.physical == "" {
		doc.physical = physical
	}
	buf := doc.spelling(item.URI)
	buf.version = item.Version
	s.setText(buf, &item.Text)
	s.touch(doc, item.URI)
	s.uriKeys[item.URI] = ref.key
	unread := s.unreadRoots(ref.roots)
	s.stateMu.Unlock()
	if len(unread) > 0 {
		s.composeNow(ctx, unread, true)
	}
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if len(ref.roots) > 0 {
		s.checkManifest(ref.key, item.URI, item.Text)
		s.publishFile(ref.key, item.URI)
	}
}

func (s *Server) unreadRoots(roots []servedRoot) []servedRoot {
	var out []servedRoot
	for i := range roots {
		if s.states[roots[i].ID] == nil {
			out = append(out, roots[i])
		}
	}
	return out
}

func (s *Server) composeNow(ctx context.Context, roots []servedRoot, reselect bool) bool {
	if !s.composeMu.TryLock() {
		s.deferCompose(ctx, roots)
		return false
	}
	defer s.composeMu.Unlock()
	moved := false
	for i := range roots {
		if s.compose(ctx, &roots[i], reselect || s.stateOf(roots[i].ID) == nil) {
			moved = true
		}
	}
	return moved
}

func (s *Server) stateOf(id string) *bundleState {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.states[id]
}

func (s *Server) rekeyDocs() {
	docs := s.docs
	s.docs = map[string]*document{}
	merged := 0
	for _, key := range slices.Sorted(maps.Keys(docs)) {
		if s.rekeyDoc(docs[key]) {
			merged++
		}
	}
	for key, doc := range s.docs {
		for uri := range doc.bufs {
			s.uriKeys[uri] = key
		}
	}
	s.refilePacks()
	if merged > 0 {
		s.queueLogf(msgInfo, "verdict: %d open document(s) now name a file another open document names; "+
			"each file publishes once", merged)
	}
}

func (s *Server) rekeyDoc(doc *document) bool {
	ref, ok := s.refFor(doc.uri, doc.physical)
	if !ok {
		s.forgetDoc(doc)
		return false
	}
	doc.key = ref.key
	kept := s.docs[ref.key]
	if kept == nil {
		s.docs[ref.key] = doc
		return false
	}
	s.mergeDocs(kept, doc)
	return true
}

func (s *Server) mergeDocs(kept, other *document) {
	for uri, b := range other.bufs {
		if kept.bufs[uri] == nil {
			kept.spelling(uri)
			kept.bufs[uri] = b
			continue
		}
		s.setText(b, nil)
	}
	if kept.physical == "" {
		kept.physical = other.physical
	}
	kept.uri = kept.latest()
	for uri, b := range kept.bufs {
		if uri != kept.uri {
			s.setText(b, nil)
		}
	}
}

func (s *Server) forgetDoc(doc *document) {
	s.dropText(doc)
	for uri := range doc.bufs {
		delete(s.uriKeys, uri)
	}
}

func (s *Server) admitDoc(key, uri string) *document {
	if doc := s.docs[key]; doc != nil {
		return doc
	}
	if len(s.docs) >= s.lim.docs {
		s.logf(msgWarning, "verdict: %d documents are open, the most this server tracks; %s gets no "+
			"diagnostics until another closes", len(s.docs), quoteLog(uri))
		return nil
	}
	doc := &document{key: key}
	s.docs[key] = doc
	return doc
}

func (s *Server) handleDidChange(msg *rpcMessage) {
	var params didChangeParams
	if json.Unmarshal(msg.Params, &params) != nil {
		return
	}
	uri := params.TextDocument.URI
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	doc := s.docs[s.uriKeys[uri]]
	if doc == nil || doc.bufs[uri] == nil {
		return
	}
	buf := doc.bufs[uri]
	buf.version = params.TextDocument.Version
	var text *string
	for i := range params.ContentChanges {
		if params.ContentChanges[i].Range != nil {
			text = nil
			continue
		}
		text = &params.ContentChanges[i].Text
	}
	s.setText(buf, text)
	s.touch(doc, uri)
}

func (s *Server) handleDidSave(ctx context.Context, msg *rpcMessage) {
	var params didSaveParams
	if json.Unmarshal(msg.Params, &params) != nil {
		return
	}
	uri := params.TextDocument.URI
	physical, open := s.openPhysical(uri)
	if physical == "" {
		physical = s.physicalOfURI(uri)
	}
	defer s.flushLogs()
	s.stateMu.Lock()
	ref, ok := s.refFor(uri, physical)
	if open {
		ref.key = s.adoptPhysical(uri, physical)
	}
	if ok {
		s.recordSave(ref.key, uri, &params)
	}
	s.stateMu.Unlock()
	if !ok || len(ref.roots) == 0 {
		return
	}
	moved := s.composeNow(ctx, ref.roots, false)
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	s.recheckManifest(ref.key, uri)
	if moved {
		s.republishAll()
		return
	}
	s.publishFile(ref.key, uri)
}

func (s *Server) openPhysical(uri string) (string, bool) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	key, open := s.uriKeys[uri]
	if !open {
		return "", false
	}
	if doc := s.docs[key]; doc != nil {
		return doc.physical, true
	}
	return "", false
}

func (s *Server) adoptPhysical(uri, physical string) string {
	key := s.uriKeys[uri]
	doc := s.docs[key]
	if doc == nil || physical == "" || doc.physical != "" {
		return key
	}
	doc.physical = physical
	delete(s.docs, key)
	s.rekeyDoc(doc)
	for spelled := range doc.bufs {
		s.uriKeys[spelled] = doc.key
	}
	return s.uriKeys[uri]
}

func (s *Server) recordSave(key, uri string, params *didSaveParams) {
	doc := s.docs[key]
	if doc == nil || doc.bufs[uri] == nil {
		return
	}
	buf := doc.bufs[uri]
	if params.TextDocument.Version != nil {
		buf.version = *params.TextDocument.Version
	}
	if params.Text != nil {
		s.setText(buf, params.Text)
	}
	s.touch(doc, uri)
}

func (s *Server) handleDidClose(msg *rpcMessage) {
	var params didCloseParams
	if json.Unmarshal(msg.Params, &params) != nil {
		return
	}
	uri := params.TextDocument.URI
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	key, open := s.uriKeys[uri]
	if !open {
		return
	}
	delete(s.uriKeys, uri)
	doc := s.docs[key]
	if doc == nil || doc.bufs[uri] == nil {
		return
	}
	s.setText(doc.bufs[uri], nil)
	delete(doc.bufs, uri)
	if len(doc.bufs) > 0 {
		doc.uri = doc.latest()
		return
	}
	delete(s.docs, key)
	if _, had := s.manifests[key]; had {
		delete(s.manifests, key)
		s.publishFile(key, uri)
	}
}
