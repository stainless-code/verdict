package lsp

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/stainless-code/verdict/internal/core/query"
)

const (
	findingsFile = "findings.json"
	localPrefix  = "local-"
	corpusPrefix = "corpus-"
)

type bundleState struct {
	byPath    map[string][]int
	paths     map[string]string
	bundle    string
	digest    string
	items     []finding
	truncated bool
	absent    bool
}

func (b *bundleState) pathsOrNil() map[string]string {
	if b == nil {
		return nil
	}
	return b.paths
}

func (b *bundleState) findingsFor(key string) []finding {
	if b == nil {
		return nil
	}
	idx := b.byPath[key]
	out := make([]finding, 0, len(idx))
	for _, i := range idx {
		out = append(out, b.items[i])
	}
	return out
}

type job struct {
	s      *Server
	layer  ReadModel
	pinned string
	root   servedRoot
}

func (s *Server) newJob(root *servedRoot) *job {
	return &job{s: s, layer: s.layer, pinned: s.initOpts.Bundle, root: *root}
}

func (s *Server) compose(ctx context.Context, root *servedRoot, reselect bool) bool {
	s.stateMu.Lock()
	j := s.newJob(root)
	prior := s.states[root.ID]
	s.stateMu.Unlock()
	name, ok := j.chosenBundle(ctx, &j.root, prior, reselect)
	if !ok {
		return false
	}
	next, ok := j.build(ctx, &j.root, name, prior)
	if !ok || ctx.Err() != nil {
		return false
	}
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if !s.serves(root.ID) {
		return false
	}
	s.states[root.ID] = next
	return prior == nil || prior.bundle != next.bundle || prior.digest != next.digest
}

func (s *Server) serves(id string) bool {
	for i := range s.roots {
		if s.roots[i].ID == id {
			return true
		}
	}
	return false
}

func (s *Server) rootsSnapshot() []servedRoot {
	return append([]servedRoot(nil), s.roots...)
}

func (j *job) selectBundle(ctx context.Context, root *servedRoot) (string, error) {
	if j.s.cfg.Bundle != "" {
		return j.s.cfg.Bundle, nil
	}
	if j.pinned != "" {
		return j.pinned, nil
	}
	names, err := j.listedBundles(ctx, root)
	if err != nil {
		return "", err
	}
	var candidates []candidate
	for _, name := range names {
		if c, ok := j.candidateFor(root, name); ok {
			candidates = append(candidates, c)
		}
	}
	if len(candidates) == 0 {
		return "", nil
	}
	slices.SortFunc(candidates, compareCandidates)
	return candidates[0].name, nil
}

func (j *job) listedBundles(ctx context.Context, root *servedRoot) ([]string, error) {
	view, err := j.layer.Bundles(ctx, "")
	if err != nil {
		return nil, &ioError{op: "list bundles", err: err}
	}
	var listing struct {
		Rows []struct {
			Root   string `json:"root"`
			Bundle string `json:"bundle"`
		} `json:"rows"`
	}
	if err := decodeView(view, &listing); err != nil {
		return nil, err
	}
	var names []string
	for _, row := range listing.Rows {
		if row.Root == root.ID && !strings.HasPrefix(row.Bundle, corpusPrefix) {
			names = append(names, row.Bundle)
		}
	}
	return names, nil
}

func decodeView(view *query.View, into any) error {
	if view == nil || view.Data == nil {
		return nil
	}
	if err := json.Unmarshal([]byte(view.Data.MarshalCompact()), into); err != nil {
		return &ioError{op: "decode view", err: err}
	}
	return nil
}

type candidate struct {
	mtime time.Time
	name  string
	local bool
}

func compareCandidates(a, b candidate) int {
	if a.local != b.local {
		if a.local {
			return -1
		}
		return 1
	}
	if c := b.mtime.Compare(a.mtime); c != 0 {
		return c
	}
	return cmp.Compare(a.name, b.name)
}

func (j *job) candidateFor(root *servedRoot, name string) (candidate, bool) {
	_, dir, err := j.layer.ResolveBundle(root.ID, name)
	if err != nil {
		return candidate{}, false
	}
	info, err := os.Stat(filepath.Join(dir, findingsFile))
	if err != nil || !info.Mode().IsRegular() {
		return candidate{}, false
	}
	return candidate{name: name, mtime: info.ModTime(), local: strings.HasPrefix(name, localPrefix)}, true
}

func (j *job) chosenBundle(ctx context.Context, root *servedRoot, prior *bundleState, reselect bool) (string, bool) {
	if prior != nil && !reselect {
		return prior.bundle, true
	}
	name, err := j.selectBundle(ctx, root)
	if ctx.Err() != nil {
		return "", false
	}
	if err != nil {
		j.s.logf(msgWarning, "verdict: bundle selection under %s failed, keeping the current diagnostics: %v",
			root.Path, err)
		if prior == nil {
			return "", false
		}
		return prior.bundle, true
	}
	return name, true
}

func (j *job) build(ctx context.Context, root *servedRoot, name string, prior *bundleState) (*bundleState, bool) {
	if name == "" {
		return j.noBundle(root, prior), true
	}
	detail, err := j.layer.Detail(ctx, root.ID, name)
	if errors.Is(err, query.ErrNotFound) {
		return j.absent(root, name, prior), true
	}
	if err != nil {
		return nil, j.keepGood(ctx, root, name, err)
	}
	digest := sourcesDigest(detail.Sources)
	if prior != nil && prior.bundle == name && prior.digest == digest {
		return prior, true
	}
	return j.joinDetail(ctx, root, name, digest, detail)
}

func (j *job) absent(root *servedRoot, name string, prior *bundleState) *bundleState {
	if prior != nil && prior.bundle == name && prior.absent {
		return prior
	}
	if prior != nil && prior.bundle == name {
		j.s.logf(msgWarning, "verdict: bundle %s is gone from %s; its diagnostics are cleared", name, root.Path)
	} else {
		j.s.logf(msgInfo, "verdict: bundle %s is not under %s; nothing is published there", name, root.Path)
	}
	return &bundleState{bundle: name, absent: true}
}

func (j *job) keepGood(ctx context.Context, root *servedRoot, name string, err error) bool {
	if ctx.Err() == nil {
		j.s.logf(msgWarning, "verdict: bundle %s under %s could not be read, keeping the last good diagnostics: %v",
			name, root.Path, err)
	}
	return false
}

func (j *job) noBundle(root *servedRoot, prior *bundleState) *bundleState {
	if prior == nil || prior.bundle != "" {
		j.s.logf(msgInfo, "verdict: no review bundle under %s — run verdict fetch-local <owner/repo> "+
			"<slug>, review it, record it, then run %s", root.Path, CommandRefresh)
	}
	return &bundleState{}
}

func (j *job) joinDetail(ctx context.Context, root *servedRoot, name, digest string, detail *query.View) (*bundleState, bool) {
	var wire struct {
		Report struct {
			Items []record `json:"items"`
		} `json:"report"`
	}
	if err := decodeView(detail, &wire); err != nil {
		return nil, j.keepGood(ctx, root, name, err)
	}
	files, err := j.diffFiles(ctx, root, name)
	if err != nil {
		return nil, j.keepGood(ctx, root, name, err)
	}
	state, dropped := joinState(root, name, digest, wire.Report.Items, files, j.s.lim.findings)
	if dropped > 0 {
		j.s.logf(msgWarning, "verdict: %d finding(s) in bundle %s name a path outside %s; never published",
			dropped, name, root.Path)
	}
	if state.truncated {
		j.s.logf(msgWarning, "verdict: bundle %s under %s has %d findings; only the %d highest-ranked are published",
			name, root.Path, len(wire.Report.Items), j.s.lim.findings)
	}
	return state, true
}

func joinState(root *servedRoot, name, digest string, items []record, files map[string]diffFile, limit int) (*bundleState, int) {
	state := &bundleState{bundle: name, digest: digest, byPath: map[string][]int{}, paths: map[string]string{}}
	items, state.truncated = capByRank(items, limit)
	dropped := 0
	for i := range items {
		f, ok := joinFinding(&items[i], files)
		if !ok {
			dropped += unconfined(&items[i])
			continue
		}
		f.truncated = state.truncated
		state.add(root, &f)
	}
	return state, dropped
}

func capByRank(items []record, limit int) (kept []record, cut bool) {
	if len(items) <= limit {
		return items, false
	}
	slices.SortStableFunc(items, func(a, b record) int { return cmp.Compare(rankOf(&a), rankOf(&b)) })
	return items[:limit], true
}

func unconfined(r *record) int {
	if r.Path != "" && confineRel(r.Path) != nil {
		return 1
	}
	return 0
}

func (b *bundleState) add(root *servedRoot, f *finding) {
	key := root.pathKey(f.path)
	b.byPath[key] = append(b.byPath[key], len(b.items))
	b.paths[key] = f.path
	b.items = append(b.items, *f)
}

func rankOf(r *record) int {
	if r.Rank <= 0 {
		return math.MaxInt
	}
	return r.Rank
}

func (j *job) diffFiles(ctx context.Context, root *servedRoot, name string) (map[string]diffFile, error) {
	view, err := j.layer.Diff(ctx, root.ID, name)
	if err != nil {
		return nil, &ioError{op: "read bundle diff", err: err}
	}
	var wire struct {
		Files []diffFile `json:"files"`
	}
	if err := decodeView(view, &wire); err != nil {
		return nil, err
	}
	out := make(map[string]diffFile, len(wire.Files))
	for i := range wire.Files {
		f := wire.Files[i]
		f.indexNewSide()
		out[f.Path] = f
	}
	return out, nil
}

func sourcesDigest(sources []query.Source) string {
	rows := make([]string, 0, len(sources))
	for _, src := range sources {
		rows = append(rows, src.Path+"\x00"+src.SHA256+"\n")
	}
	slices.Sort(rows)
	sum := sha256.Sum256([]byte(strings.Join(rows, "")))
	return hex.EncodeToString(sum[:])
}
