package drain

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stainless-code/verdict/internal/cli"
	"github.com/stainless-code/verdict/internal/core"
	draincore "github.com/stainless-code/verdict/internal/core/drain"
	threadscore "github.com/stainless-code/verdict/internal/core/threads"
	"github.com/stainless-code/verdict/internal/storelock"
	"github.com/stainless-code/verdict/internal/testenv"
)

type drainHostStub struct {
	postedCount  map[string]int
	forbidWrites func([]string)
	// onPost runs before each reply post is answered.
	onPost     func()
	pageJSON   string
	self       string
	failRootID string
	calls      []string
	mu         sync.Mutex
}

func (s *drainHostStub) Run(_ context.Context, cmd *core.Command) (core.Result, error) {
	joined := strings.Join(cmd.Argv, " ")
	s.recordCall(joined)
	if isPostReply(cmd.Argv) || strings.Contains(joined, "resolveReviewThread") {
		if s.forbidWrites != nil {
			s.forbidWrites(cmd.Argv)
		}
	}
	if isPostReply(cmd.Argv) {
		if s.onPost != nil {
			s.onPost()
		}
		return s.handlePostReply(cmd.Argv[4], joined)
	}
	return s.handleReadOrResolve(cmd.Argv, joined)
}

func (s *drainHostStub) recordCall(joined string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, joined)
	if s.postedCount == nil {
		s.postedCount = map[string]int{}
	}
}

func (s *drainHostStub) handlePostReply(endpoint, joined string) (core.Result, error) {
	if s.failRootID != "" && strings.Contains(endpoint, "/comments/"+s.failRootID+"/replies") {
		return core.Result{ExitCode: 1, Stderr: "host rejected reply"}, nil
	}
	for rootID, info := range map[string]struct{ thread, out string }{
		"/comments/101/replies": {"PRRT_1", `{"id":501}`},
		"/comments/201/replies": {"PRRT_2", `{"id":502}`},
	} {
		if strings.Contains(endpoint, rootID) {
			s.mu.Lock()
			s.postedCount[info.thread]++
			s.mu.Unlock()
			return core.Result{Stdout: info.out}, nil
		}
	}
	return core.Result{ExitCode: 1, Stderr: "unexpected command: " + joined}, nil
}

func (s *drainHostStub) handleReadOrResolve(argv []string, joined string) (core.Result, error) {
	if len(argv) >= 4 && argv[0] == "gh" && argv[1] == "api" && argv[2] == "user" {
		return core.Result{Stdout: s.self + "\n"}, nil
	}
	if len(argv) >= 3 && argv[0] == "gh" && argv[1] == "api" && argv[2] == "graphql" {
		if strings.Contains(joined, "resolveReviewThread") {
			return core.Result{Stdout: `{"data":{"resolveReviewThread":{"thread":{"id":"PRRT_2","isResolved":true}}}}`}, nil
		}
		return core.Result{Stdout: s.pageJSON}, nil
	}
	return core.Result{ExitCode: 1, Stderr: "unexpected command: " + joined}, nil
}

func isPostReply(argv []string) bool {
	return len(argv) >= 5 && argv[0] == "gh" && argv[1] == "api" && argv[2] == "--method" && argv[3] == "POST"
}

func (s *drainHostStub) postCount(threadID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.postedCount[threadID]
}

func (s *drainHostStub) callLog() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{}, s.calls...)
}

func setupDrainBundle(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, ".verdict", "state", "7")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	prJSON := `{"state":"OPEN","headRefOid":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","baseRefOid":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","author":{"login":"teammate"}}`
	if err := os.WriteFile(filepath.Join(dir, "PR.json"), []byte(prJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "full.diff"), []byte("diff sentinel\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	testenv.Checkout(t, root)
	return root, dir
}

func runDrainTest(t *testing.T, root string, cmdr core.Commander, args []string) (outStr, diagStr string, code int) {
	t.Helper()
	var out, diag bytes.Buffer
	r := &cli.Runner{
		Out: &out, Diag: &diag, Human: &diag,
		Now: func() time.Time { return time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC) },
		Cmd: "drain", JSONMode: true, Effective: cli.Defaults(),
	}
	req := Request{
		// The fixture checkout sits in the host temp directory; a temp
		// directory beside it keeps a draft's review snapshot apart from it.
		Runtime:  &core.Runtime{Env: siblingTmp(t, root), Commander: cmdr},
		Repo:     "acme/app",
		Pr:       "7",
		RepoRoot: root,
	}
	code = Run(context.Background(), r, args, req)
	return out.String(), diag.String(), code
}

func twoPendingPageJSON() string {
	return `{"data":{"repository":{"pullRequest":{"reviewThreads":{"pageInfo":{"hasNextPage":false,"endCursor":null},"nodes":[
		{"id":"PRRT_1","isResolved":false,"isOutdated":false,"path":"a.go","line":10,"startLine":null,"diffSide":"RIGHT","comments":{"totalCount":2,"nodes":[
			{"id":"101","databaseId":101,"author":{"__typename":"Bot","login":"verdict-bot"},"body":"finding\n\n<!-- verdict-finding sig=6c3ee749e3d1f97870c9e8b5c1171fae2cb9ff4e -->","createdAt":"2026-11-01T00:00:00Z","url":"https://example.invalid/101"},
			{"id":"102","databaseId":102,"author":{"__typename":"User","login":"alice"},"body":"why?","createdAt":"2026-11-02T00:00:00Z","url":"https://example.invalid/102"}
		]}},
		{"id":"PRRT_2","isResolved":false,"isOutdated":false,"path":"b.go","line":20,"startLine":null,"diffSide":"RIGHT","comments":{"totalCount":2,"nodes":[
			{"id":"201","databaseId":201,"author":{"__typename":"Bot","login":"verdict-bot"},"body":"finding\n\n<!-- verdict-finding sig=6c3ee749e3d1f97870c9e8b5c1171fae2cb9ff4e -->","createdAt":"2026-11-01T00:00:00Z","url":"https://example.invalid/201"},
			{"id":"202","databaseId":202,"author":{"__typename":"User","login":"bob"},"body":"is this wrong?","createdAt":"2026-11-02T00:00:00Z","url":"https://example.invalid/202"}
		]}}
	]}}}}}`
}

func writePlanAndDrafts(t *testing.T, dir, provider string, replies []draincore.Reply, overrideDigest string) string {
	t.Helper()
	pending := []draincore.Pending{
		{
			ThreadID: "PRRT_1", RootCommentID: "101", WaitingCommentID: "102",
			WaitingAuthor: "alice", WaitingAt: "2026-11-02T00:00:00Z", Path: "a.go",
		},
		{
			ThreadID: "PRRT_2", RootCommentID: "201", WaitingCommentID: "202",
			WaitingAuthor: "bob", WaitingAt: "2026-11-02T00:00:00Z", Path: "b.go",
		},
	}
	digest := draincore.Digest(pending)
	plan := &draincore.File{
		SchemaVersion: draincore.SchemaVersion,
		Provider:      provider,
		PR:            7,
		HeadSHA:       "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		PlannedAt:     "2026-11-17T11:00:00Z",
		Self:          "verdict-bot",
		PlanDigest:    digest,
		Pending:       pending,
		Skipped:       []draincore.Skip{},
		Posted:        []draincore.Posted{},
		Failed:        []draincore.Failed{},
	}
	if err := draincore.WritePlan(filepath.Join(dir, draincore.KeyPlanJSON), plan); err != nil {
		t.Fatal(err)
	}
	if replies == nil {
		return digest
	}
	if overrideDigest != "" {
		digest = overrideDigest
	}
	raw, err := json.Marshal(draincore.RepliesFile{
		SchemaVersion: draincore.SchemaVersion,
		PlanDigest:    digest,
		Replies:       replies,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, draincore.KeyDraftsJSON), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return plan.PlanDigest
}

type localRefusalCase struct {
	name           string
	planProvider   string
	overrideDigest string
	wantCode       string
	args           []string
	replies        []draincore.Reply
	rawBadDrafts   bool
}

func TestPostLocalRefusalsMakeZeroHostCallsAndKeepThreadsUnchanged(t *testing.T) {
	t.Parallel()
	goodReplies := []draincore.Reply{
		{ThreadID: "PRRT_1", WaitingCommentID: "102", Disposition: draincore.DispositionAnswer, Body: "Answer one."},
	}
	secretReplies := []draincore.Reply{
		{ThreadID: "PRRT_1", WaitingCommentID: "102", Disposition: draincore.DispositionAnswer, Body: "key AKIAIOSFODNN7EXAMPLE"},
	}

	cases := []localRefusalCase{
		{name: "unsupported provider flag without plan", args: []string{"--provider", "gitcafe", "--post"}, wantCode: "provider-unimplemented"},
		{name: "missing plan", args: []string{"--post"}, wantCode: draincore.CodeDrainFailed},
		{name: "provider flag disagrees with plan", args: []string{"--provider", "gitlab", "--post"}, planProvider: "github", replies: goodReplies, wantCode: draincore.CodeDrainFailed},
		{name: "missing drafts file", args: []string{"--post"}, planProvider: "github", wantCode: draincore.CodeDraftsInvalid},
		{name: "invalid drafts file", args: []string{"--post"}, planProvider: "github", rawBadDrafts: true, wantCode: draincore.CodeDraftsInvalid},
		{name: "stale drafts file", args: []string{"--post"}, planProvider: "github", replies: goodReplies, overrideDigest: "old-digest", wantCode: draincore.CodeDraftsStale},
		{name: "unsupported plan provider", args: []string{"--post"}, planProvider: "gitcafe", replies: goodReplies, wantCode: "provider-unimplemented"},
		{name: "secret-shaped draft body", args: []string{"--post"}, planProvider: "github", replies: secretReplies, wantCode: "post-secret-shaped"},
	}

	for i := range cases {
		tc := &cases[i]
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			runLocalRefusalCase(t, tc)
		})
	}
}

func runLocalRefusalCase(t *testing.T, tc *localRefusalCase) {
	t.Helper()
	root, dir := setupDrainBundle(t)
	sentinel := []byte(`{"sentinel":true}` + "\n")
	threadsPath := filepath.Join(dir, threadscore.KeyThreadsJSON)
	if err := os.WriteFile(threadsPath, sentinel, 0o600); err != nil {
		t.Fatal(err)
	}
	prepareLocalRefusalFixture(t, dir, tc)
	cmdr := &drainHostStub{pageJSON: twoPendingPageJSON(), self: "verdict-bot"}
	out, diag, code := runDrainTest(t, root, cmdr, tc.args)
	if code != cli.ExitRefused {
		t.Fatalf("exit = %d, want %d (out=%s diag=%s)", code, cli.ExitRefused, out, diag)
	}
	if calls := cmdr.callLog(); len(calls) != 0 {
		t.Errorf("local refusal made %d host call(s): %v", len(calls), calls)
	}
	assertSentinelBytes(t, threadsPath, sentinel)
	assertRefusalCode(t, out, tc.wantCode)
}

func prepareLocalRefusalFixture(t *testing.T, dir string, tc *localRefusalCase) {
	t.Helper()
	if tc.planProvider == "" {
		return
	}
	digest := writePlanAndDrafts(t, dir, tc.planProvider, tc.replies, tc.overrideDigest)
	if !tc.rawBadDrafts {
		return
	}
	bad := `{"schema_version":"1","plan_digest":"` + digest + `","replies":[{"bad":true}]}`
	if err := os.WriteFile(filepath.Join(dir, draincore.KeyDraftsJSON), []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertSentinelBytes(t *testing.T, path string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("threads.json modified by local refusal: got %q, want %q", got, want)
	}
}

func assertRefusalCode(t *testing.T, out, wantCode string) {
	t.Helper()
	var env struct {
		Error *struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("decode envelope: %v\n%s", err, out)
	}
	if env.Error == nil || env.Error.Code != wantCode {
		t.Errorf("error.code = %+v, want %q", env.Error, wantCode)
	}
}

func TestPostCallOrderLocalChecksThenReadsThenWrites(t *testing.T) {
	t.Parallel()
	root, dir := setupDrainBundle(t)
	replies := []draincore.Reply{
		{ThreadID: "PRRT_1", WaitingCommentID: "102", Disposition: draincore.DispositionAnswer, Body: "Answer one."},
		{ThreadID: "PRRT_2", WaitingCommentID: "202", Disposition: draincore.DispositionWithdraw, Body: "Answer two."},
	}
	writePlanAndDrafts(t, dir, "github", replies, "")
	cmdr := &drainHostStub{pageJSON: twoPendingPageJSON(), self: "verdict-bot"}
	out, diag, code := runDrainTest(t, root, cmdr, []string{"--provider", "github", "--post"})
	if code != cli.ExitOK {
		t.Fatalf("exit = %d, out=%s diag=%s", code, out, diag)
	}
	assertHostCallOrder(t, cmdr.callLog())
}

func assertHostCallOrder(t *testing.T, calls []string) {
	t.Helper()
	if len(calls) != 5 {
		t.Fatalf("call count = %d, want 5: %v", len(calls), calls)
	}
	for i, c := range calls {
		t.Logf("host call %d: %s", i+1, c)
	}
	wants := []string{"api graphql", "api user --jq .login", "comments/101/replies", "comments/201/replies", "resolveReviewThread"}
	for i, want := range wants {
		if !strings.Contains(calls[i], want) {
			t.Errorf("call[%d] = %q, want substring %q", i, calls[i], want)
		}
	}
}

func TestPostIncompleteEmitsSingleJSONEnvelope(t *testing.T) {
	t.Parallel()
	root, dir := setupDrainBundle(t)
	replies := []draincore.Reply{
		{ThreadID: "PRRT_1", WaitingCommentID: "102", Disposition: draincore.DispositionAnswer, Body: "Answer one."},
		{ThreadID: "PRRT_2", WaitingCommentID: "202", Disposition: draincore.DispositionAnswer, Body: "Answer two."},
	}
	writePlanAndDrafts(t, dir, "github", replies, "")
	cmdr := &drainHostStub{pageJSON: twoPendingPageJSON(), self: "verdict-bot", failRootID: "201"}
	out, _, code := runDrainTest(t, root, cmdr, []string{"--post"})
	if code != cli.ExitRefused {
		t.Fatalf("exit = %d, want %d (out=%s)", code, cli.ExitRefused, out)
	}
	assertSingleIncompleteEnvelope(t, out)
}

func assertSingleIncompleteEnvelope(t *testing.T, out string) {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(out))
	var env struct {
		Data  *draincore.File `json:"data"`
		Error *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
		Verb string `json:"verb"`
		Next string `json:"next"`
	}
	if err := dec.Decode(&env); err != nil {
		t.Fatalf("decode first envelope: %v\n%s", err, out)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		t.Fatalf("stdout contained more than one JSON value (err=%v, extra=%v):\n%s", err, extra, out)
	}
	if env.Error == nil || env.Error.Code != "drain-incomplete" {
		t.Errorf("error = %+v, want %s", env.Error, "drain-incomplete")
	}
	if env.Data == nil || len(env.Data.Posted) != 1 || len(env.Data.Failed) != 1 || env.Data.PostedAt == nil {
		t.Errorf("data receipt = %+v, want 1 posted, 1 failed, non-nil posted_at", env.Data)
	}
	if !strings.Contains(env.Next, "--post") {
		t.Errorf("next = %q, want --post re-run", env.Next)
	}
}

// TestPostConcurrentRunsSerialize proves one post at a time owns a bundle: a
// run that arrives while another is mid-post is refused with zero host calls,
// and a run after it posts nothing twice. The first run is held inside its
// first reply until the second has returned, so the two overlap on every
// machine and the second's lock wait can only expire.
func TestPostConcurrentRunsSerialize(t *testing.T) {
	t.Parallel()
	root, dir := setupDrainBundle(t)
	replies := []draincore.Reply{
		{ThreadID: "PRRT_1", WaitingCommentID: "102", Disposition: draincore.DispositionAnswer, Body: "Answer one."},
		{ThreadID: "PRRT_2", WaitingCommentID: "202", Disposition: draincore.DispositionAnswer, Body: "Answer two."},
	}
	writePlanAndDrafts(t, dir, "github", replies, "")
	holder := &drainHostStub{pageJSON: twoPendingPageJSON(), self: "verdict-bot"}
	release := holdFirstPost(t, root, holder, cli.ExitOK)
	late := &drainHostStub{pageJSON: twoPendingPageJSON(), self: "verdict-bot"}
	out, diag, code := runDrainTest(t, root, late, []string{"--post"})
	if code == cli.ExitOK || !strings.Contains(out, storelock.ErrBusy.Error()) {
		t.Errorf("overlapping run exit = %d, want a busy-lock refusal (out=%s diag=%s)", code, out, diag)
	}
	if calls := late.callLog(); len(calls) != 0 {
		t.Errorf("overlapping run made host calls under another run's lock: %v", calls)
	}
	release()
	if out, diag, code := runDrainTest(t, root, holder, []string{"--post"}); code != cli.ExitOK {
		t.Fatalf("later run exit = %d, out=%s, diag=%s", code, out, diag)
	}
	if holder.postCount("PRRT_1") != 1 || holder.postCount("PRRT_2") != 1 {
		t.Errorf("post counts = (1:%d, 2:%d), want (1, 1)", holder.postCount("PRRT_1"), holder.postCount("PRRT_2"))
	}
	assertConcurrentLedgerAndPlan(t, dir)
}

// TestPostConcurrentRunWaitsForTheLockThenPosts proves a run that arrives
// while another is mid-post waits for the lock, then reads what that run left:
// it posts the one reply the host refused the first run, and nothing twice. The
// bubble puts the lock wait on a fake clock, and [freezeClock] holds that clock
// still while the first run does its real file work, so no machine speed can
// spend the waiter's lock budget before the lock is free.
func TestPostConcurrentRunWaitsForTheLockThenPosts(t *testing.T) {
	t.Parallel()
	root, dir := setupDrainBundle(t)
	replies := []draincore.Reply{
		{ThreadID: "PRRT_1", WaitingCommentID: "102", Disposition: draincore.DispositionAnswer, Body: "Answer one."},
		{ThreadID: "PRRT_2", WaitingCommentID: "202", Disposition: draincore.DispositionAnswer, Body: "Answer two."},
	}
	writePlanAndDrafts(t, dir, "github", replies, "")
	synctest.Test(t, func(t *testing.T) {
		holder := &drainHostStub{pageJSON: twoPendingPageJSON(), self: "verdict-bot", failRootID: "201"}
		release := holdFirstPost(t, root, holder, cli.ExitRefused)
		waiter := &drainHostStub{pageJSON: twoPendingPageJSON(), self: "verdict-bot"}
		finish := startWaitingPost(t, root, waiter)
		thaw := freezeClock(t)
		release()
		thaw()
		finish()
		assertPostCounts(t, "first run", holder, 1, 0)
		assertPostCounts(t, "waiting run", waiter, 0, 1)
		assertConcurrentLedgerAndPlan(t, dir)
	})
}

// freezeClock stops the bubble's fake clock until thaw. The clock moves only
// when every goroutine of the bubble is durably blocked, and a goroutine parked
// in a read on a pipe is not: this one stays parked until thaw closes the pipe,
// so the waiting run's lock budget cannot pass while the run holding the lock
// does real file work. Call it inside the bubble; a failed test thaws too, as a
// bubble does not end while a goroutine in it is parked.
func freezeClock(t *testing.T) (thaw func()) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	parked := make(chan struct{})
	go func() {
		defer close(parked)
		var b [1]byte
		if _, err := r.Read(b[:]); !errors.Is(err, io.EOF) {
			t.Errorf("freezeClock read = %v, want EOF when thawed", err)
		}
	}()
	thaw = sync.OnceFunc(func() {
		_ = w.Close()
		<-parked
		_ = r.Close()
	})
	t.Cleanup(thaw)
	return thaw
}

// startWaitingPost starts a post run inside a synctest bubble, against a bundle
// another run holds, and returns once it is asleep between lock tries, with no
// host call made. finish waits for it and fails the test unless it succeeded.
func startWaitingPost(t *testing.T, root string, cmdr *drainHostStub) (finish func()) {
	t.Helper()
	var out, diag string
	var code int
	done := make(chan struct{})
	go func() {
		defer close(done)
		out, diag, code = runDrainTest(t, root, cmdr, []string{"--post"})
	}()
	// The clock stops when the bubble's test function exits, so a failed
	// assertion must not leave this run asleep.
	t.Cleanup(func() { <-done })
	// Returns once every other run is blocked or has returned.
	synctest.Wait()
	select {
	case <-done:
		t.Fatalf("second run ended instead of waiting for the lock: exit = %d, out=%s, diag=%s", code, out, diag)
	default:
	}
	if calls := cmdr.callLog(); len(calls) != 0 {
		t.Errorf("waiting run made host calls under another run's lock: %v", calls)
	}
	return func() {
		t.Helper()
		<-done
		if code != cli.ExitOK {
			t.Fatalf("waiting run exit = %d, out=%s, diag=%s", code, out, diag)
		}
	}
}

func assertPostCounts(t *testing.T, run string, cmdr *drainHostStub, first, second int) {
	t.Helper()
	if got1, got2 := cmdr.postCount("PRRT_1"), cmdr.postCount("PRRT_2"); got1 != first || got2 != second {
		t.Errorf("%s post counts = (1:%d, 2:%d), want (%d, %d)", run, got1, got2, first, second)
	}
}

// holdFirstPost starts a post run and returns once it is blocked inside its
// first reply, holding the bundle's lock. release lets it finish and fails the
// test unless it exits wantCode.
func holdFirstPost(t *testing.T, root string, cmdr *drainHostStub, wantCode int) (release func()) {
	t.Helper()
	posting, resume := make(chan struct{}), make(chan struct{})
	var once sync.Once
	cmdr.onPost = func() {
		once.Do(func() {
			close(posting)
			<-resume
		})
	}
	let := sync.OnceFunc(func() { close(resume) })
	var out, diag string
	var code int
	done := make(chan struct{})
	go func() {
		defer close(done)
		out, diag, code = runDrainTest(t, root, cmdr, []string{"--post"})
	}()
	// A failed assertion must not leave the held run blocked past the test.
	t.Cleanup(func() {
		let()
		<-done
	})
	select {
	case <-posting:
	case <-done:
		t.Fatalf("first run ended before posting: exit = %d, out=%s, diag=%s", code, out, diag)
	}
	return func() {
		t.Helper()
		let()
		<-done
		if code != wantCode {
			t.Fatalf("held run exit = %d, want %d (out=%s, diag=%s)", code, wantCode, out, diag)
		}
	}
}

func assertConcurrentLedgerAndPlan(t *testing.T, dir string) {
	t.Helper()
	entries, err := ReadLedger(filepath.Join(dir, draincore.KeyLedgerJSON))
	if err != nil || len(entries) != 2 {
		t.Errorf("ledger = %+v (len %d), err=%v; want 2 entries", entries, len(entries), err)
	}
	plan, err := draincore.ReadPlan(filepath.Join(dir, draincore.KeyPlanJSON))
	if err != nil || len(plan.Posted) != 2 {
		t.Errorf("plan.Posted = %+v, err=%v; want 2 posted entries matching ledger", plan, err)
	}
}

func TestPostTwiceMergesReceiptAcrossRuns(t *testing.T) {
	t.Parallel()
	root, dir := setupDrainBundle(t)
	replies := []draincore.Reply{
		{ThreadID: "PRRT_1", WaitingCommentID: "102", Disposition: draincore.DispositionAnswer, Body: "Answer one."},
		{ThreadID: "PRRT_2", WaitingCommentID: "202", Disposition: draincore.DispositionWithdraw, Body: "Answer two."},
	}
	writePlanAndDrafts(t, dir, "github", replies, "")
	cmdr := &drainHostStub{pageJSON: twoPendingPageJSON(), self: "verdict-bot", failRootID: "201"}
	if out, diag, code := runDrainTest(t, root, cmdr, []string{"--post"}); code != cli.ExitRefused {
		t.Fatalf("first run exit = %d, want %d (out=%s diag=%s)", code, cli.ExitRefused, out, diag)
	}
	cmdr.failRootID = ""
	if out, diag, code := runDrainTest(t, root, cmdr, []string{"--post"}); code != cli.ExitOK {
		t.Fatalf("second run exit = %d, want %d (out=%s diag=%s)", code, cli.ExitOK, out, diag)
	}
	assertMergedReceiptMatchesLedger(t, dir)
	assertFailedReceiptMergesAcrossRuns(t)
}

func assertMergedReceiptMatchesLedger(t *testing.T, dir string) {
	t.Helper()
	entries, err := ReadLedger(filepath.Join(dir, draincore.KeyLedgerJSON))
	if err != nil || len(entries) != 2 {
		t.Fatalf("ledger = %+v, err=%v; want 2 entries", entries, err)
	}
	plan, err := draincore.ReadPlan(filepath.Join(dir, draincore.KeyPlanJSON))
	if err != nil {
		t.Fatalf("ReadPlan: %v", err)
	}
	wantPosted := []draincore.Posted{
		{ThreadID: "PRRT_1", ReplyID: "501", Disposition: "answer", Resolved: false},
		{ThreadID: "PRRT_2", ReplyID: "502", Disposition: "withdraw", Resolved: true},
	}
	if len(plan.Posted) != len(wantPosted) || plan.Posted[0] != wantPosted[0] || plan.Posted[1] != wantPosted[1] {
		t.Errorf("plan.Posted = %+v, want %+v", plan.Posted, wantPosted)
	}
	if len(plan.Failed) != 0 {
		t.Errorf("plan.Failed = %+v, want empty after retry succeeds", plan.Failed)
	}
}

func assertFailedReceiptMergesAcrossRuns(t *testing.T) {
	t.Helper()
	root, dir := setupDrainBundle(t)
	firstDraft := []draincore.Reply{
		{ThreadID: "PRRT_1", WaitingCommentID: "102", Disposition: draincore.DispositionAnswer, Body: "Answer one."},
	}
	digest := writePlanAndDrafts(t, dir, "github", firstDraft, "")
	cmdr := &drainHostStub{pageJSON: twoPendingPageJSON(), self: "verdict-bot", failRootID: "101"}
	if _, _, code := runDrainTest(t, root, cmdr, []string{"--post"}); code != cli.ExitRefused {
		t.Fatalf("first failing run exit = %d, want %d", code, cli.ExitRefused)
	}
	secondDraft, err := json.Marshal(draincore.RepliesFile{
		SchemaVersion: draincore.SchemaVersion,
		PlanDigest:    digest,
		Replies: []draincore.Reply{
			{ThreadID: "PRRT_2", WaitingCommentID: "202", Disposition: draincore.DispositionAnswer, Body: "Answer two."},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, draincore.KeyDraftsJSON), secondDraft, 0o600); err != nil {
		t.Fatal(err)
	}
	cmdr.failRootID = "201"
	if _, _, code := runDrainTest(t, root, cmdr, []string{"--post"}); code != cli.ExitRefused {
		t.Fatalf("second failing run exit = %d, want %d", code, cli.ExitRefused)
	}
	plan, err := draincore.ReadPlan(filepath.Join(dir, draincore.KeyPlanJSON))
	if err != nil {
		t.Fatalf("ReadPlan: %v", err)
	}
	if len(plan.Failed) != 2 || plan.Failed[0].ThreadID != "PRRT_1" || plan.Failed[1].ThreadID != "PRRT_2" {
		t.Errorf("plan.Failed = %+v, want [PRRT_1 PRRT_2]", plan.Failed)
	}
}

// siblingTmp makes a temp directory beside root and returns the injected
// environment naming it: TMPDIR, and TMP and TEMP as Windows reads them.
func siblingTmp(t *testing.T, root string) map[string]string {
	t.Helper()
	dir := filepath.Join(filepath.Dir(root), "tmp")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return map[string]string{"TMPDIR": dir, "TMP": dir, "TEMP": dir}
}

// SimulatesProcesses marks a test double: it starts no host process,
// so no review launch through it is OS-sandboxed.
func (*drainHostStub) SimulatesProcesses() bool { return true }
