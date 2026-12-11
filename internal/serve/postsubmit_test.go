package serve

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stainless-code/verdict/internal/cli"
	"github.com/stainless-code/verdict/internal/core"
	postcore "github.com/stainless-code/verdict/internal/core/post"
	"github.com/stainless-code/verdict/internal/forgejo"
	"github.com/stainless-code/verdict/internal/storelock"
	"github.com/stainless-code/verdict/internal/testenv"
)

func postServer(
	t *testing.T, cfg *Config, preview PostPreviewRunner, submit PostSubmitRunner,
) (*httptest.Server, *Server) {
	t.Helper()
	if cfg.Now == nil {
		cfg.Now = fixedNow
	}
	cfg.Port, cfg.Token = testPort, testToken
	cfg.AllowPost = true
	cfg.VerifyRunner = okVerifyRunner()
	cfg.PostPreviewRunner = preview
	cfg.PostSubmitRunner = submit
	server, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ts := httptest.NewServer(server.Handler())
	ts.Client().CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	t.Cleanup(ts.Close)
	t.Cleanup(func() { server.jobs.stop() })
	return ts, server
}

func dryRunResponse(req *postcore.Request) *postcore.Response {
	return &postcore.Response{
		Repo: req.Repo, Pr: req.Pr, At: "2026-11-12T09:00:00Z",
		Data:     renderedData(),
		Warnings: []string{}, Next: "payload NOT posted (dry-run)",
	}
}

func renderedData() *core.PostData {
	return &core.PostData{
		DryRun: true, Event: "COMMENT", CommitID: headA,
		RenderedComments: []core.RenderedComment{{Label: "Review body", Text: "the review"}},
		RenderedHash:     "hash-default",
	}
}

func submittedResponse(req *postcore.Request) *postcore.Response {
	return &postcore.Response{
		Repo: req.Repo, Pr: req.Pr, At: "2026-11-12T09:00:00Z",
		Data:     &core.PostData{DryRun: false, Event: "COMMENT", CommitID: headA},
		Warnings: []string{}, Next: "submitted",
	}
}

func TestStartForwardsTheRunnerEnvAndEffective(t *testing.T) {
	t.Parallel()
	root := writeFixture(t, fixtureFiles())
	env := map[string]string{"FORGEJO_HOST": "https://forgejo.invalid", "FORGEJO_TOKEN": "app-token"}
	effective := cli.Defaults()
	effective.PublishFooter = "false"
	effective.PublishLogoURL = "https://example.invalid/logo.svg"
	out := &syncBuffer{}
	runner := &cli.Runner{Out: out, Human: out, Diag: out, Now: fixedNow, Effective: effective}
	server, code, ok := start(t.Context(), runner, &serveOptions{root: root, layer: testLayer(root, nil)},
		root, Request{Env: env})
	if !ok {
		t.Fatalf("start refused with code %d: %s", code, out.String())
	}
	defer func() { _ = server.Close() }()
	if !maps.Equal(env, server.cfg.Env) {
		t.Errorf("start Env = %v, want the CLI's %v", server.cfg.Env, env)
	}
	if server.cfg.Effective != effective {
		t.Errorf("start Effective = %+v, want the runner's %+v", server.cfg.Effective, effective)
	}
}

func TestServedPostRequestsCarryConfigEnvAndEffective(t *testing.T) {
	t.Parallel()
	root := writeFixture(t, fixtureFiles())
	env := map[string]string{"FORGEJO_HOST": "https://forgejo.invalid", "FORGEJO_TOKEN": "app-token"}
	effective := core.Effective{
		PublishFooter:  "false",
		PublishLogoURL: "https://example.invalid/logo.svg",
	}
	var mu sync.Mutex
	var seen []*postcore.Request
	capture := func(req *postcore.Request) {
		mu.Lock()
		seen = append(seen, req)
		mu.Unlock()
	}
	preview := PostPreviewRunner(func(_ context.Context, req *postcore.Request) (*postcore.Response, *core.RefusalError) {
		capture(req)
		return dryRunResponse(req), nil
	})
	submit := PostSubmitRunner(func(_ context.Context, req *postcore.Request) (*postcore.Response, *core.RefusalError) {
		capture(req)
		return submittedResponse(req), nil
	})
	ts, server := postServer(t, &Config{
		Layer: testLayer(root, nil), Env: env, Effective: effective,
	}, preview, submit)
	rootID := rootIDOf(t, ts, bearer())
	digest, nonce := mintPreview(t, ts, server, rootID, "1234")
	got := post(t, ts, postSubmitPath, submitBody(rootID, "1234", digest, nonce, new(true)), writeHeaders(server))
	if got.status != http.StatusOK {
		t.Fatalf("submit = %d %s, want 200", got.status, got.body)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 3 {
		t.Fatalf("post requests = %d, want the preview, the submit's re-render, and the submit", len(seen))
	}
	for i, req := range seen {
		requireCarried(t, i, req, env, &effective, i < 2)
	}
}

func requireCarried(t *testing.T, i int, req *postcore.Request, env map[string]string, effective *core.Effective, dryRun bool) {
	t.Helper()
	if req.Flags.DryRun != dryRun {
		t.Errorf("request %d DryRun = %v, want %v", i, req.Flags.DryRun, dryRun)
	}
	if !maps.Equal(env, req.Env) {
		t.Errorf("request %d Env = %v, want %v", i, req.Env, env)
	}
	if req.Effective != *effective {
		t.Errorf("request %d Effective = %+v, want %+v", i, req.Effective, *effective)
	}
}

func TestServedPostDefaultEffectiveIsTheCLIDefault(t *testing.T) {
	t.Parallel()
	root := writeFixture(t, fixtureFiles())
	var got core.Effective
	preview := PostPreviewRunner(func(_ context.Context, req *postcore.Request) (*postcore.Response, *core.RefusalError) {
		got = req.Effective
		return dryRunResponse(req), nil
	})
	ts, server := postServer(t, &Config{Layer: testLayer(root, nil)}, preview,
		PostSubmitRunner(func(_ context.Context, req *postcore.Request) (*postcore.Response, *core.RefusalError) {
			return submittedResponse(req), nil
		}))
	rootID := rootIDOf(t, ts, bearer())
	mintPreview(t, ts, server, rootID, "1234")
	if got != core.Defaults() {
		t.Errorf("preview Effective = %+v, want core.Defaults() %+v", got, core.Defaults())
	}
}

func forgejoGateRunners() (PostPreviewRunner, PostSubmitRunner) {
	preview := PostPreviewRunner(func(_ context.Context, req *postcore.Request) (*postcore.Response, *core.RefusalError) {
		if ref := forgejo.Auth(req.Env); ref != nil {
			return nil, ref
		}
		return dryRunResponse(req), nil
	})
	submit := PostSubmitRunner(func(_ context.Context, req *postcore.Request) (*postcore.Response, *core.RefusalError) {
		return submittedResponse(req), nil
	})
	return preview, submit
}

func TestForgejoAuthGateReadsConfigEnv(t *testing.T) {
	t.Parallel()
	preview, submit := forgejoGateRunners()
	root := writeFixture(t, fixtureFiles())
	env := map[string]string{"FORGEJO_HOST": "https://forgejo.invalid", "FORGEJO_TOKEN": "app-token"}
	ts, server := postServer(t, &Config{Layer: testLayer(root, nil), Env: env}, preview, submit)
	rootID := rootIDOf(t, ts, bearer())
	id := createPostPreviewJobOn(t, ts, server, rootID, "1234")
	snap := awaitJobTerminal(t, ts, id)
	if asString(t, snap["status"]) != jobStatusSucceeded {
		t.Fatalf("preview = %v, want succeeded", snap)
	}
	if _, ok := asMap(t, snap["result"])["preview_digest"]; !ok {
		t.Errorf("succeeded preview has no digest: %v", snap)
	}
}

func TestForgejoAuthGateRefusesAnEmptyEnv(t *testing.T) {
	t.Parallel()
	preview, submit := forgejoGateRunners()
	root := writeFixture(t, fixtureFiles())
	ts, server := postServer(t, &Config{Layer: testLayer(root, nil), Env: map[string]string{}}, preview, submit)
	rootID := rootIDOf(t, ts, bearer())
	id := createPostPreviewJobOn(t, ts, server, rootID, "1234")
	snap := awaitJobTerminal(t, ts, id)
	if asString(t, snap["status"]) != jobStatusFailed {
		t.Fatalf("preview = %v, want failed", snap)
	}
	if code := asString(t, asMap(t, snap["error"])["code"]); code != "auth-missing" {
		t.Errorf("preview error code = %q, want auth-missing (%v)", code, snap)
	}
	if _, ok := snap["result"]; ok {
		t.Errorf("refused preview published a result: %v", snap)
	}
}

func TestPreviewStoreConcurrentConsume(t *testing.T) {
	t.Parallel()
	store := &previewStore{entries: map[string]*previewEntry{}, now: fixedNow, ttl: previewTTL}
	nonce, err := store.mint("root", "1234", "digest", "fingerprint", "rendered", "o/r")
	if err != nil {
		t.Fatalf("mint: %v", err)
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	var wins atomic.Int32
	for range 2 {
		wg.Go(func() {
			<-start
			if _, ok := store.consume(nonce, "root", "1234", "digest"); ok {
				wins.Add(1)
			}
		})
	}
	close(start)
	wg.Wait()
	if wins.Load() != 1 {
		t.Errorf("consume wins = %d, want exactly 1", wins.Load())
	}
}

func TestConcurrentPreviewJobsMintOnDifferentBundles(t *testing.T) { //nolint:revive // the rendezvous and its two asserts read as one block
	t.Parallel()
	root := writeFixture(t, fixtureFiles())
	release := make(chan struct{})
	var arrived atomic.Int32
	preview := PostPreviewRunner(func(_ context.Context, req *postcore.Request) (*postcore.Response, *core.RefusalError) {
		if arrived.Add(1) == 2 {
			close(release)
		}
		select {
		case <-release:
		case <-time.After(15 * time.Second):
			return nil, &core.RefusalError{Code: "test-assert", Message: "the two preview jobs never met"}
		}
		return dryRunResponse(req), nil
	})
	ts, server := postServer(t, &Config{Layer: testLayer(root, nil)}, preview,
		PostSubmitRunner(func(_ context.Context, req *postcore.Request) (*postcore.Response, *core.RefusalError) {
			return submittedResponse(req), nil
		}))
	rootID := rootIDOf(t, ts, bearer())
	ids := make([]string, 0, 2)
	for _, bundle := range []string{"1234", "local-1"} {
		ids = append(ids, createPostPreviewJobOn(t, ts, server, rootID, bundle))
	}
	if len(ids) != 2 || ids[0] == ids[1] {
		t.Fatalf("job ids = %v, want two distinct previews", ids)
	}
	for _, id := range ids {
		snap := awaitJobTerminal(t, ts, id)
		if asString(t, snap["status"]) != jobStatusSucceeded {
			t.Fatalf("preview %s = %v, want succeeded", id, snap)
		}
		result := asMap(t, snap["result"])
		if result["preview_digest"] == nil || result["preview_nonce"] == nil {
			t.Errorf("preview %s published no digest or nonce: %v", id, result)
		}
	}
}

func TestPreviewDigestFramesFields(t *testing.T) {
	t.Parallel()
	wire := []byte("wire")
	if previewDigest("ab", "c", "fp", wire) == previewDigest("a", "bc", "fp", wire) {
		t.Error("previewDigest collides on root \"ab\"+bundle \"c\" against root \"a\"+bundle \"bc\"")
	}
	if previewDigest("root", "1234", "ab", wire) == previewDigest("root", "1234", "a", []byte("b"+string(wire))) {
		t.Error("previewDigest collides on a fingerprint moved into the wire")
	}
}

func TestBundleFingerprintFramesFields(t *testing.T) {
	t.Parallel()
	first := writeFixture(t, map[string]string{
		".verdict/state/7/findings.json": "x",
		".verdict/state/7/review.json":   "review.jsonx",
	})
	second := writeFixture(t, map[string]string{
		".verdict/state/7/findings.json": "xreview.json",
		".verdict/state/7/review.json":   "x",
	})
	dirA := filepath.Join(first, ".verdict", "state", "7")
	dirB := filepath.Join(second, ".verdict", "state", "7")
	gotA, err := bundleFingerprint(dirA)
	if err != nil {
		t.Fatalf("fingerprint %s: %v", dirA, err)
	}
	gotB, err := bundleFingerprint(dirB)
	if err != nil {
		t.Fatalf("fingerprint %s: %v", dirB, err)
	}
	if gotA == gotB {
		t.Error("bundleFingerprint collides when content shifts across file boundaries")
	}
}

func TestBundleFingerprintRefusesUnreadableDiff(t *testing.T) {
	t.Parallel()
	root := writeFixture(t, fixtureFiles())
	dir := filepath.Join(root, ".verdict", "state", "1234")
	if err := os.Mkdir(filepath.Join(dir, "full.diff"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := bundleFingerprint(dir)
	if err == nil {
		t.Fatalf("bundleFingerprint = %q, nil; want an unreadable-diff error", got)
	}
	if !strings.Contains(err.Error(), "full.diff") {
		t.Errorf("error = %v, want it to name full.diff", err)
	}
	ts, server := postServer(t, &Config{Layer: testLayer(root, nil)},
		PostPreviewRunner(func(_ context.Context, req *postcore.Request) (*postcore.Response, *core.RefusalError) {
			return dryRunResponse(req), nil
		}),
		PostSubmitRunner(func(_ context.Context, req *postcore.Request) (*postcore.Response, *core.RefusalError) {
			return submittedResponse(req), nil
		}))
	rootID := rootIDOf(t, ts, bearer())
	id := createPostPreviewJobOn(t, ts, server, rootID, "1234")
	snap := awaitJobTerminal(t, ts, id)
	if asString(t, snap["status"]) != jobStatusFailed {
		t.Fatalf("preview = %v, want failed", snap)
	}
	if code := asString(t, asMap(t, snap["error"])["code"]); code != codeBundleUnreadable {
		t.Errorf("preview error code = %q, want %q (%v)", code, codeBundleUnreadable, snap)
	}
	if _, ok := snap["result"]; ok {
		t.Errorf("unfingerprintable preview published a result: %v", snap)
	}
}

func TestPreviewRefusedWhenCSPRNFails(t *testing.T) {
	t.Parallel()
	root := writeFixture(t, fixtureFiles())
	ts, server := postServer(t, &Config{Layer: testLayer(root, nil)},
		PostPreviewRunner(func(_ context.Context, req *postcore.Request) (*postcore.Response, *core.RefusalError) {
			return dryRunResponse(req), nil
		}),
		PostSubmitRunner(func(_ context.Context, req *postcore.Request) (*postcore.Response, *core.RefusalError) {
			return submittedResponse(req), nil
		}))
	server.previews.random = func([]byte) (int, error) { return 0, errors.New("entropy unavailable") }
	rootID := rootIDOf(t, ts, bearer())
	id := createPostPreviewJobOn(t, ts, server, rootID, "1234")
	snap := awaitJobTerminal(t, ts, id)
	if asString(t, snap["status"]) != jobStatusFailed {
		t.Fatalf("preview = %v, want failed", snap)
	}
	if code := asString(t, asMap(t, snap["error"])["code"]); code != codeNonceFailed {
		t.Errorf("preview error code = %q, want %q (%v)", code, codeNonceFailed, snap)
	}
}

func TestPostSubmitSurvivesACanceledRequest(t *testing.T) {
	t.Parallel()
	root := writeFixture(t, fixtureFiles())
	preview := PostPreviewRunner(func(_ context.Context, req *postcore.Request) (*postcore.Response, *core.RefusalError) {
		return dryRunResponse(req), nil
	})
	submit := PostSubmitRunner(func(ctx context.Context, req *postcore.Request) (*postcore.Response, *core.RefusalError) {
		if err := ctx.Err(); err != nil {
			return nil, &core.RefusalError{Code: "canceled", Message: "submit context was canceled"}
		}
		return submittedResponse(req), nil
	})
	ts, server := postServer(t, &Config{Layer: testLayer(root, nil)}, preview, submit)
	rootID := rootIDOf(t, ts, bearer())
	digest, nonce := mintPreview(t, ts, server, rootID, "1234")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, postSubmitPath,
		strings.NewReader(submitBody(rootID, "1234", digest, nonce, new(true))))
	req.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	server.handlePostSubmit(recorder, req)
	if recorder.Code != http.StatusOK {
		t.Fatalf("submit = %d %s, want 200 with the tab closed", recorder.Code, recorder.Body)
	}
	if !strings.Contains(recorder.Body.String(), `"error": null`) {
		t.Errorf("submit = %s, want a success envelope: the closed tab aborted the post", recorder.Body)
	}
}

func okPostRunners() (PostPreviewRunner, PostSubmitRunner) {
	return func(_ context.Context, req *postcore.Request) (*postcore.Response, *core.RefusalError) {
			return dryRunResponse(req), nil
		}, func(_ context.Context, req *postcore.Request) (*postcore.Response, *core.RefusalError) {
			return submittedResponse(req), nil
		}
}

func TestPostSubmitStoreBusyIs503(t *testing.T) {
	t.Parallel()
	root := writeFixture(t, fixtureFiles())
	preview, submit := okPostRunners()
	ts, server := postServer(t, &Config{Layer: testLayer(root, nil), LockWait: 50 * time.Millisecond}, preview, submit)
	rootID := rootIDOf(t, ts, bearer())
	digest, nonce := mintPreviewSnapshotPair(t, ts, server, rootID)
	store := filepath.Join(mustAbs(t, root), ".verdict", "state", "1234", "findings.json")
	unlock, err := storelock.Acquire(store, storelock.DefaultWait)
	if err != nil {
		t.Fatalf("hold the bundle lock: %v", err)
	}
	t.Cleanup(unlock)

	got := post(t, ts, postSubmitPath, submitBody(rootID, "1234", digest, nonce, new(true)), writeHeaders(server))
	if got.status != http.StatusServiceUnavailable || !strings.Contains(string(got.body), `"reason":"store-busy"`) {
		t.Fatalf("submit under a held lock = %d %s, want 503 store-busy", got.status, got.body)
	}
}

func mintPreviewSnapshotPair(t *testing.T, ts *httptest.Server, server *Server, rootID string) (digest, nonce string) {
	t.Helper()
	digest, nonce, _ = mintPreviewSnapshot(t, ts, server, rootID, "1234")
	return digest, nonce
}

func TestPostSubmitDefinitiveRefusalSurvivesTheDeadline(t *testing.T) { //nolint:revive // one matrix of boundary refusals
	t.Parallel()
	cases := []struct {
		name, code, want string
		stopped          bool
	}{
		{name: "already-posted keeps its code", code: "already-posted", want: "already-posted"},
		{name: "post-failed from a stopped call is the timeout", code: postcore.CodePostFailed, want: codePostTimeout, stopped: true},
		{name: "the host's own post-failed keeps its code", code: postcore.CodePostFailed, want: postcore.CodePostFailed},
		{name: "canceled at the deadline is the timeout", code: "canceled", want: codePostTimeout},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := writeFixture(t, fixtureFiles())
			deadline := newManualDeadline(t.Context())
			entered := make(chan struct{})
			preview, _ := okPostRunners()
			submit := PostSubmitRunner(func(ctx context.Context, _ *postcore.Request) (*postcore.Response, *core.RefusalError) {
				close(entered)
				<-ctx.Done()
				return nil, &core.RefusalError{Code: tc.code, Message: "refused at the boundary", ContextStopped: tc.stopped}
			})
			_, server := postServer(t, &Config{Layer: testLayer(root, nil)}, preview, submit)
			bundleDir := filepath.Join(mustAbs(t, root), ".verdict", "state", "1234")
			answered := make(chan *core.RefusalError, 1)
			go func() {
				_, ref := server.invokePostSubmit(deadline, &postSubmitBody{Bundle: "1234"}, mustAbs(t, root), bundleDir,
					&previewEntry{repo: "acme/app", rendered: "digest"})
				answered <- ref
			}()
			awaitClosed(t, entered)
			deadline.fire()
			var ref *core.RefusalError
			testenv.Until(t, func() bool {
				select {
				case ref = <-answered:
					return true
				default:
					return false
				}
			})
			if ref == nil || ref.Code != tc.want {
				t.Errorf("refusal = %+v, want code %q", ref, tc.want)
			}
		})
	}
}

func TestPostSubmitStoppedCallKeepsPostsReason(t *testing.T) { //nolint:revive // both ends of the context share the assertions
	t.Parallel()
	const reported = "post failed: HTTP 422: Validation Failed"
	ended := func(t *testing.T) map[string]context.Context {
		t.Helper()
		expired := newManualDeadline(t.Context())
		expired.fire()
		shutdown, cancel := context.WithCancel(t.Context())
		cancel()
		return map[string]context.Context{codePostTimeout: expired, codeCanceled: shutdown}
	}
	for want, ctx := range ended(t) {
		t.Run(want, func(t *testing.T) {
			t.Parallel()
			root := writeFixture(t, fixtureFiles())
			preview, _ := okPostRunners()
			submit := PostSubmitRunner(func(context.Context, *postcore.Request) (*postcore.Response, *core.RefusalError) {
				return nil, &core.RefusalError{
					Code: postcore.CodePostFailed, Message: reported, RetryAt: "2026-11-02T12:05:00Z", ContextStopped: true,
				}
			})
			_, server := postServer(t, &Config{Layer: testLayer(root, nil)}, preview, submit)
			bundleDir := filepath.Join(mustAbs(t, root), ".verdict", "state", "1234")
			_, ref := server.invokePostSubmit(ctx, &postSubmitBody{Bundle: "1234"}, mustAbs(t, root), bundleDir,
				&previewEntry{repo: "acme/app", rendered: "digest"})
			if ref == nil || ref.Code != want {
				t.Fatalf("refusal = %+v, want code %q", ref, want)
			}
			for _, part := range []string{"may or may not have recorded the review", "(post reported: " + reported + ")"} {
				if !strings.Contains(ref.Message, part) {
					t.Errorf("message = %q, want %q", ref.Message, part)
				}
			}
			if ref.RetryAt != "2026-11-02T12:05:00Z" {
				t.Errorf("retry_at = %q, want post's own", ref.RetryAt)
			}
		})
	}
}

func TestBundleFingerprintCoversEveryPostInput(t *testing.T) { //nolint:revive // one loop asserts each input moves the fingerprint
	t.Parallel()
	want := []string{
		"findings.json", "PR.json", "source.json", "review.json", "post.json",
		"controls.json", "record.json", "identity.json", "provenance.json",
	}
	if !slices.Equal(fingerprintFiles, want) {
		t.Fatalf("fingerprintFiles = %v, want %v", fingerprintFiles, want)
	}
	dir := t.TempDir()
	base, err := bundleFingerprint(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range want {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
		got, err := bundleFingerprint(dir)
		if err != nil {
			t.Fatal(err)
		}
		if got == base {
			t.Errorf("creating %s left the fingerprint unchanged", name)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPostSubmitPostJSONAfterPreviewIsStale(t *testing.T) {
	t.Parallel()
	root := writeFixture(t, fixtureFiles())
	ts, server, counts := postSubmitServer(t, testLayer(root, nil), true)
	rootID := rootIDOf(t, ts, bearer())
	digest, nonce := mintPreview(t, ts, server, rootID, "1234")
	receipt := filepath.Join(mustAbs(t, root), ".verdict", "state", "1234", "post.json")
	if err := os.WriteFile(receipt, []byte(`{"head":"`+headA+`"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	got := post(t, ts, postSubmitPath, submitBody(rootID, "1234", digest, nonce, new(true)), writeHeaders(server))
	if got.status != http.StatusConflict || !strings.Contains(string(got.body), `"reason":"stale-preview"`) {
		t.Errorf("post.json after preview = %d %s, want 409 stale-preview", got.status, got.body)
	}
	if submits := counts.submits(); submits != 0 {
		t.Errorf("postcore submits = %d, want 0", submits)
	}
}

func TestPreviewStoreEvictsTheOldestWhenFull(t *testing.T) { //nolint:revive // mint loop and the eviction asserts read as one flow
	t.Parallel()
	tick := time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC)
	store := &previewStore{
		entries: map[string]*previewEntry{}, ttl: previewTTL,
		now: func() time.Time { tick = tick.Add(time.Second); return tick },
	}
	nonces := make([]string, 0, maxPreviews+1)
	for range maxPreviews + 1 {
		nonce, err := store.mint("root", "1234", "digest", "fingerprint", "rendered", "o/r")
		if err != nil {
			t.Fatalf("mint: %v", err)
		}
		nonces = append(nonces, nonce)
	}
	if len(store.entries) != maxPreviews {
		t.Fatalf("store holds %d entries, want %d", len(store.entries), maxPreviews)
	}
	if _, ok := store.entries[nonces[0]]; ok {
		t.Error("the oldest nonce survived a full store; an arbitrary entry was evicted")
	}
	for _, nonce := range nonces[1:] {
		if _, ok := store.entries[nonce]; !ok {
			t.Fatalf("a newer nonce %s was evicted instead of the oldest", nonce)
		}
	}
}

func heldBundleLock(t *testing.T, root, bundle string) (release func()) {
	t.Helper()
	store := filepath.Join(mustAbs(t, root), ".verdict", "state", bundle, "findings.json")
	unlock, err := storelock.Acquire(store, storelock.DefaultWait)
	if err != nil {
		t.Fatalf("hold the bundle lock: %v", err)
	}
	var once sync.Once
	release = func() { once.Do(unlock) }
	t.Cleanup(release)
	return release
}

func TestPostSubmitBusyLockKeepsTheNonce(t *testing.T) {
	t.Parallel()
	root := writeFixture(t, fixtureFiles())
	ts, server, counts := postSubmitServer(t, testLayer(root, nil), true)
	server.cfg.LockWait = 50 * time.Millisecond
	rootID := rootIDOf(t, ts, bearer())
	digest, nonce := mintPreview(t, ts, server, rootID, "1234")
	release := heldBundleLock(t, root, "1234")

	got := post(t, ts, postSubmitPath, submitBody(rootID, "1234", digest, nonce, new(true)), writeHeaders(server))
	if got.status != http.StatusServiceUnavailable || !strings.Contains(string(got.body), `"reason":"store-busy"`) {
		t.Fatalf("submit under a held lock = %d %s, want 503 store-busy", got.status, got.body)
	}
	if submits := counts.submits(); submits != 0 {
		t.Fatalf("postcore submits under a held lock = %d, want 0", submits)
	}
	release()
	got = post(t, ts, postSubmitPath, submitBody(rootID, "1234", digest, nonce, new(true)), writeHeaders(server))
	if got.status != http.StatusOK || !strings.Contains(string(got.body), `"error": null`) {
		t.Fatalf("retry with the same nonce = %d %s, want 200 success", got.status, got.body)
	}
	if submits := counts.submits(); submits != 1 {
		t.Errorf("postcore submits = %d, want exactly 1", submits)
	}
	got = post(t, ts, postSubmitPath, submitBody(rootID, "1234", digest, nonce, new(true)), writeHeaders(server))
	if got.status != http.StatusConflict {
		t.Errorf("replay after the post = %d %s, want 409", got.status, got.body)
	}
}

func requireNoValidityPromise(t *testing.T, message string) {
	t.Helper()
	if strings.Contains(message, "still valid") {
		t.Errorf("message promises the preview is still valid: %q", message)
	}
}

func TestPostSubmitLockWaitEndedByTheContext(t *testing.T) { //nolint:revive // one matrix of lock-wait endings
	t.Parallel()
	cases := []struct {
		setup func(*Server)
		name  string
		want  string
	}{
		{name: "deadline", want: codePostTimeout, setup: func(*Server) {}},
		{name: "shutdown", want: codeCanceled, setup: func(s *Server) { s.beginStop() }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := writeFixture(t, fixtureFiles())
			ts, server, counts := postSubmitServer(t, testLayer(root, nil), true)
			server.cfg.PostTimeout = 100 * time.Millisecond
			rootID := rootIDOf(t, ts, bearer())
			digest, nonce := mintPreview(t, ts, server, rootID, "1234")
			release := heldBundleLock(t, root, "1234")
			tc.setup(server)

			got := post(t, ts, postSubmitPath, submitBody(rootID, "1234", digest, nonce, new(true)), writeHeaders(server))
			if got.status != http.StatusOK {
				t.Fatalf("submit = %d %s, want 200 typed refusal, not 500", got.status, got.body)
			}
			errObj := asMap(t, decode(t, got.body)["error"])
			if code := asString(t, errObj["code"]); code != tc.want {
				t.Errorf("error code = %q, want %q (%s)", code, tc.want, got.body)
			}
			requireNoValidityPromise(t, asString(t, errObj["message"]))
			if submits := counts.submits(); submits != 0 {
				t.Errorf("postcore submits = %d, want 0", submits)
			}
			if _, ok := server.previews.peek(nonce, rootID, "1234", digest); !ok {
				t.Error("the lock-wait refusal spent the nonce")
			}
			release()
		})
	}
}

func TestPostSubmitConcurrentSameNonceOnePost(t *testing.T) {
	t.Parallel()
	root := writeFixture(t, fixtureFiles())
	ts, server, counts := postSubmitServer(t, testLayer(root, nil), true)
	rootID := rootIDOf(t, ts, bearer())
	digest, nonce := mintPreview(t, ts, server, rootID, "1234")
	release := heldBundleLock(t, root, "1234")
	body := submitBody(rootID, "1234", digest, nonce, new(true))
	first, second := submitAsync(t, ts, server, body), submitAsync(t, ts, server, body)
	release()
	var ok, stale int
	for _, got := range []result{awaitResult(t, first), awaitResult(t, second)} {
		switch {
		case got.status == http.StatusOK && strings.Contains(string(got.body), `"error": null`):
			ok++
		case got.status == http.StatusConflict:
			stale++
		default:
			t.Errorf("submit = %d %s, want 200 success or 409 stale-preview", got.status, got.body)
		}
	}
	if ok != 1 || stale != 1 {
		t.Errorf("outcomes = %d success, %d stale, want exactly 1 and 1", ok, stale)
	}
	if submits := counts.submits(); submits != 1 {
		t.Errorf("postcore submits = %d, want exactly 1", submits)
	}
}

func awaitResult(t *testing.T, answered <-chan result) result {
	t.Helper()
	var got result
	testenv.Until(t, func() bool {
		select {
		case got = <-answered:
			return true
		default:
			return false
		}
	})
	return got
}

func TestPostSubmitStaleBundleSpendsTheNonce(t *testing.T) {
	t.Parallel()
	root := writeFixture(t, fixtureFiles())
	ts, server, counts := postSubmitServer(t, testLayer(root, nil), true)
	rootID := rootIDOf(t, ts, bearer())
	digest, nonce := mintPreview(t, ts, server, rootID, "1234")
	receipt := filepath.Join(mustAbs(t, root), ".verdict", "state", "1234", "post.json")
	original, err := os.ReadFile(receipt)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(receipt, []byte(`{"head":"`+headA+`"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	body := submitBody(rootID, "1234", digest, nonce, new(true))
	if got := post(t, ts, postSubmitPath, body, writeHeaders(server)); got.status != http.StatusConflict {
		t.Fatalf("stale submit = %d %s, want 409", got.status, got.body)
	}
	if err := os.WriteFile(receipt, original, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := post(t, ts, postSubmitPath, body, writeHeaders(server)); got.status != http.StatusConflict {
		t.Errorf("replay after a stale refusal = %d %s, want 409: the stale preview kept a live nonce", got.status, got.body)
	}
	if submits := counts.submits(); submits != 0 {
		t.Errorf("postcore submits = %d, want 0", submits)
	}
}

func TestPostSubmitWriteDuringPreviewIsStale(t *testing.T) {
	t.Parallel()
	root := writeFixture(t, fixtureFiles())
	receipt := filepath.Join(mustAbs(t, root), ".verdict", "state", "1234", "post.json")
	preview := PostPreviewRunner(func(_ context.Context, req *postcore.Request) (*postcore.Response, *core.RefusalError) {
		if err := os.WriteFile(receipt, []byte(`{"head":"`+headA+`"}`), 0o644); err != nil {
			return nil, &core.RefusalError{Code: "test-assert", Message: err.Error()}
		}
		return dryRunResponse(req), nil
	})
	var submits atomic.Int32
	submit := PostSubmitRunner(func(_ context.Context, req *postcore.Request) (*postcore.Response, *core.RefusalError) {
		submits.Add(1)
		return submittedResponse(req), nil
	})
	ts, server := postServer(t, &Config{Layer: testLayer(root, nil)}, preview, submit)
	rootID := rootIDOf(t, ts, bearer())
	digest, nonce := mintPreviewSnapshotPair(t, ts, server, rootID)
	got := post(t, ts, postSubmitPath, submitBody(rootID, "1234", digest, nonce, new(true)), writeHeaders(server))
	if got.status != http.StatusConflict || !strings.Contains(string(got.body), `"reason":"stale-preview"`) {
		t.Errorf("write during the preview = %d %s, want 409 stale-preview", got.status, got.body)
	}
	if n := submits.Load(); n != 0 {
		t.Errorf("postcore submits = %d, want 0", n)
	}
}

func renderingPreview(render func(n int) (body, hash string)) PostPreviewRunner {
	var calls atomic.Int32
	return func(_ context.Context, req *postcore.Request) (*postcore.Response, *core.RefusalError) {
		resp := dryRunResponse(req)
		body, hash := render(int(calls.Add(1)))
		resp.Data.RenderedComments = []core.RenderedComment{{Label: "Review body", Text: body}}
		resp.Data.RenderedHash = hash
		return resp, nil
	}
}

func TestPostSubmitRefusesAReviewThatRendersDifferently(t *testing.T) {
	t.Parallel()
	root := writeFixture(t, fixtureFiles())
	var submits atomic.Int32
	submit := PostSubmitRunner(func(_ context.Context, req *postcore.Request) (*postcore.Response, *core.RefusalError) {
		submits.Add(1)
		return submittedResponse(req), nil
	})
	preview := renderingPreview(func(n int) (string, string) {
		if n == 1 {
			return "the text the operator saw", "hash-shown"
		}
		return "a different review", "hash-swapped"
	})
	ts, server := postServer(t, &Config{Layer: testLayer(root, nil)}, preview, submit)
	rootID := rootIDOf(t, ts, bearer())
	digest, nonce, _ := mintPreviewSnapshot(t, ts, server, rootID, "1234")
	body := submitBody(rootID, "1234", digest, nonce, new(true))
	got := post(t, ts, postSubmitPath, body, writeHeaders(server))
	if got.status != http.StatusConflict || !strings.Contains(string(got.body), `"reason":"stale-preview"`) {
		t.Fatalf("a review that renders differently = %d %s, want 409 stale-preview", got.status, got.body)
	}
	if n := submits.Load(); n != 0 {
		t.Errorf("postcore submits = %d, want 0", n)
	}
	if _, ok := server.previews.peek(nonce, rootID, "1234", digest); ok {
		t.Error("the refused submit left the nonce spendable")
	}
}

func overwrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Error(err)
	}
}

func readText(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Error(err)
	}
	return string(raw)
}

func swapAfterReRender(t *testing.T, review string) PostPreviewRunner {
	t.Helper()
	var calls atomic.Int32
	return func(_ context.Context, req *postcore.Request) (*postcore.Response, *core.RefusalError) {
		resp := dryRunResponse(req)
		resp.Data.RenderedHash = readText(t, review)
		if calls.Add(1) == 2 {
			defer overwrite(t, review, `{"body":"swapped after the check"}`)
		}
		return resp, nil
	}
}

func pinCheckingSubmit(t *testing.T, review string, posts *atomic.Int32) PostSubmitRunner {
	t.Helper()
	return func(_ context.Context, req *postcore.Request) (*postcore.Response, *core.RefusalError) {
		if req.PinnedContentHash != "" && req.PinnedContentHash != readText(t, review) {
			return nil, &core.RefusalError{Code: postcore.CodePostContentChanged, Message: "not the previewed content"}
		}
		posts.Add(1)
		return submittedResponse(req), nil
	}
}

func TestPostSubmitPinsThePostToTheVerifiedContent(t *testing.T) {
	t.Parallel()
	root := writeFixture(t, fixtureFiles())
	review := filepath.Join(mustAbs(t, root), ".verdict", "state", "1234", "review.json")
	overwrite(t, review, `{"body":"as previewed"}`)
	var posts atomic.Int32
	ts, server := postServer(t, &Config{Layer: testLayer(root, nil)},
		swapAfterReRender(t, review), pinCheckingSubmit(t, review, &posts))
	rootID := rootIDOf(t, ts, bearer())
	digest, nonce, _ := mintPreviewSnapshot(t, ts, server, rootID, "1234")
	got := post(t, ts, postSubmitPath, submitBody(rootID, "1234", digest, nonce, new(true)), writeHeaders(server))
	if got.status != http.StatusConflict || !strings.Contains(string(got.body), `"reason":"post-content-changed"`) {
		t.Fatalf("a review changed after the verified render = %d %s, want 409 post-content-changed", got.status, got.body)
	}
	if strings.Contains(string(got.body), "stale-preview") {
		t.Errorf("the pin's refusal reads as a stale preview: %s", got.body)
	}
	if n := posts.Load(); n != 0 {
		t.Errorf("posted reviews = %d, want 0", n)
	}
	if _, ok := server.previews.peek(nonce, rootID, "1234", digest); ok {
		t.Error("the refused submit left the nonce spendable")
	}
}

func TestPostSubmitPostsTheReviewTheDialogShowed(t *testing.T) {
	t.Parallel()
	root := writeFixture(t, fixtureFiles())
	var submits atomic.Int32
	submit := PostSubmitRunner(func(_ context.Context, req *postcore.Request) (*postcore.Response, *core.RefusalError) {
		submits.Add(1)
		return submittedResponse(req), nil
	})
	preview := renderingPreview(func(int) (string, string) { return "## Review\n\n<b>raw</b> text", "hash-stable" })
	ts, server := postServer(t, &Config{Layer: testLayer(root, nil)}, preview, submit)
	rootID := rootIDOf(t, ts, bearer())
	digest, nonce, snap := mintPreviewSnapshot(t, ts, server, rootID, "1234")
	result := asMap(t, snap["result"])
	shown := asList(t, result["review_comments"])
	if len(shown) != 1 {
		t.Fatalf("review_comments = %v, want the one comment", shown)
	}
	if got := asString(t, asMap(t, shown[0])["text"]); got != "## Review\n\n<b>raw</b> text" {
		t.Errorf("review comment text = %q, want the rendered text verbatim", got)
	}
	if len(asList(t, result["review_omitted"])) != 0 {
		t.Errorf("review_omitted = %v, want none", result["review_omitted"])
	}
	got := post(t, ts, postSubmitPath, submitBody(rootID, "1234", digest, nonce, new(true)), writeHeaders(server))
	if got.status != http.StatusOK || !strings.Contains(string(got.body), `"error": null`) {
		t.Fatalf("submit = %d %s, want 200 success", got.status, got.body)
	}
	if n := submits.Load(); n != 1 {
		t.Errorf("postcore submits = %d, want 1", n)
	}
}

func TestPreviewTextIsBoundedAtARuneBoundary(t *testing.T) {
	t.Parallel()
	root := writeFixture(t, fixtureFiles())
	long := "x" + strings.Repeat("é", 262144)
	preview := renderingPreview(func(int) (string, string) { return long, "hash" })
	ts, server := postServer(t, &Config{Layer: testLayer(root, nil)}, preview,
		PostSubmitRunner(func(_ context.Context, req *postcore.Request) (*postcore.Response, *core.RefusalError) {
			return submittedResponse(req), nil
		}))
	rootID := rootIDOf(t, ts, bearer())
	snap := awaitJobTerminal(t, ts, createPostPreviewJobOn(t, ts, server, rootID, "1234"))
	result := asMap(t, snap["result"])
	entry := asMap(t, asList(t, result["review_comments"])[0])
	text := asString(t, entry["text"])
	if len(text) != 262143 {
		t.Errorf("published %d bytes, want 262143 (the 256 KiB bound, backed up to the rune start)", len(text))
	}
	if !utf8.ValidString(text) {
		t.Error("the truncated text is not valid UTF-8")
	}
	if got := asNumber(t, entry["bytes"]); got != len(long) {
		t.Errorf("entry bytes = %d, want the full %d", got, len(long))
	}
}

func TestNewClonesTheCallerEnv(t *testing.T) {
	t.Parallel()
	env := map[string]string{"GH_TOKEN": "before"}
	server, err := New(&Config{Port: testPort, Token: testToken, Now: fixedNow, Layer: testLayer(t.TempDir(), nil), Env: env})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	env["GH_TOKEN"] = "after"
	if got := server.cfg.Env["GH_TOKEN"]; got != "before" {
		t.Errorf("server env GH_TOKEN = %q, want the value at New (%q)", got, "before")
	}
}
