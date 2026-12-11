package lsp

import (
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/testenv"
)

type gatedEval struct {
	release  chan struct{}
	hung     chan struct{}
	needle   string
	once     sync.Once
	hungOnce sync.Once
	armed    atomic.Bool
	blocked  atomic.Int64
}

func newGatedEval(t *testing.T, needle string) *gatedEval {
	t.Helper()
	g := &gatedEval{release: make(chan struct{}), hung: make(chan struct{}), needle: needle}
	t.Cleanup(g.unblock)
	return g
}

func (g *gatedEval) unblock() {
	g.once.Do(func() { close(g.release) })
}

func (g *gatedEval) eval(p string) (string, error) {
	if g.armed.Load() && strings.Contains(p, g.needle) {
		g.blocked.Add(1)
		g.hungOnce.Do(func() { close(g.hung) })
		<-g.release
	}
	return evalOS(p)
}

func (g *gatedEval) expire(key string) <-chan struct{} {
	if g.armed.Load() && strings.Contains(key, g.needle) {
		return g.hung
	}
	return nil
}

func TestResolverBudgetRunsOut(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	r := newResolver(time.Millisecond, 1)
	hung := func() (string, bool) { <-release; return "/never", true }
	done := make(chan bool, 2)
	go func() {
		_, _, why := r.run("hung", hung)
		done <- why == missBudget
		_, _, why = r.run("other", hung)
		done <- why == missNoSlot
	}()
	for i, what := range []string{"a hung walk", "a walk past the slot cap"} {
		var timedOut bool
		testenv.Until(t, func() bool {
			select {
			case timedOut = <-done:
				return true
			default:
				return false
			}
		})
		if !timedOut {
			t.Fatalf("result %d: %s did not time out", i, what)
		}
	}
}

func TestHungVolumeNeverStallsKeystrokes(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	gate := newGatedEval(t, "hang.txt")
	gate.armed.Store(true)
	cfg := newConfig(root)
	cfg.eval, cfg.expire = gate.eval, gate.expire
	cfg.lim.resolve = 20 * time.Millisecond
	s := startSession(t, cfg)
	s.initialize(1, nil)
	s.notify(methodInitialized, map[string]any{})
	mark := len(s.barrier(2, 0)) + 1
	uri := fileURI(root, "hang.txt")
	openDoc(s, uri, 1, "x\n")
	s.notify(methodDidChange, map[string]any{
		"textDocument": map[string]any{"uri": uri, "version": 2}, "contentChanges": []any{map[string]any{"text": "y\n"}},
	})
	s.notify(methodCancel, map[string]any{"id": 99})
	openDoc(s, uri, 3, "z\n")
	texts := logs(t, s.barrier(3, mark))
	if len(texts) != 1 || !strings.Contains(texts[0], "took longer than 20ms") || gate.blocked.Load() == 0 {
		t.Fatalf("hung walk: logs %q, blocked walks %d; want one slow-path line", texts, gate.blocked.Load())
	}
	if err := s.finish(4); err != nil {
		t.Fatal(err)
	}
}

func TestMissedResolutionKeepsTheGoodOne(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	gate := newGatedEval(t, "notes.txt")
	cfg := newConfig(root)
	cfg.eval, cfg.expire = gate.eval, gate.expire
	s := startSession(t, cfg)
	s.initialize(1, nil)
	s.notify(methodInitialized, map[string]any{})
	plain := fileURI(root, "notes.txt")
	openDoc(s, plain, 1, notesText)
	s.barrier(2, 0)
	gate.armed.Store(true)
	openDoc(s, "file://localhost"+strings.TrimPrefix(plain, "file://"), 2, notesText)
	s.barrier(3, 0)
	s.server.stateMu.Lock()
	phys := s.server.docs[s.server.uriKeys[plain]].physical
	s.server.stateMu.Unlock()
	if phys == "" {
		t.Fatal("a missed resolution overwrote the spelling the first open resolved")
	}
	if err := s.finish(4); err != nil {
		t.Fatal(err)
	}
}

func TestSaveResolvesAMissedSpelling(t *testing.T) {
	t.Parallel()
	target := fixtureRoot(t)
	link := filepath.Join(t.TempDir(), "link")
	symlink(t, target, link)
	physical, err := filepath.EvalSymlinks(target)
	if err != nil {
		t.Fatal(err)
	}
	gate := newGatedEval(t, "notes.txt")
	cfg := newConfig(link)
	cfg.eval, cfg.expire = gate.eval, gate.expire
	s := startSession(t, cfg)
	s.initialize(1, nil)
	s.notify(methodInitialized, map[string]any{})
	mark := len(s.barrier(2, 0)) + 1
	opened := fileURI(physical, "notes.txt")
	gate.armed.Store(true)
	openDoc(s, opened, 1, notesText)
	if got := lastPublishFor(t, s.barrier(3, mark), opened); got != nil {
		t.Fatalf("an unresolved outside spelling published %+v", got)
	}
	gate.armed.Store(false)
	gate.unblock()
	testenv.Until(t, func() bool { return resolverIdle(s.server) })
	mark = len(s.snapshot())
	s.notify(methodDidSave, map[string]any{"textDocument": map[string]any{"uri": opened}})
	if got := lastPublishFor(t, s.barrier(4, mark), opened); got == nil || sigsOf(got) != sigCrit {
		t.Fatalf("the save did not resolve the spelling into its root: %+v", got)
	}
	if err := s.finish(5); err != nil {
		t.Fatal(err)
	}
}

func resolverIdle(s *Server) bool {
	s.resolver.mu.Lock()
	defer s.resolver.mu.Unlock()
	return s.resolver.running == 0
}

func TestRootChangeRestartsTheWatcher(t *testing.T) {
	t.Parallel()
	first, later := fixtureRoot(t), fixtureRoot(t)
	cfg := newConfig()
	cfg.NoWatch = false
	cfg.Interval, cfg.Sweep = 10*time.Millisecond, 20*time.Millisecond
	s, _ := workspaceSession(t, map[string]any{"workspaceFolders": []any{folder(first)}}, cfg)
	s.notify(methodInitialized, map[string]any{})
	s.barrier(2, 0)
	s.notify(methodDidChangeRoots, map[string]any{"event": map[string]any{"added": []any{folder(later)}}})
	notes := fileURI(later, "notes.txt")
	testenv.Until(t, func() bool { return hasLine(summarize(publishes(t, s.snapshot())), notes+" v- "+sigCrit) })
	writes := 0
	testenv.Until(t, func() bool {
		writes++
		rewriteTriaged(t, later, writes)
		got := lastPublishFor(t, s.snapshot(), notes)
		return got != nil && len(got.Diagnostics) == 0
	})
	if err := s.finish(3); err != nil {
		t.Fatal(err)
	}
}

func rewriteTriaged(t *testing.T, root string, n int) {
	t.Helper()
	triaged := strings.Replace(findingJSON(sigCrit, "wont-fix", "critical", "notes.txt", 2),
		`"rationale":""`, `"rationale":"triaged in pass `+strconv.Itoa(n)+`"`, 1)
	writeBundle(t, root, "local-1", triaged, findingJSON(sigImp, "open", "important", "other.go", 4))
}
