package serve

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	postcore "github.com/stainless-code/verdict/internal/core/post"
	verifycore "github.com/stainless-code/verdict/internal/core/verify"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/storelock"
)

const (
	jobKindVerify      = "verify"
	jobKindPostPreview = "post-preview"

	jobStatusQueued    = "queued"
	jobStatusRunning   = "running"
	jobStatusSucceeded = "succeeded"
	jobStatusFailed    = "failed"
	jobStatusCancelled = "cancelled" //nolint:misspell // ADR-0004 spells the cancelled state "cancelled".

	maxConcurrentJobs     = 4
	maxRetainedJobs       = 64
	jobIDFallbackLen      = 16
	reasonNotFound        = "not-found"
	codeBundleUnreadable  = "bundle-unreadable"
	codePreviewUnpinnable = "preview-unpinnable"
	codeNonceFailed       = "nonce-failed"
	jobPathVerify         = "/v1/jobs/verify"
	jobPathPostPreview    = "/v1/jobs/post-preview"
)

// VerifyRunner executes one sandboxed verify. The production
// implementation runs verifycore.Run with Sandbox hardcoded true; tests
// inject a scripted in-memory executor.
type VerifyRunner func(ctx context.Context, req *verifycore.Request) (*verifycore.Response, *core.RefusalError)

// PostPreviewRunner executes one post preview. The production
// implementation runs postcore.Run with DryRun hardcoded true so no host
// write can ever ship; tests inject a scripted in-memory executor.
type PostPreviewRunner func(ctx context.Context, req *postcore.Request) (*postcore.Response, *core.RefusalError)

type job struct {
	result    *jq.Obj
	done      chan struct{}
	cancel    context.CancelFunc
	err       *jobError
	bundleDir string
	status    string
	createdAt string
	updatedAt string
	rootPath  string
	id        string
	bundle    string
	rootID    string
	kind      string
	warnings  []string
}

type jobError struct {
	code    string
	message string
}

type jobManager struct {
	server        *Server
	jobs          map[string]*job
	sem           chan struct{}
	order         []string
	wg            sync.WaitGroup
	lockWait      time.Duration
	maxConcurrent int
	maxRetained   int
	stopOne       sync.Once
	mu            sync.Mutex
	stopped       bool
}

func newJobManager(server *Server) *jobManager {
	lockWait := server.cfg.LockWait
	if lockWait <= 0 {
		lockWait = storelock.DefaultWait
	}
	return &jobManager{
		server:        server,
		jobs:          map[string]*job{},
		sem:           make(chan struct{}, maxConcurrentJobs),
		lockWait:      lockWait,
		maxConcurrent: maxConcurrentJobs,
		maxRetained:   maxRetainedJobs,
	}
}

func newJobID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err == nil {
		return hex.EncodeToString(b[:])
	}
	return newToken()[:jobIDFallbackLen]
}

func (m *jobManager) create(
	parent context.Context, kind, rootID, bundle, rootPath, bundleDir string,
) (*job, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopped {
		return nil, false
	}
	if len(m.jobs) >= m.maxRetained {
		if !m.evictLocked() {
			return nil, false
		}
	}
	now := m.server.at()
	ctx, cancel := context.WithCancel(parent)
	current := &job{
		id:        newJobID(),
		kind:      kind,
		rootID:    rootID,
		bundle:    bundle,
		status:    jobStatusQueued,
		createdAt: now,
		updatedAt: now,
		rootPath:  rootPath,
		bundleDir: bundleDir,
		cancel:    cancel,
		done:      make(chan struct{}),
	}
	m.jobs[current.id] = current
	m.order = append(m.order, current.id)
	snapshot := m.snapshotLocked(current)
	m.server.events.publishJobs(snapshot)
	m.wg.Add(1)
	go m.run(ctx, current)
	return current, true
}

func (m *jobManager) evictLocked() bool {
	for i, id := range m.order {
		candidate := m.jobs[id]
		if candidate != nil && isTerminal(candidate.status) {
			delete(m.jobs, id)
			m.order = append(m.order[:i], m.order[i+1:]...)
			return true
		}
	}
	return false
}

func isTerminal(status string) bool {
	return status == jobStatusSucceeded || status == jobStatusFailed || status == jobStatusCancelled
}

func (m *jobManager) get(id string) (*job, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	current, ok := m.jobs[id]
	return current, ok
}

func (m *jobManager) cancel(id string) (*job, bool) {
	m.mu.Lock()
	current, ok := m.jobs[id]
	if !ok {
		m.mu.Unlock()
		return nil, false
	}
	terminal := isTerminal(current.status)
	cancel := current.cancel
	m.mu.Unlock()
	if !terminal {
		cancel()
	}
	m.mu.Lock()
	latest := m.jobs[id]
	m.mu.Unlock()
	if latest == nil {
		return current, true
	}
	return latest, true
}

func (m *jobManager) snapshotLocked(current *job) *jq.Obj {
	snap := jq.NewObj(
		"id", current.id,
		"kind", current.kind,
		"root", current.rootID,
		"bundle", current.bundle,
	)
	snap.Set("status", current.status)
	snap.Set("created_at", current.createdAt)
	snap.Set("updated_at", current.updatedAt)
	if current.result != nil {
		snap.Set("result", current.result)
	}
	if current.err != nil {
		snap.Set("error", jq.NewObj("code", current.err.code, "message", current.err.message))
	}
	if len(current.warnings) > 0 {
		wire := make([]any, 0, len(current.warnings))
		for _, warning := range current.warnings {
			wire = append(wire, warning)
		}
		snap.Set("warnings", wire)
	}
	return snap
}

func (m *jobManager) snapshot(current *job) *jq.Obj {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snapshotLocked(current)
}

func (m *jobManager) setStatus(
	current *job, status string, result *jq.Obj, failure *jobError, warnings []string,
) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.jobs[current.id]; !ok {
		return
	}
	if isTerminal(current.status) && !isTerminal(status) {
		return
	}
	current.status = status
	current.updatedAt = m.server.at()
	if result != nil {
		current.result = result
	}
	if failure != nil {
		current.err = failure
	}
	if warnings != nil {
		current.warnings = warnings
	}
	snapshot := m.snapshotLocked(current)
	m.server.events.publishJobs(snapshot)
}

func (m *jobManager) stop() {
	m.stopOne.Do(func() {
		m.mu.Lock()
		m.stopped = true
		for _, current := range m.jobs {
			if !isTerminal(current.status) {
				current.cancel()
			}
		}
		m.mu.Unlock()
		m.wg.Wait()
	})
}

func (m *jobManager) run(ctx context.Context, current *job) {
	defer m.wg.Done()
	defer close(current.done)
	if !m.acquireSlot(ctx, current) {
		return
	}
	defer func() { <-m.sem }()
	if ctx.Err() != nil {
		m.setStatus(current, jobStatusCancelled, nil, nil, nil)
		return
	}
	m.setStatus(current, jobStatusRunning, nil, nil, nil)
	unlock, failure := m.takeBundleLock(ctx, current)
	if failure != nil {
		if ctx.Err() != nil {
			m.setStatus(current, jobStatusCancelled, nil, nil, nil)
			return
		}
		m.setStatus(current, jobStatusFailed, nil, failure, nil)
		return
	}
	defer unlock()
	m.execute(ctx, current)
}

func (m *jobManager) acquireSlot(ctx context.Context, current *job) bool {
	select {
	case m.sem <- struct{}{}:
		return true
	case <-ctx.Done():
		m.setStatus(current, jobStatusCancelled, nil, nil, nil)
		return false
	}
}

func (m *jobManager) takeBundleLock(ctx context.Context, current *job) (func(), *jobError) {
	store := current.bundleDir + "/findings.json"
	unlock, err := storelock.AcquireContext(ctx, store, m.lockWait)
	if err == nil {
		return unlock, nil
	}
	if ctx.Err() != nil {
		return nil, &jobError{code: "canceled", message: "canceled before the job started"}
	}
	if errors.Is(err, storelock.ErrBusy) {
		return nil, &jobError{
			code:    "store-busy",
			message: "another write holds the store lock on " + store + " (retry in a moment)",
		}
	}
	return nil, &jobError{code: "internal", message: fmt.Sprintf("could not take the store lock on %s: %v", store, err)}
}

func (m *jobManager) execute(ctx context.Context, current *job) {
	if current.kind == jobKindVerify {
		m.runVerify(ctx, current)
		return
	}
	m.runPostPreview(ctx, current)
}

func (m *jobManager) runVerify(ctx context.Context, current *job) {
	runner := m.runnerVerify()
	read := core.ReadRequest{
		Runtime:  m.server.runtime(),
		Repo:     readcommon.BundleProject(current.bundleDir),
		Pr:       current.bundle,
		RepoRoot: current.rootPath,
	}
	resp, ref := runner(ctx, verifycore.SandboxedRequest(&read, os.Environ()))
	if ref == nil {
		result := resp.Data.Wire()
		m.server.layer.Invalidate()
		m.setStatus(current, jobStatusSucceeded, result, nil, resp.Warnings)
		return
	}
	m.server.layer.Invalidate()
	if ctx.Err() != nil {
		m.setStatus(current, jobStatusCancelled, nil, nil, nil)
		return
	}
	m.setStatus(current, jobStatusFailed, nil,
		&jobError{code: ref.Code, message: ref.Message}, ref.Warnings)
}

func (m *jobManager) runPostPreview(ctx context.Context, current *job) {
	runner := m.runnerPostPreview()
	fingerprint, failure := m.previewFingerprint(current)
	if failure != nil {
		m.setStatus(current, jobStatusFailed, nil, failure, nil)
		return
	}
	repo := bundleRepo(current.bundleDir)
	resp, ref := runner(ctx, m.server.previewRequest(current.bundleDir, current.bundle, current.rootPath, repo))
	if ctx.Err() != nil {
		m.setStatus(current, jobStatusCancelled, nil, nil, nil)
		return
	}
	if ref != nil {
		m.setStatus(current, jobStatusFailed, nil,
			&jobError{code: ref.Code, message: ref.Message}, ref.Warnings)
		return
	}
	result := resp.Data.Wire()
	if m.server.previews != nil {
		if failure := m.pinPreview(current, fingerprint, repo, resp, result); failure != nil {
			m.setStatus(current, jobStatusFailed, nil, failure, nil)
			return
		}
	}
	m.setStatus(current, jobStatusSucceeded, result, nil, resp.Warnings)
}

func (m *jobManager) pinPreview(
	current *job, fingerprint, repo string, resp *postcore.Response, result *jq.Obj,
) *jobError {
	result.Set("target_repo", repo)
	if setReviewComments(result, resp.Data.RenderedComments, repo, current.bundle) {
		return nil
	}
	return m.bindPreview(current, fingerprint, repo, resp.Data.RenderedHash, result)
}

func (s *Server) previewRequest(bundleDir, bundle, rootPath, repo string) *postcore.Request {
	return &postcore.Request{
		ReadRequest: s.postReadRequest(bundle, rootPath, repo),
		Flags:       postcore.Flags{Approve: approveFalse, ReviewFile: bundleDir + "/review.json", DryRun: true},
		Effective:   s.cfg.Effective,
	}
}

const maxReviewPreviewBytes = 256 << 10

func setReviewComments(result *jq.Obj, comments []core.RenderedComment, repo, bundle string) bool {
	shown := make([]any, 0, len(comments))
	omitted := make([]any, 0)
	budget := maxReviewPreviewBytes
	bytesCut := 0
	for _, c := range comments {
		if budget <= 0 {
			omitted = append(omitted, c.Label)
			bytesCut += len(c.Text)
			continue
		}
		text := cutAtRune(c.Text, budget)
		budget -= len(text)
		bytesCut += len(c.Text) - len(text)
		shown = append(shown, jq.NewObj("label", c.Label, "text", text, "shown_bytes", len(text), "bytes", len(c.Text)))
	}
	result.Set("review_comments", shown)
	result.Set("review_comment_count", len(comments))
	result.Set("review_omitted", omitted)
	if bytesCut == 0 && len(omitted) == 0 {
		return false
	}
	target := repo
	if target == "" {
		target = "<repo>"
	}
	result.Set("review_truncated", jq.NewObj(
		"bytes_cut", bytesCut,
		"comments_omitted", len(omitted),
		"message", fmt.Sprintf("The preview did not show the whole review (%d bytes cut, %d comments omitted), "+
			"so it cannot be confirmed here. Inspect the full payload with `verdict post %s %s --dry-run` "+
			"and post it from the CLI.", bytesCut, len(omitted), target, bundle),
	))
	return true
}

func cutAtRune(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut]
}

func (m *jobManager) previewFingerprint(current *job) (string, *jobError) {
	if m.server.previews == nil {
		return "", nil
	}
	fingerprint, err := bundleFingerprint(current.bundleDir)
	if err != nil {
		return "", &jobError{
			code:    codeBundleUnreadable,
			message: "could not fingerprint the bundle for a preview: " + err.Error(),
		}
	}
	return fingerprint, nil
}

func (m *jobManager) bindPreview(current *job, fingerprint, repo, rendered string, result *jq.Obj) *jobError {
	digest := previewDigest(current.rootID, current.bundle, fingerprint, []byte(result.MarshalCompact()))
	nonce, err := m.server.previews.mint(current.rootID, current.bundle, digest, fingerprint, rendered, repo)
	if errors.Is(err, errUnpinnable) {
		return &jobError{code: codePreviewUnpinnable, message: err.Error()}
	}
	if err != nil {
		return &jobError{code: codeNonceFailed, message: err.Error()}
	}
	result.Set("preview_digest", digest)
	result.Set("preview_nonce", nonce)
	return nil
}

func (m *jobManager) runnerVerify() VerifyRunner {
	if m.server.verifyRunner != nil {
		return m.server.verifyRunner
	}
	return prodVerifyRunner
}

func (m *jobManager) runnerPostPreview() PostPreviewRunner {
	if m.server.postPreviewRunner != nil {
		return m.server.postPreviewRunner
	}
	return prodPostPreviewRunner
}

func prodVerifyRunner(
	ctx context.Context, req *verifycore.Request,
) (*verifycore.Response, *core.RefusalError) {
	req.Sandbox = true
	if req.TimeoutRaw == "" {
		req.TimeoutRaw = verifycore.InteractiveTimeout
	}
	if req.Environ == nil {
		req.Environ = os.Environ()
	}
	if req.Runtime == nil {
		req.Runtime = &core.Runtime{}
	}
	if req.Env == nil {
		req.Env = map[string]string{}
	}
	if req.Commander == nil {
		req.Commander = coreexec.Watchdog{}
	}
	return verifycore.Run(ctx, req)
}

func prodPostPreviewRunner(
	ctx context.Context, req *postcore.Request,
) (*postcore.Response, *core.RefusalError) {
	req.Flags.DryRun = true
	if req.Flags.Approve == "" {
		req.Flags.Approve = "false"
	}
	if req.Runtime == nil {
		req.Runtime = &core.Runtime{}
	}
	if req.Env == nil {
		req.Env = map[string]string{}
	}
	if req.Commander == nil {
		req.Commander = coreexec.Runner{OutputCap: coreexec.FetchOutputCap, MissingTool: true}
	}
	return postcore.Run(ctx, req)
}

type verifyJobBody struct {
	Root   string `json:"root"`
	Bundle string `json:"bundle"`
}

type postPreviewBody struct {
	Root   string `json:"root"`
	Bundle string `json:"bundle"`
}

func (s *Server) handleVerifyJob(w http.ResponseWriter, r *http.Request) {
	var body verifyJobBody
	if !decodeJSON(w, r, s, &body) {
		return
	}
	rootPath, bundleDir, ok := s.resolveWrite(w, body.Root, body.Bundle)
	if !ok {
		return
	}
	s.queueJob(context.WithoutCancel(r.Context()), w, jobKindVerify, body.Root, body.Bundle, rootPath, bundleDir)
}

func (s *Server) handlePostPreviewJob(w http.ResponseWriter, r *http.Request) {
	var body postPreviewBody
	if !decodeJSON(w, r, s, &body) {
		return
	}
	rootPath, bundleDir, ok := s.resolveWrite(w, body.Root, body.Bundle)
	if !ok {
		return
	}
	s.queueJob(context.WithoutCancel(r.Context()), w, jobKindPostPreview, body.Root, body.Bundle, rootPath, bundleDir)
}

func (s *Server) handleCancelJob(w http.ResponseWriter, r *http.Request) {
	current, ok := s.jobs.cancel(r.PathValue("id"))
	if !ok {
		s.problem(w, http.StatusNotFound, reasonNotFound, "no such job")
		return
	}
	s.writeJob(w, current, http.StatusOK)
}

func (s *Server) handleGetJob(w http.ResponseWriter, r *http.Request) {
	current, ok := s.jobs.get(r.PathValue("id"))
	if !ok {
		s.problem(w, http.StatusNotFound, reasonNotFound, "no such job")
		return
	}
	s.writeJob(w, current, http.StatusOK)
}

func (s *Server) queueJob(
	parent context.Context, w http.ResponseWriter, kind, rootID, bundle, rootPath, bundleDir string,
) {
	current, ok := s.jobs.create(parent, kind, rootID, bundle, rootPath, bundleDir)
	if !ok {
		s.problem(w, http.StatusServiceUnavailable, "job-capacity", "job history is full of active jobs; retry later")
		return
	}
	s.writeJob(w, current, http.StatusAccepted)
}

func (s *Server) writeJob(w http.ResponseWriter, current *job, status int) {
	snapshot := s.jobs.snapshot(current)
	s.writeEnvelopeStatus(w, status, core.RenderEnvelope(verbServe, "", "", s.at(), "", nil, snapshot, nil))
}

func (s *Server) writeEnvelopeStatus(w http.ResponseWriter, status int, env *jq.Obj) {
	w.Header().Set("Content-Type", contentTypeJSON)
	w.WriteHeader(status)
	fmt.Fprint(w, jq.PrettyOrdered(env))
}
