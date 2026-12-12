package lsp

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

const (
	resolveBudget = 250 * time.Millisecond
	// maxResolvers bounds the walks outstanding at once. A walk on a hung
	// volume cannot be canceled (the syscall blocks), so each stuck walk
	// holds a slot until the volume answers; past the bound a new walk is
	// not started and its caller goes on as if it had timed out.
	maxResolvers = 8
)

type resolver struct {
	inflight map[string]*walk
	expire   func(key string) <-chan struct{}
	stop     <-chan struct{}
	budget   time.Duration
	limit    int
	running  int
	mu       sync.Mutex
}

type walk struct {
	done   chan struct{}
	result string
	ok     bool
}

func newResolver(budget time.Duration, limit int) *resolver {
	return &resolver{inflight: map[string]*walk{}, budget: budget, limit: limit}
}

type miss int

const (
	missNone miss = iota
	missBudget
	missNoSlot
	missCanceled
)

func (r *resolver) run(key string, fn func() (string, bool)) (result string, ok bool, why miss) {
	select {
	case <-r.stop:
		return "", false, missCanceled
	default:
	}
	w, started := r.start(key, fn)
	if !started {
		return "", false, missNoSlot
	}
	expired, stop := r.deadline(key)
	defer stop()
	select {
	case <-w.done:
		return w.result, w.ok, missNone
	case <-expired:
		return "", false, missBudget
	case <-r.stop:
		return "", false, missCanceled
	}
}

func (r *resolver) each(n int, fn func(i int)) {
	var next atomic.Int64
	var wg sync.WaitGroup
	for range min(n, r.limit) {
		wg.Go(func() { drainIndexes(&next, n, fn) })
	}
	wg.Wait()
}

func drainIndexes(next *atomic.Int64, n int, fn func(i int)) {
	for i := int(next.Add(1)) - 1; i < n; i = int(next.Add(1)) - 1 {
		fn(i)
	}
}

func (r *resolver) deadline(key string) (<-chan struct{}, context.CancelFunc) {
	if r.expire != nil {
		return r.expire(key), func() {}
	}
	ctx, cancel := context.WithTimeout(context.Background(), r.budget)
	return ctx.Done(), cancel
}

func (r *resolver) start(key string, fn func() (string, bool)) (*walk, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if w := r.inflight[key]; w != nil {
		return w, true
	}
	if r.running >= r.limit {
		return nil, false
	}
	w := &walk{done: make(chan struct{})}
	r.inflight[key] = w
	r.running++
	go func() {
		result, ok := fn()
		r.mu.Lock()
		w.result, w.ok = result, ok
		delete(r.inflight, key)
		r.running--
		r.mu.Unlock()
		close(w.done)
	}()
	return w, true
}
