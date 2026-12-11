package query

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/overrides"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/testenv"
)

type watchFileInfo struct {
	os.FileInfo
	modTime time.Time
}

func (f watchFileInfo) ModTime() time.Time { return f.modTime }

func TestTickSeesInPlaceWrite(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{".verdict/state/1234/post.json": `{"status":"before"}`})
	bundleDir := filepath.Join(root, ".verdict", "state", "1234")
	marks := map[string]time.Time{}
	var mu sync.Mutex
	statCalls := 0
	stat := func(path string) (os.FileInfo, error) {
		mu.Lock()
		statCalls++
		marked := marks[path]
		mu.Unlock()
		info, err := os.Stat(path)
		if err != nil {
			return nil, err
		}
		if marked.IsZero() {
			return info, nil
		}
		return watchFileInfo{FileInfo: info, modTime: marked}, nil
	}
	base := time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC)
	marks[bundleDir] = base
	layer := New(Snapshot{Roots: []Root{{Path: root}}, Runtime: &core.Runtime{Now: fixedNow}}, Options{
		MaxBundles: 10, Stat: stat, ReadDir: os.ReadDir, Clock: fixedNow,
	})
	state := newWatchState(t.Context(), layer)
	statCalls = 0
	marks[bundleDir] = base.Add(time.Second)
	changes := state.Tick()
	if len(changes) != 1 || !slices.Equal(changes[0].Changed, []string{"1234"}) || changes[0].Via != "tick" {
		t.Fatalf("Tick() = %#v, want one tick invalidation for 1234", changes)
	}
	if statCalls != 3 {
		t.Fatalf("tick stat calls = %d, want 2 + N = 3", statCalls)
	}
}

func TestTickStatCostIncludesChunkDirectories(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		".verdict/state/1234/post.json":               `{}`,
		".verdict/state/local-1/post.json":            `{}`,
		".verdict/state/local-1/chunks/one.cost.json": `{}`,
	})
	statCalls := 0
	stat := func(path string) (os.FileInfo, error) {
		statCalls++
		return os.Stat(path)
	}
	layer := New(Snapshot{Roots: []Root{{Path: root}}}, Options{
		MaxBundles: 10, Stat: stat, ReadDir: os.ReadDir,
	})
	state := newWatchState(t.Context(), layer)
	statCalls = 0
	if changes := state.Tick(); len(changes) != 0 {
		t.Fatalf("Tick() = %#v, want no changes", changes)
	}
	if statCalls != 5 {
		t.Fatalf("tick stat calls = %d, want 2 + N + K = 5", statCalls)
	}
}

func TestSweepCatchesInPlaceWrite(t *testing.T) {
	root, _ := fixture(t)
	layer := New(Snapshot{Roots: []Root{{Path: root}}, Runtime: &core.Runtime{Now: fixedNow}}, Options{
		MaxBundles: 10, Stat: os.Stat, ReadDir: os.ReadDir, Clock: fixedNow,
	})
	state := newWatchState(t.Context(), layer)
	path := filepath.Join(root, ".verdict", "state", "1234", "post.json")
	if err := os.WriteFile(path, []byte(`{"edited":"with a different byte count"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	changes := state.Sweep()
	if len(changes) != 1 || changes[0].Via != "sweep" || !slices.Equal(changes[0].Changed, []string{"1234"}) {
		t.Fatalf("Sweep() = %#v, want one sweep invalidation for 1234", changes)
	}
}

func TestWatchShutdownBounded(t *testing.T) {
	root, _ := fixture(t)
	layer := New(Snapshot{Roots: []Root{{Path: root}}}, Options{Interval: 100 * time.Millisecond, Sweep: time.Second})
	ctx, cancel := context.WithCancel(t.Context())
	changes := layer.Changes(ctx)
	cancel()
	testenv.Until(t, func() bool {
		select {
		case _, open := <-changes:
			return !open
		default:
			return false
		}
	})
}

func TestChangesSnapshotsBeforeReturning(t *testing.T) {
	root, _ := fixture(t)
	synctest.Test(t, func(t *testing.T) {
		g := newBaselineGate(filepath.Join(root, ".verdict", "state"))
		defer g.open()
		layer := New(Snapshot{Roots: []Root{{Path: root}}, Runtime: &core.Runtime{Now: fixedNow}}, Options{
			MaxBundles: 10, Stat: g.stat, ReadDir: os.ReadDir, Clock: fixedNow,
			Interval: time.Second, Sweep: time.Hour,
		})
		g.armed.Store(true)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var changes <-chan Change
		returned := make(chan struct{})
		go func() {
			changes = layer.Changes(ctx)
			close(returned)
		}()
		<-g.started
		synctest.Wait()
		if isClosed(returned) {
			t.Fatal("Changes returned before the baseline snapshot was taken")
		}
		g.open()
		<-returned
		writeFiles(t, root, map[string]string{".verdict/state/9999/post.json": `{}`})
		g.bumped.Store(true)
		wantOneChange(t, changes)
	})
}

func isClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func wantOneChange(t *testing.T, changes <-chan Change) {
	t.Helper()
	got := <-changes
	if !slices.Equal(got.Changed, []string{"9999"}) || got.Via != "tick" {
		t.Fatalf("change after Changes returned = %#v, want one tick invalidation for 9999", got)
	}
	select {
	case extra := <-changes:
		t.Fatalf("the write was reported twice: %#v", extra)
	case <-time.After(10 * time.Second):
	}
}

type baselineGate struct {
	open     func()
	started  chan struct{}
	gate     chan struct{}
	stateDir string
	first    sync.Once
	armed    atomic.Bool
	bumped   atomic.Bool
}

func newBaselineGate(stateDir string) *baselineGate {
	g := &baselineGate{stateDir: stateDir, started: make(chan struct{}), gate: make(chan struct{})}
	g.open = sync.OnceFunc(func() { close(g.gate) })
	return g
}

func (g *baselineGate) stat(path string) (os.FileInfo, error) {
	if g.armed.Load() {
		g.first.Do(func() {
			close(g.started)
			<-g.gate
		})
	}
	info, err := os.Stat(path)
	if err != nil || path != g.stateDir || !g.bumped.Load() {
		return info, err
	}
	return watchFileInfo{FileInfo: info, modTime: info.ModTime().Add(time.Hour)}, nil
}

func TestChangesBaselineHonorsCancellation(t *testing.T) {
	root, _ := fixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var armed atomic.Bool
	var calls atomic.Int64
	stat := func(path string) (os.FileInfo, error) {
		if armed.Load() && calls.Add(1) == 1 {
			cancel()
		}
		return os.Stat(path)
	}
	layer := New(Snapshot{Roots: []Root{{Path: root}}}, Options{MaxBundles: 10, Stat: stat, ReadDir: os.ReadDir})
	armed.Store(true)
	changes := layer.Changes(ctx)
	if _, open := <-changes; open {
		t.Fatal("a canceled subscription delivered a change or stayed open")
	}
	if n := calls.Load(); n > 3 {
		t.Fatalf("the baseline walk made %d stat calls after cancellation, want it to stop", n)
	}
}

func TestChangesBaselineStopsBeforeTheOverridesWalk(t *testing.T) {
	root := rootWithOverridesOnly(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var armed atomic.Bool
	var calls atomic.Int64
	stat := func(path string) (os.FileInfo, error) {
		if armed.Load() && calls.Add(1) == 1 {
			cancel()
		}
		return os.Stat(path)
	}
	layer := New(Snapshot{Roots: []Root{{Path: root}}}, Options{MaxBundles: 10, Stat: stat, ReadDir: os.ReadDir})
	armed.Store(true)
	if _, open := <-layer.Changes(ctx); open {
		t.Fatal("a canceled subscription delivered a change or stayed open")
	}
	if n := calls.Load(); n > 1 {
		t.Fatalf("the baseline walk made %d stat calls after cancellation, want only the state directory's", n)
	}
}

func rootWithOverridesOnly(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	ovr := filepath.Join(root, filepath.FromSlash(overrides.Dir))
	for _, dir := range []string{readcommon.StateDir(root), ovr} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"a.json", "b.json", "c.json"} {
		if err := os.WriteFile(filepath.Join(ovr, name), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestWatchIgnoresStoreOutsideRoot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks are unavailable in this Windows test environment")
	}
	for _, link := range []string{".verdict/state", ".verdict"} {
		t.Run(link, func(t *testing.T) { assertWatchIgnoresLink(t, link) })
	}
}

func assertWatchIgnoresLink(t *testing.T, link string) {
	t.Helper()
	outside := t.TempDir()
	writeFiles(t, outside, map[string]string{".verdict/state/1234/post.json": `{"status":"before"}`})
	root := t.TempDir()
	linkStore(t, root, outside, link)
	layer := New(Snapshot{Roots: []Root{{Path: root}}, Runtime: &core.Runtime{Now: fixedNow}}, Options{
		MaxBundles: 10, Stat: os.Stat, ReadDir: os.ReadDir, Clock: fixedNow,
	})
	state := newWatchState(t.Context(), layer)
	for id, watched := range state.roots {
		if len(watched.bundles) != 0 {
			t.Fatalf("root %s primed %d outside bundle(s), want none", id, len(watched.bundles))
		}
	}
	path := filepath.Join(outside, ".verdict", "state", "1234", "post.json")
	if err := os.WriteFile(path, []byte(`{"edited":"with a different byte count"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	changes := append(state.Tick(), state.Sweep()...)
	for _, change := range changes {
		if slices.Contains(change.Changed, "1234") {
			t.Fatalf("watcher named the outside bundle: %#v", change)
		}
	}
}
