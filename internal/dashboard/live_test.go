package dashboard

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stainless-code/verdict/internal/core/query"
)

const fakeTick = 100 * time.Millisecond

type fakeTTY struct {
	out       *bytes.Buffer
	resizes   map[int]bool
	stops     map[int]bool
	onRead    func(n int)
	onSuspend func()
	readError error
	chunks    []string
	sampled   []int
	cols      int
	rows      int
	reads     int
	restores  int
	suspends  int
}

func (f *fakeTTY) size() (cols, rows int, err error) { return f.cols, f.rows, nil }

func (f *fakeTTY) read(p []byte) (int, error) {
	if f.out != nil {
		f.sampled = append(f.sampled, f.out.Len())
	}
	if f.onRead != nil {
		f.onRead(f.reads)
	}
	if f.readError != nil {
		return 0, f.readError
	}
	time.Sleep(fakeTick)
	if f.reads >= len(f.chunks) {
		return copy(p, "q"), nil
	}
	chunk := f.chunks[f.reads]
	f.reads++
	return copy(p, chunk), nil
}

func (f *fakeTTY) resized() bool { return f.resizes[f.reads] }

func (f *fakeTTY) stopRequested() bool { return f.stops[f.reads] }

func (f *fakeTTY) suspend(context.Context) error {
	f.suspends++
	if f.onSuspend != nil {
		f.onSuspend()
	}
	return nil
}

func (f *fakeTTY) restore() error {
	f.restores++
	return nil
}

func runLiveFixture(ctx context.Context, term *fakeTTY, opts *options, src source) (*bytes.Buffer, error) {
	var out bytes.Buffer
	term.out = &out
	err := live(ctx, term, &out, pickLook("auto", "xterm"), opts, src)
	return &out, err
}

func newSource() fixtureSource {
	src := partialFixture()
	src.calls = &callLog{}
	return src
}

func TestLiveSessionSwitchesTabsAndRestores(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		term := &fakeTTY{cols: minCols, rows: minRows, chunks: []string{"", "", "2", "", "", "q"}}
		src := newSource()
		out, err := runLiveFixture(t.Context(), term, &options{}, src)
		if err != nil {
			t.Fatal(err)
		}
		if term.restores != 1 {
			t.Fatalf("terminal restored %d times, want 1", term.restores)
		}
		if s := term.sampled; len(s) < 3 || s[1] == s[0] || s[2] != s[1] {
			t.Fatalf("output length per read = %v, want the first compose to paint and the next idle tick to write nothing", s)
		}
		checkBrackets(t, out.String())
		scr := newScreen(minCols, minRows)
		scr.replay(t, out.Bytes())
		want := &frameState{snap: mustLoad(src), tab: tabQueue, live: true}
		scr.matches(t, compose(want, minCols, minRows, pickLook("auto", "xterm")), &paletteANSI)
	})
}

func TestLiveIdleTicksWriteNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		term := &fakeTTY{cols: minCols, rows: minRows, chunks: []string{"", "", "", "", "", "q"}}
		if _, err := runLiveFixture(t.Context(), term, &options{}, newSource()); err != nil {
			t.Fatal(err)
		}
		s := term.sampled
		for i := 2; i < len(s); i++ {
			if s[i] != s[1] {
				t.Fatalf("output length per read = %v, want no bytes after the compose landed", s)
			}
		}
	})
}

func TestLiveCoalescesAChangeBurst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := newSource()
		src.changes = make(chan query.Change, 32)
		term := &fakeTTY{cols: minCols, rows: minRows, chunks: []string{"", "", "", "", "", "q"}}
		term.onRead = burstAt(2, src.changes)
		if _, err := runLiveFixture(t.Context(), term, &options{}, src); err != nil {
			t.Fatal(err)
		}
		if got := src.calls.count("Bundles"); got != 2 {
			t.Fatalf("Bundles composed %d times, want 2 (the first view and one for the whole burst)", got)
		}
	})
}

func burstAt(n int, changes chan<- query.Change) func(int) {
	return func(read int) {
		if read != n {
			return
		}
		for range 20 {
			changes <- query.Change{Root: "a1b2c3d4e5f6"}
		}
	}
}

func TestLiveClosedChangeStreamDoesNotRecompose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := newSource()
		term := &fakeTTY{cols: minCols, rows: minRows, chunks: []string{"", "", "", "", "", "q"}}
		if _, err := runLiveFixture(t.Context(), term, &options{}, src); err != nil {
			t.Fatal(err)
		}
		if got := src.calls.count("Bundles"); got != 1 {
			t.Fatalf("Bundles composed %d times over idle ticks with a closed stream, want 1", got)
		}
	})
}

func TestLiveInputNeverWaitsOnACompose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := newSource()
		var slow atomic.Bool
		src.onBundles = slowWhen(&slow)
		start := time.Now()
		var quitAt time.Duration
		term := &fakeTTY{cols: minCols, rows: minRows, chunks: []string{"", "", "r", "2", "1", "q"}}
		term.onRead = func(n int) {
			slow.CompareAndSwap(false, n == 2)
			quitAt = elapsedAt(n, 5, start, quitAt)
		}
		if _, err := runLiveFixture(t.Context(), term, &options{}, src); err != nil {
			t.Fatal(err)
		}
		checkQuickQuit(t, quitAt, src.calls)
	})
}

func checkQuickQuit(t *testing.T, quitAt time.Duration, calls *callLog) {
	t.Helper()
	if quitAt == 0 || quitAt > time.Second {
		t.Fatalf("q was read %v into the session, want within a second despite a 10s compose", quitAt)
	}
	if calls.count("Invalidate") != 1 {
		t.Fatal("r did not drop the layer cache")
	}
	if got := calls.count("Bundles"); got != 2 {
		t.Fatalf("Bundles composed %d times, want 2: the first view and the slow refresh, nothing beside it", got)
	}
}

func slowWhen(slow *atomic.Bool) func(ctx context.Context) {
	return func(ctx context.Context) {
		if !slow.Load() {
			return
		}
		select {
		case <-time.After(10 * time.Second):
		case <-ctx.Done():
		}
	}
}

func elapsedAt(read, want int, start time.Time, prev time.Duration) time.Duration {
	if read == want {
		return time.Since(start)
	}
	return prev
}

func runRecovering(t *testing.T, term *fakeTTY, opts *options, src source) (recovered any) {
	t.Helper()
	defer func() { recovered = recover() }()
	if _, err := runLiveFixture(t.Context(), term, opts, src); err != nil {
		t.Errorf("live returned %v instead of panicking", err)
	}
	t.Error("live returned instead of panicking")
	return nil
}

func checkRestored(t *testing.T, term *fakeTTY) {
	t.Helper()
	if term.restores != 1 || !strings.HasSuffix(term.out.String(), escShowCursor+escSyncEnd+escLeaveAlt) {
		t.Fatalf("%d restores, output ends %q; want one restore and the restore sequence",
			term.restores, term.out.String()[max(term.out.Len()-24, 0):])
	}
}

func TestLiveRestoresOnAJobPanic(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := newSource()
		src.onDetail = func() { panic("boom in Detail") }
		term := &fakeTTY{cols: minCols, rows: minRows, chunks: []string{"", "", "", "q"}}
		got := runRecovering(t, term, &options{tab: tabDetail}, src)
		if msg := fmt.Sprint(got); !strings.Contains(msg, "dashboard compose: boom in Detail") {
			t.Fatalf("recovered %q, want the compose panic re-raised", msg)
		}
		checkRestored(t, term)
	})
}

func TestLiveRestoresOnALoopPanic(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		term := &fakeTTY{cols: minCols, rows: minRows}
		term.onRead = func(int) { panic("boom in the loop") }
		if got := runRecovering(t, term, &options{}, newSource()); fmt.Sprint(got) != "boom in the loop" {
			t.Fatalf("recovered %v, want the loop's panic", got)
		}
		checkRestored(t, term)
	})
}

func TestLiveResizeRepaints(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		term := &fakeTTY{cols: minCols, rows: minRows, chunks: []string{"", "", "", "q"}, resizes: map[int]bool{2: true}}
		if _, err := runLiveFixture(t.Context(), term, &options{}, newSource()); err != nil {
			t.Fatal(err)
		}
		if s := term.sampled; len(s) < 3 || s[2] == s[1] {
			t.Fatalf("output length per read = %v, want the tick after a resize to repaint", s)
		}
	})
}

func TestLiveCancelReturnsContextError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		term := &fakeTTY{cols: minCols, rows: minRows, chunks: []string{"", "", ""}}
		term.onRead = cancelAt(1, cancel)
		_, err := runLiveFixture(ctx, term, &options{}, newSource())
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if term.restores != 1 {
			t.Fatalf("terminal restored %d times, want 1", term.restores)
		}
	})
}

func cancelAt(n int, cancel context.CancelFunc) func(int) {
	return func(read int) {
		if read == n {
			cancel()
		}
	}
}

func TestLiveReadErrorRestores(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		errGone := errors.New("read: input/output error")
		term := &fakeTTY{cols: minCols, rows: minRows, readError: errGone}
		if _, err := runLiveFixture(t.Context(), term, &options{}, newSource()); !errors.Is(err, errGone) {
			t.Fatalf("err = %v, want the read error", err)
		}
		if term.restores != 1 {
			t.Fatalf("terminal restored %d times, want 1", term.restores)
		}
	})
}

func TestLiveSmallTerminalShowsResizePanel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		term := &fakeTTY{cols: 60, rows: 20, chunks: []string{"q"}}
		out, err := runLiveFixture(t.Context(), term, &options{}, newSource())
		if err != nil {
			t.Fatal(err)
		}
		scr := newScreen(60, 20)
		scr.replay(t, out.Bytes())
		for y, want := range []string{"verdict dashboard needs at least 80×24", "this terminal is 60×20", "resize it, or press q"} {
			if got := strings.TrimRight(string(scr.runes[y]), " "); got != want {
				t.Fatalf("row %d = %q, want %q", y, got, want)
			}
		}
	})
}

func TestLiveSuspendHandsTheScreenBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		term := &fakeTTY{cols: minCols, rows: minRows, chunks: []string{"", "", "q"}, stops: map[int]bool{2: true}}
		var atStop string
		term.onSuspend = func() { atStop = term.out.String() }
		out, err := runLiveFixture(t.Context(), term, &options{}, newSource())
		if err != nil {
			t.Fatal(err)
		}
		checkSuspend(t, term, atStop, out.String()[len(atStop):])
	})
}

func checkSuspend(t *testing.T, term *fakeTTY, atStop, after string) {
	t.Helper()
	if term.suspends != 1 || term.restores != 1 {
		t.Fatalf("suspends=%d restores=%d, want 1 and 1", term.suspends, term.restores)
	}
	if !strings.HasSuffix(atStop, escShowCursor+escSyncEnd+escLeaveAlt) {
		t.Fatalf("output at the stop ends %q, want the screen handed back", atStop[max(len(atStop)-24, 0):])
	}
	if !strings.HasPrefix(after, escEnterAlt+escHideCursor+escSyncBegin+sgrReset+escClear) {
		t.Fatalf("output after the stop starts %q, want the alternate screen and a full repaint", after[:min(len(after), 32)])
	}
}

func TestLiveClampsFlagsToTheTerminal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		term := &fakeTTY{cols: minCols, rows: minRows, chunks: []string{"", "q"}}
		out, err := runLiveFixture(t.Context(), term, &options{width: 120, height: 40}, newSource())
		if err != nil {
			t.Fatal(err)
		}
		newScreen(minCols, minRows).replay(t, out.Bytes())
	})
}

func TestLiveCopyWritesOSC52(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := newSource()
		term := &fakeTTY{cols: wideCols, rows: minRows, chunks: []string{"", "", "j", "y", "", "q"}}
		out, err := runLiveFixture(t.Context(), term, &options{tab: tabDetail}, src)
		if err != nil {
			t.Fatal(err)
		}
		want := escClipboard + "dmVyZGljdCB0cmlhZ2UgYWNtZS9hcGkgNDIzMiAtLXNpZyBjMTQyMzIgLS1zdGF0dXMgYWRkcmVzc2Vk" + escBell
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output lacks the OSC 52 write %q", want)
		}
		if src.calls.count("Copy") != 1 {
			t.Fatalf("Copy read %d times, want 1", src.calls.count("Copy"))
		}
		checkStatus(t, out.Bytes(), "copied the triage command for c14232 (OSC 52)")
	})
}

func TestLiveCopyRefusesAnOversizedPrompt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := newSource()
		src.prompt = strings.Repeat("x", maxClipboard+1)
		term := &fakeTTY{cols: wideCols, rows: minRows, chunks: []string{"", "", "y", "", "q"}}
		out, err := runLiveFixture(t.Context(), term, &options{tab: tabDetail}, src)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out.String(), escClipboard) {
			t.Fatal("an oversized prompt was written to the clipboard")
		}
		checkStatus(t, out.Bytes(), "the fix prompt for c04232a1 is too large to copy (102401 bytes")
	})
}

const wideCols = 200

func checkStatus(t *testing.T, out []byte, want string) {
	t.Helper()
	scr := newScreen(wideCols, minRows)
	scr.replay(t, out)
	if row := string(scr.runes[minRows-2]); !strings.Contains(row, want) {
		t.Fatalf("status row = %q, want it to hold %q", strings.TrimSpace(row), want)
	}
}

func TestKeepSize(t *testing.T) {
	t.Parallel()
	cases := []struct {
		lastCols, lastRows, cols, rows int
		ok                             bool
		wantCols, wantRows             int
	}{
		{80, 24, 0, 0, false, 80, 24},
		{80, 24, 0, 0, true, 80, 24},
		{100, 30, 120, 40, true, 120, 40},
		{100, 30, 120, 0, true, 100, 30},
	}
	for _, c := range cases {
		cols, rows := keepSize(c.lastCols, c.lastRows, c.cols, c.rows, c.ok)
		if cols != c.wantCols || rows != c.wantRows {
			t.Errorf("keepSize(%v) = %dx%d, want %dx%d", c, cols, rows, c.wantCols, c.wantRows)
		}
	}
}

func TestKeyInput(t *testing.T) {
	t.Parallel()
	const focus, mouse = 0x0010, 0x0002
	cases := []struct {
		name   string
		events []consoleEvent
		want   bool
	}{
		{"nothing", nil, false},
		{"focus only", []consoleEvent{{kind: focus}}, false},
		{"mouse only", []consoleEvent{{kind: mouse}}, false},
		{"key release", []consoleEvent{{kind: consoleKeyEvent, char: 'a'}}, false},
		{"bare shift", []consoleEvent{{kind: consoleKeyEvent, keyDown: true}}, false},
		{"focus then a", []consoleEvent{{kind: focus}, {kind: consoleKeyEvent, char: 'a', keyDown: true}}, true},
	}
	for _, c := range cases {
		if got := keyInput(c.events); got != c.want {
			t.Errorf("%s: keyInput = %v, want %v", c.name, got, c.want)
		}
	}
}

func checkBrackets(t *testing.T, out string) {
	t.Helper()
	if !strings.HasPrefix(out, escEnterAlt+escHideCursor) {
		t.Fatalf("session starts %q, want the alternate screen with a hidden cursor", out[:min(len(out), 16)])
	}
	if !strings.HasSuffix(out, escShowCursor+escSyncEnd+escLeaveAlt) {
		t.Fatalf("session ends %q, want the restore sequence", out[max(len(out)-24, 0):])
	}
}

func TestStaleResultIsDropped(t *testing.T) {
	t.Parallel()
	src := newSource()
	st := &frameState{live: true, tab: tabDetail, target: target{root: "a1b2c3d4e5f6", bundle: "4301"}}
	v := &liveView{st: st, results: make(chan result, 1), gen: 2}
	old := runJob(t.Context(), src, &want{tab: tabDetail, target: target{root: "a1b2c3d4e5f6", bundle: "4232"}})
	old.gen = 1
	v.results <- old
	v.running = true
	if err := v.drainResults(); err != nil {
		t.Fatal(err)
	}
	if st.detail != nil || st.snap != nil || !v.stale || v.running {
		t.Fatalf("detail %v snap %v stale %v running %v; want the old result dropped and a recompose pending",
			st.detail, st.snap != nil, v.stale, v.running)
	}
}

func TestLiveJobPanicDuringQuitSurfaces(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := newSource()
		release := make(chan struct{})
		src.onDetail = func() {
			<-release
			panic("boom while quitting")
		}
		term := &fakeTTY{cols: minCols, rows: minRows, chunks: []string{"", "", "q"}}
		term.onRead = closeAt(2, release)
		got := runRecovering(t, term, &options{tab: tabDetail}, src)
		if msg := fmt.Sprint(got); !strings.Contains(msg, "dashboard compose: boom while quitting") {
			t.Fatalf("recovered %q, want the compose panic re-raised after the quit", msg)
		}
		checkRestored(t, term)
	})
}

func closeAt(n int, ch chan struct{}) func(int) {
	return func(read int) {
		if read == n {
			close(ch)
		}
	}
}
