package lsp

import (
	"strings"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/testenv"
)

func blockedRefresh(t *testing.T, grace time.Duration) (*session, *blockingModel) {
	t.Helper()
	root := fixtureRoot(t)
	cfg := newConfig(root)
	cfg.lim.grace = grace
	blocking := &blockingModel{
		ReadModel: productionLayer(cfg, []servedRoot{newServedRoot(root, false)}),
		entered:   make(chan struct{}, 1),
		release:   make(chan struct{}),
	}
	cfg.Layer = blocking
	s := startSession(t, cfg)
	s.initialize(1, nil)
	s.notify(methodInitialized, map[string]any{})
	s.barrier(2, 0)
	blocking.arm()
	s.request(3, methodExecuteCommand, map[string]any{"command": CommandRefresh})
	testenv.Until(t, func() bool {
		select {
		case <-blocking.entered:
			return true
		default:
			return false
		}
	})
	return s, blocking
}

func TestShutdownDrainKeepsReading(t *testing.T) {
	t.Parallel()
	s, _ := blockedRefresh(t, time.Hour)
	s.request(4, methodShutdown, nil)
	s.notify(methodCancel, map[string]any{"id": 3})
	before, shut := s.awaitResponse(4)
	if shut.Error != nil || string(shut.Result) != "null" {
		t.Fatalf("shutdown answered %s", shut.raw)
	}
	_, refresh := s.awaitResponse(3)
	wantError(t, "the canceled refresh", &refresh, rpcRequestCancelled)
	if string(before[len(before)-1].ID) != "3" {
		t.Fatalf("the refresh answer did not precede the shutdown answer: %s", before[len(before)-1].raw)
	}
	s.notify(methodExit, nil)
	if err := s.wait(); err != nil {
		t.Fatal(err)
	}
}

func TestShutdownGraceCancelsStragglers(t *testing.T) {
	t.Parallel()
	s, _ := blockedRefresh(t, 10*time.Millisecond)
	s.request(4, methodShutdown, nil)
	_, shut := s.awaitResponse(4)
	_, refresh := s.awaitResponse(3)
	wantError(t, "the straggling refresh", &refresh, rpcRequestCancelled)
	if shut.Error != nil {
		t.Fatalf("shutdown answered %s", shut.raw)
	}
	s.notify(methodExit, nil)
	if err := s.wait(); err != nil {
		t.Fatal(err)
	}
}

func TestExitDuringDrainIsClean(t *testing.T) {
	t.Parallel()
	s, _ := blockedRefresh(t, 20*time.Millisecond)
	s.request(4, methodShutdown, nil)
	s.notify(methodExit, nil)
	if err := s.wait(); err != nil {
		t.Fatalf("Serve = %v, want a clean exit after shutdown", err)
	}
	_, refresh := s.awaitResponse(3)
	wantError(t, "the refresh outliving the grace", &refresh, rpcRequestCancelled)
	if _, shut := s.awaitResponse(4); shut.Error != nil {
		t.Fatalf("shutdown answered %s", shut.raw)
	}
}

func TestExitDuringDrainDeliversAnswers(t *testing.T) {
	t.Parallel()
	s, blocking := blockedRefresh(t, time.Hour)
	s.request(4, methodShutdown, nil)
	s.notify(methodExit, nil)
	testenv.Until(t, func() bool {
		s.server.callMu.Lock()
		defer s.server.callMu.Unlock()
		return s.server.exited
	})
	close(blocking.release)
	if err := s.wait(); err != nil {
		t.Fatal(err)
	}
	if _, refresh := s.awaitResponse(3); refresh.Error != nil {
		t.Fatalf("the pipelined refresh answered %s, want its result", refresh.raw)
	}
}

func TestShutdownDrainsInFlightRequests(t *testing.T) {
	t.Parallel()
	s, blocking := blockedRefresh(t, time.Hour)
	s.request(4, methodShutdown, nil)
	testenv.Until(t, func() bool {
		s.server.callMu.Lock()
		defer s.server.callMu.Unlock()
		return s.server.shutdown
	})
	close(blocking.release)
	before, shut := s.awaitResponse(4)
	if shut.Error != nil {
		t.Fatalf("shutdown answered %s", shut.raw)
	}
	_, refresh := s.awaitResponse(3)
	if refresh.Error != nil || !strings.Contains(string(refresh.Result), `"bundle":"local-1"`) {
		t.Fatalf("in-flight refresh answered %s, want its result", refresh.raw)
	}
	if string(before[len(before)-1].ID) != "3" {
		t.Fatalf("the refresh answer did not precede the shutdown answer: %s", before[len(before)-1].raw)
	}
	s.notify(methodExit, nil)
	if err := s.wait(); err != nil {
		t.Fatal(err)
	}
}

func TestSlowComposeNeverStallsTheReadLoop(t *testing.T) {
	t.Parallel()
	s, _ := blockedRefresh(t, time.Hour)
	root := s.server.cfg.Roots[0]
	uri := fileURI(root, "notes.txt")
	openDoc(s, uri, 2, notesText)
	writeBundle(t, root, "local-1",
		findingJSON(sigCrit, "false-positive", "critical", "notes.txt", 2),
		findingJSON(sigImp, "open", "important", "other.go", 4),
	)
	s.notify(methodDidSave, map[string]any{"textDocument": map[string]any{"uri": uri}})
	s.notify(methodCancel, map[string]any{"id": 3})
	_, refresh := s.awaitResponse(3)
	wantError(t, "the blocked refresh", &refresh, rpcRequestCancelled)
	got := ""
	for _, p := range publishes(t, s.snapshot()) {
		if p.URI == uri && p.Version != nil {
			got = summarize([]publishParams{p})
		}
	}
	if !strings.HasPrefix(got, uri+" v2 ") {
		t.Fatalf("the didOpen behind a blocked compose published %q", got)
	}
	testenv.Until(t, func() bool {
		ps := publishes(t, s.snapshot())
		return len(ps) > 0 && summarize(ps[len(ps)-1:]) == uri+" v2 "
	})
	if err := s.finish(4); err != nil {
		t.Fatal(err)
	}
}
