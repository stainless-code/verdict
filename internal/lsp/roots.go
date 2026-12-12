package lsp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/stainless-code/verdict/internal/readcommon"
)

func (s *Server) clientRootPlan(params *initializeParams) (rootPlan, bool) {
	candidates := clientRootCandidates(params)
	if !s.workspace {
		if len(candidates) > 0 {
			s.queueLogf(msgInfo, "verdict: --root is set, so the client's workspace folders are ignored")
		}
		return rootPlan{}, false
	}
	paths := s.acceptedRoots(candidates)
	if len(candidates) == 0 && s.cfg.FallbackRoot != "" {
		paths = []string{s.cfg.FallbackRoot}
	}
	return s.planRoots(paths), true
}

func (s *Server) acceptedRoots(candidates []rootCandidate) []string {
	paths := make([]string, len(candidates))
	dropped := make([]string, len(candidates))
	s.resolver.each(len(candidates), func(i int) {
		paths[i], dropped[i] = s.vetClientRoot(candidates[i])
	})
	var accepted []string
	for i := range candidates {
		if dropped[i] != "" {
			s.queueLogf(msgWarning, "verdict: workspace root %s dropped: %s", s.rootLabel(&candidates[i], paths[i]), dropped[i])
			continue
		}
		accepted = append(accepted, paths[i])
	}
	return accepted
}

func (s *Server) warnRoots() {
	if len(s.roots) == 0 {
		s.queueLogf(msgWarning, "verdict: no workspace root inside a git checkout; nothing will be published "+
			"until the client adds a workspace folder in a checkout")
		return
	}
	if s.cfg.Bundle != "" && s.resolveAnywhere(s.cfg.Bundle) != nil {
		s.queueLogf(msgWarning, "verdict: %s", missingBundleMessage(s.cfg.Bundle))
	}
}

type rootCandidate struct {
	uri  string
	path string
}

func (c rootCandidate) String() string {
	if c.uri != "" {
		return c.uri
	}
	return c.path
}

func clientRootCandidates(params *initializeParams) []rootCandidate {
	var out []rootCandidate
	switch {
	case len(params.WorkspaceFolders) > 0:
		for _, f := range params.WorkspaceFolders {
			out = append(out, rootCandidate{uri: f.URI})
		}
	case params.RootURI != nil && *params.RootURI != "":
		out = append(out, rootCandidate{uri: *params.RootURI})
	case params.RootPath != nil && *params.RootPath != "":
		out = append(out, rootCandidate{path: *params.RootPath})
	}
	return out
}

func (s *Server) vetClientRoot(c rootCandidate) (path, dropped string) {
	p, err := clientRootPath(c, s.windows)
	if err != nil {
		return "", err.Error()
	}
	if reason := s.boundedCheckout(p); reason != "" {
		return p, reason
	}
	return p, ""
}

func (s *Server) rootLabel(c *rootCandidate, path string) string {
	if path == "" {
		return quoteLog(c.String())
	}
	return path
}

func clientRootPath(c rootCandidate, windows bool) (string, error) {
	if c.uri != "" {
		return osPathFromURI(c.uri, windows)
	}
	if !cleanText(c.path) || !filepath.IsAbs(c.path) {
		return "", errUnsupportedURI
	}
	return filepath.Clean(c.path), nil
}

func (s *Server) boundedCheckout(dir string) string {
	problem, _, why := s.resolver.run("root\x00"+dir, func() (string, bool) {
		return s.cfg.checkout(dir), true
	})
	if why == missBudget {
		return "its checkout could not be probed within " + s.lim.resolve.String()
	}
	if why == missCanceled {
		return "its checkout probe was abandoned: the session is ending"
	}
	if why == missNoSlot {
		return fmt.Sprintf("its checkout was not probed: all %d filesystem walks are still outstanding", s.resolver.limit)
	}
	return problem
}

// CheckoutProblem names why dir cannot be served, or returns "" when it is an
// existing directory inside a git checkout. The CLI refuses an explicit
// --root with it; the server drops a client root with it. Symlinks are
// resolved first, so a root that is (or sits under) a link into a tree
// outside any checkout is refused rather than served through the link.
func CheckoutProblem(dir string) string {
	return checkoutProblem(dir)
}

func checkoutProblem(dir string) string {
	physical, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "it is not an existing directory"
	}
	info, err := os.Stat(physical)
	if err != nil || !info.IsDir() {
		return "it is not an existing directory"
	}
	inside, err := readcommon.InsideCheckout(physical)
	if err != nil {
		return "its checkout could not be probed: " + err.Error()
	}
	if inside {
		return ""
	}
	if lexical, lerr := readcommon.InsideCheckout(dir); lerr == nil && lexical {
		return "it resolves to " + physical + ", which is not inside a git checkout"
	}
	return "it is not inside a git checkout"
}

type rootPlan struct {
	roots   []servedRoot
	dropped int
}

func (s *Server) planRoots(paths []string) rootPlan {
	roots := s.rootsOf(paths)
	return rootPlan{roots: roots, dropped: distinctRoots(paths, s.windows) - len(roots)}
}

func (s *Server) installRoots(plan rootPlan) {
	if plan.dropped > 0 {
		s.queueLogf(msgWarning, "verdict: %d workspace root(s) beyond --max-roots %d dropped", plan.dropped, s.cfg.MaxRoots)
	}
	kept := map[string]bool{}
	for i := range plan.roots {
		kept[plan.roots[i].ID] = true
	}
	for id := range s.states {
		if !kept[id] {
			delete(s.states, id)
		}
	}
	s.setRoots(plan.roots)
}

func distinctRoots(paths []string, windows bool) int {
	seen := map[string]bool{}
	for _, p := range paths {
		seen[newServedRoot(osRoot(p), windows).ID] = true
	}
	return len(seen)
}

func (s *Server) handleDidChangeRoots(ctx context.Context, msg *rpcMessage) {
	if !s.workspace {
		return
	}
	var params didChangeRootsParams
	if json.Unmarshal(msg.Params, &params) != nil {
		return
	}
	s.rootMu.Lock()
	defer s.rootMu.Unlock()
	s.rootQueue = append(s.rootQueue, params)
	if s.rootWorking {
		return
	}
	s.rootWorking = s.goBackground(func() { s.drainRootChanges(ctx) })
}

func (s *Server) drainRootChanges(ctx context.Context) {
	for {
		s.rootMu.Lock()
		if len(s.rootQueue) == 0 || ctx.Err() != nil {
			s.rootQueue, s.rootWorking = nil, false
			s.rootMu.Unlock()
			return
		}
		next := s.rootQueue[0]
		s.rootQueue = s.rootQueue[1:]
		s.rootMu.Unlock()
		s.applyRootChange(ctx, &next)
	}
}

func (s *Server) applyRootChange(ctx context.Context, params *didChangeRootsParams) {
	s.stateMu.Lock()
	current := s.rootsSnapshot()
	s.stateMu.Unlock()
	plan := s.planRoots(s.nextRootPaths(current, params))
	if ctx.Err() != nil {
		return
	}
	s.stateMu.Lock()
	s.installRoots(plan)
	s.rekeyDocs()
	added := newRoots(current, s.roots)
	s.republishAll()
	s.stateMu.Unlock()
	s.flushLogs()
	s.settleRoots(ctx, added)
}

func newRoots(before, next []servedRoot) []servedRoot {
	had := map[string]bool{}
	for i := range before {
		had[before[i].ID] = true
	}
	var out []servedRoot
	for i := range next {
		if !had[next[i].ID] {
			out = append(out, next[i])
		}
	}
	return out
}

func (s *Server) settleRoots(ctx context.Context, added []servedRoot) {
	s.stopPump()
	s.startPump(ctx)
	s.composeMu.Lock()
	defer s.composeMu.Unlock()
	for i := range added {
		s.compose(ctx, &added[i], true)
	}
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	s.republishAll()
}

func (s *Server) nextRootPaths(current []servedRoot, params *didChangeRootsParams) []string {
	removed := s.folderIDs(params.Event.Removed)
	var paths []string
	for i := range current {
		if !removed[current[i].ID] {
			paths = append(paths, current[i].Path)
		}
	}
	return append(paths, s.acceptedRoots(folderCandidates(params.Event.Added))...)
}

func (s *Server) folderIDs(folders []workspaceFolder) map[string]bool {
	ids := map[string]bool{}
	for _, f := range folders {
		if p, err := osPathFromURI(f.URI, s.windows); err == nil {
			ids[newServedRoot(osRoot(p), s.windows).ID] = true
		}
	}
	return ids
}

func folderCandidates(folders []workspaceFolder) []rootCandidate {
	out := make([]rootCandidate, 0, len(folders))
	for _, f := range folders {
		out = append(out, rootCandidate{uri: f.URI})
	}
	return out
}

func quoteLog(s string) string {
	return fmt.Sprintf("%q", s)
}
