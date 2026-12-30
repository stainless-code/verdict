package dashboard

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"runtime/debug"
	"strconv"
	"sync"

	"github.com/stainless-code/verdict/internal/core/query"
)

const (
	escClipboard = "\x1b]52;c;"
	escBell      = "\x07"
	maxClipboard = 100 << 10
)

type result struct {
	snap  *snapshot
	view  *query.View
	err   error
	panic any
	want  want
	gen   uint64
}

func live(ctx context.Context, t tty, out io.Writer, lk look, opts *options, src source) (err error) {
	s := &session{term: t, out: out}
	jobCtx, stopJobs := context.WithCancel(ctx)
	v := &liveView{
		term: t, opts: opts, lk: lk, s: s, src: src, out: out,
		st:      &frameState{live: true, tab: opts.tab, repo: opts.repo, check: opts.check},
		p:       &painter{out: out, pal: lk.pal},
		keys:    make([]byte, keyBuf),
		results: make(chan result, 1),
	}
	defer func() {
		stopJobs()
		if rerr := s.restore(); err == nil {
			err = rerr
		}
		v.jobs.Wait()
		v.raiseLatePanic()
	}()
	if err := s.enter(); err != nil {
		return err
	}
	v.changes = src.Changes(jobCtx)
	v.launch(jobCtx)
	for {
		done, err := v.tick(ctx, jobCtx)
		if done || err != nil {
			return err
		}
	}
}

type liveView struct { //nolint:govet // grouped by role: terminal, data, jobs
	term    tty
	src     source
	out     io.Writer
	opts    *options
	st      *frameState
	p       *painter
	s       *session
	changes <-chan query.Change
	results chan result
	keys    []byte
	lk      look
	dec     decoder
	jobs    sync.WaitGroup
	gen     uint64
	running bool
	stale   bool
}

func (v *liveView) paint() error {
	cols, rows, err := frameSize(v.term, v.opts)
	if err != nil {
		return err
	}
	return v.p.paint(compose(v.st, cols, rows, v.lk))
}

func (v *liveView) tick(ctx, jobCtx context.Context) (bool, error) {
	if err := v.paint(); err != nil {
		return true, err
	}
	if err := ctx.Err(); err != nil {
		return true, err
	}
	n, err := v.term.read(v.keys)
	if err != nil {
		return true, err
	}
	if v.handleKeys(jobCtx, v.dec.decode(v.keys[:n])) {
		return true, nil
	}
	if err := v.absorb(jobCtx); err != nil {
		return true, err
	}
	if v.term.resized() {
		v.p.invalidate()
	}
	return v.suspendIfAsked(ctx)
}

func (v *liveView) absorb(jobCtx context.Context) error {
	v.drainChanges()
	if err := v.drainResults(); err != nil {
		return err
	}
	if v.stale && !v.running {
		v.launch(jobCtx)
	}
	return nil
}

func (v *liveView) handleKeys(jobCtx context.Context, events []keyEvent) bool {
	for _, ev := range events {
		switch v.st.handle(ev) {
		case actQuit:
			return true
		case actReload:
			v.gen++
			v.stale = true
		case actRefresh:
			v.src.Invalidate()
			v.stale = true
		case actCopy:
			v.copySelected(jobCtx)
		default:
		}
	}
	return false
}

func (v *liveView) drainChanges() {
	for v.changes != nil {
		select {
		case _, ok := <-v.changes:
			if !ok {
				v.changes = nil
				return
			}
			v.stale = true
		default:
			return
		}
	}
}

func (v *liveView) drainResults() error {
	select {
	case r := <-v.results:
		v.running = false
		v.st.composing = false
		if r.panic != nil {
			panic(r.panic)
		}
		if r.gen != v.gen {
			v.stale = true
			return nil
		}
		return v.apply(&r)
	default:
		return nil
	}
}

func (v *liveView) apply(r *result) error {
	if r.snap == nil {
		if v.st.snap == nil {
			return r.err
		}
		v.st.note = r.err.Error()
		return nil
	}
	v.st.snap = filterRepo(r.snap, v.st.repo)
	installView(v.st, &r.want, r.view, r.err)
	return nil
}

func (v *liveView) launch(ctx context.Context) {
	v.stale, v.running, v.st.composing = false, true, true
	w := pickTarget(v.st)
	gen := v.gen
	v.jobs.Go(func() {
		defer v.recoverJob(gen)
		r := runJob(ctx, v.src, w)
		r.gen = gen
		v.deliver(&r)
	})
}

func (v *liveView) recoverJob(gen uint64) {
	p := recover()
	if p == nil {
		return
	}
	v.results <- result{panic: fmt.Sprintf("dashboard compose: %v\n%s", p, debug.Stack()), gen: gen}
}

func (v *liveView) deliver(r *result) {
	v.results <- *r
}

func (v *liveView) raiseLatePanic() {
	select {
	case r := <-v.results:
		if r.panic != nil {
			panic(r.panic)
		}
	default:
	}
}

func (v *liveView) copySelected(ctx context.Context) {
	r, ok := v.st.selected()
	if !ok {
		return
	}
	view, err := v.src.Copy(ctx, v.st.target.root, v.st.target.bundle, r.sig)
	if err != nil {
		v.st.note = "copy: " + err.Error()
		return
	}
	text, what := copyText(view)
	if len(text) > maxClipboard {
		v.st.note = "the " + what + " for " + shortHead(r.sig) + " is too large to copy (" +
			strconv.Itoa(len(text)) + " bytes; the terminal clipboard takes " + strconv.Itoa(maxClipboard) + ")"
		return
	}
	payload := base64.StdEncoding.EncodeToString([]byte(text))
	if _, err := io.WriteString(v.out, escClipboard+payload+escBell); err != nil {
		v.st.note = "copy: " + err.Error()
		return
	}
	v.st.note = "copied the " + what + " for " + shortHead(r.sig) + " (OSC 52)"
}

func (v *liveView) suspendIfAsked(ctx context.Context) (done bool, err error) {
	if !v.term.stopRequested() {
		return false, nil
	}
	if err := v.s.suspend(ctx); err != nil {
		return true, err
	}
	v.p.invalidate()
	return false, nil
}
