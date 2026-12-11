package serve

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"net/http"
	"path/filepath"
	"sync"
	"time"

	"github.com/stainless-code/verdict/internal/controls"
	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	postcore "github.com/stainless-code/verdict/internal/core/post"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/provenance"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/storelock"
)

const (
	postSubmitPath = "/v1/post/submit"

	previewTTL         = 10 * time.Minute
	maxPreviews        = 64
	previewNonceBytes  = 16
	approveFalse       = "false"
	reasonStalePreview = "stale-preview"

	postSubmitTimeout = 5 * time.Minute
	codePostTimeout   = "post-timeout"
	codeCanceled      = "canceled"
)

// PostSubmitRunner executes one real post. The production implementation
// runs postcore.Run with DryRun false; tests inject the same call wired to
// a stubbed host commander so receipt parity is proven offline.
type PostSubmitRunner func(ctx context.Context, req *postcore.Request) (*postcore.Response, *core.RefusalError)

type previewEntry struct {
	expiresAt   time.Time
	root        string
	bundle      string
	digest      string
	fingerprint string
	repo        string
	rendered    string
}

var errUnpinnable = errors.New("serve: the preview carries no content digest to pin the post to")

type previewStore struct {
	entries map[string]*previewEntry
	now     func() time.Time
	random  func([]byte) (int, error)
	ttl     time.Duration
	mu      sync.Mutex
}

func newPreviewStore(cfg *Config) *previewStore {
	if !cfg.rule().HostPost() {
		return nil
	}
	return &previewStore{entries: map[string]*previewEntry{}, now: cfg.Now, ttl: previewTTL}
}

func (st *previewStore) nonceReader() func([]byte) (int, error) {
	if st.random == nil {
		return rand.Read
	}
	return st.random
}

func (st *previewStore) mint(root, bundle, digest, fingerprint, rendered, repo string) (string, error) {
	if rendered == "" {
		return "", errUnpinnable //nolint:wrapcheck // local sentinel the job maps to its own code
	}
	nonce, err := mintPreviewNonce(st.nonceReader())
	if err != nil {
		return "", err
	}
	now := st.clock()
	ttl := st.ttl
	if ttl <= 0 {
		ttl = previewTTL
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	st.evictLocked(now)
	if len(st.entries) >= maxPreviews {
		st.dropOneLocked()
	}
	st.entries[nonce] = &previewEntry{
		root: root, bundle: bundle, digest: digest,
		fingerprint: fingerprint, rendered: rendered, repo: repo, expiresAt: now.Add(ttl),
	}
	return nonce, nil
}

func (st *previewStore) clock() time.Time {
	if st.now == nil {
		return time.Now()
	}
	return st.now()
}

func (st *previewStore) peek(nonce, root, bundle, digest string) (*previewEntry, bool) {
	return st.take(nonce, root, bundle, digest, false)
}

func (st *previewStore) consume(nonce, root, bundle, digest string) (*previewEntry, bool) {
	return st.take(nonce, root, bundle, digest, true)
}

func (st *previewStore) take(nonce, root, bundle, digest string, spend bool) (*previewEntry, bool) {
	now := st.clock()
	st.mu.Lock()
	defer st.mu.Unlock()
	entry, ok := st.entries[nonce]
	if !ok {
		return nil, false
	}
	valid := entry.expiresAt.After(now) &&
		entry.root == root && entry.bundle == bundle && entry.digest == digest
	if spend || !valid {
		delete(st.entries, nonce)
	}
	if !valid {
		return nil, false
	}
	return entry, true
}

func (st *previewStore) evictLocked(now time.Time) {
	for nonce, entry := range st.entries {
		if !entry.expiresAt.After(now) {
			delete(st.entries, nonce)
		}
	}
}

func (st *previewStore) dropOneLocked() {
	var victim string
	var soonest time.Time
	for nonce, entry := range st.entries {
		if victim == "" || entry.expiresAt.Before(soonest) {
			victim, soonest = nonce, entry.expiresAt
		}
	}
	delete(st.entries, victim)
}

func mintPreviewNonce(read func([]byte) (int, error)) (string, error) {
	var b [previewNonceBytes]byte
	if _, err := read(b[:]); err != nil {
		return "", jq.Sealed("serve: mint preview nonce", err)
	}
	return hex.EncodeToString(b[:]), nil
}

func hashField(dst hash.Hash, field []byte) {
	var size [8]byte
	binary.BigEndian.PutUint64(size[:], uint64(len(field)))
	dst.Write(size[:])
	dst.Write(field)
}

var fingerprintFiles = []string{
	"findings.json", "PR.json", "source.json", "review.json", "post.json",
	controls.FileName, "record.json", "identity.json", provenance.ReceiptFile,
}

func bundleFingerprint(bundleDir string) (string, error) {
	sum := sha256.New()
	for _, name := range append(append([]string{}, fingerprintFiles...), diffFile) {
		if err := hashBundleFile(sum, bundleDir, name); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

const diffFile = "full.diff"

func hashBundleFile(dst hash.Hash, bundleDir, name string) error {
	file, err := readcommon.OpenNoBlock(filepath.Join(bundleDir, name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return jq.Sealed("serve: open "+name, err)
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return jq.Sealed("serve: stat "+name, err)
	}
	if !info.Mode().IsRegular() {
		return jq.Sealed("serve: "+name, readcommon.ErrNotRegular)
	}
	content := sha256.New()
	if _, err := io.Copy(content, file); err != nil {
		return jq.Sealed("serve: read "+name, err)
	}
	hashField(dst, []byte(name))
	hashField(dst, content.Sum(nil))
	return nil
}

func previewDigest(root, bundle, fingerprint string, wire []byte) string {
	sum := sha256.New()
	hashField(sum, []byte(root))
	hashField(sum, []byte(bundle))
	hashField(sum, []byte(fingerprint))
	hashField(sum, wire)
	return hex.EncodeToString(sum.Sum(nil))
}

type postSubmitBody struct {
	Confirm       *bool  `json:"confirm"`
	Root          string `json:"root"`
	Bundle        string `json:"bundle"`
	PreviewDigest string `json:"preview_digest"`
	PreviewNonce  string `json:"preview_nonce"`
}

func (s *Server) handlePostSubmit(w http.ResponseWriter, r *http.Request) {
	if !s.rule.HostPost() {
		s.problem(w, http.StatusForbidden, "post-disabled",
			"host posting is disabled; restart with --allow-post to enable it")
		return
	}
	var body postSubmitBody
	if !decodeJSON(w, r, s, &body) || !s.validateSubmitBody(w, &body) {
		return
	}
	rootPath, bundleDir, ok := s.resolveWrite(w, body.Root, body.Bundle)
	if !ok {
		return
	}
	entry, ok := s.checkPreview(w, &body)
	if !ok {
		return
	}
	ctx, cancel := s.newSubmitContext(context.WithoutCancel(r.Context()))
	defer cancel()
	go func() {
		select {
		case <-s.stopping:
			cancel()
		case <-ctx.Done():
		}
	}()
	s.runConfirmedPost(ctx, w, &body, rootPath, bundleDir, entry)
}

func (s *Server) validateSubmitBody(w http.ResponseWriter, body *postSubmitBody) bool {
	if body.Confirm == nil || !*body.Confirm {
		s.problem(w, http.StatusBadRequest, "needs-confirm",
			"host posting requires confirm: true after the preview")
		return false
	}
	if body.PreviewDigest == "" || body.PreviewNonce == "" {
		s.problem(w, http.StatusBadRequest, reasonStalePreview,
			"host posting requires a fresh preview_digest and preview_nonce")
		return false
	}
	return true
}

func (s *Server) checkPreview(w http.ResponseWriter, body *postSubmitBody) (*previewEntry, bool) {
	if s.previews == nil {
		s.problem(w, http.StatusConflict, reasonStalePreview, "no preview is stored for this session")
		return nil, false
	}
	entry, ok := s.previews.peek(body.PreviewNonce, body.Root, body.Bundle, body.PreviewDigest)
	if !ok {
		s.problem(w, http.StatusConflict, reasonStalePreview,
			"preview is unknown, mismatched, expired, or already used; re-run the preview")
		return nil, false
	}
	return entry, true
}

func (s *Server) spendPreview(w http.ResponseWriter, body *postSubmitBody) bool {
	if _, ok := s.previews.consume(body.PreviewNonce, body.Root, body.Bundle, body.PreviewDigest); !ok {
		s.problem(w, http.StatusConflict, reasonStalePreview,
			"preview is unknown, mismatched, expired, or already used; re-run the preview")
		return false
	}
	return true
}

func (s *Server) runConfirmedPost(
	ctx context.Context, w http.ResponseWriter, body *postSubmitBody,
	rootPath, bundleDir string, entry *previewEntry,
) {
	storePath := bundleDir + "/findings.json"
	unlock, refusal := s.acquireBundleLock(ctx, storePath)
	if refusal != nil {
		if refusal.typed != nil {
			s.writeRefusal(w, verbServe, body.Bundle, refusal.typed)
			return
		}
		s.problem(w, refusal.status, refusal.reason, refusal.message)
		return
	}
	defer unlock()
	if !s.bundleUnchanged(w, body, bundleDir, entry) ||
		!s.sameTargetRepo(w, body, bundleDir, entry) ||
		!s.sameRenderedReview(ctx, w, body, rootPath, bundleDir, entry) ||
		!s.spendPreview(w, body) {
		return
	}
	resp, ref := s.invokePostSubmit(ctx, body, rootPath, bundleDir, entry)
	if ref != nil {
		s.writePostRefusal(w, body.Bundle, ref)
		return
	}
	s.layer.Invalidate()
	s.writeEnvelope(w, core.RenderEnvelope(verbServe, "", body.Bundle, resp.At, resp.Next,
		resp.Warnings, resp.Data.Wire(), nil))
}

func (s *Server) writePostRefusal(w http.ResponseWriter, bundle string, ref *core.RefusalError) {
	if ref.Code == postcore.CodePostContentChanged {
		s.problem(w, http.StatusConflict, postcore.CodePostContentChanged,
			"the review text changed while the post was being prepared; nothing was posted. "+
				"Re-run the preview before submitting")
		return
	}
	s.writeRefusal(w, verbServe, bundle, ref)
}

func (s *Server) bundleUnchanged(
	w http.ResponseWriter, body *postSubmitBody, bundleDir string, entry *previewEntry,
) bool {
	current, err := bundleFingerprint(bundleDir)
	if err != nil {
		s.writeRefusal(w, verbServe, body.Bundle, &core.RefusalError{
			Code:    codeBundleUnreadable,
			Message: core.Msgf("could not re-read the bundle before posting: %s", err.Error()),
		})
		return false
	}
	if current != entry.fingerprint {
		_, _ = s.previews.consume(body.PreviewNonce, body.Root, body.Bundle, body.PreviewDigest)
		s.problem(w, http.StatusConflict, reasonStalePreview,
			"the bundle changed since the preview; re-run the preview before submitting")
		return false
	}
	return true
}

func (s *Server) sameTargetRepo(
	w http.ResponseWriter, body *postSubmitBody, bundleDir string, entry *previewEntry,
) bool {
	if bundleRepo(bundleDir) == entry.repo {
		return true
	}
	_, _ = s.previews.consume(body.PreviewNonce, body.Root, body.Bundle, body.PreviewDigest)
	s.problem(w, http.StatusConflict, reasonStalePreview,
		"the target repository changed since the preview; re-run the preview before submitting")
	return false
}

func bundleRepo(bundleDir string) string {
	return readcommon.BundleProject(bundleDir)
}

func (s *Server) sameRenderedReview(
	ctx context.Context, w http.ResponseWriter, body *postSubmitBody,
	rootPath, bundleDir string, entry *previewEntry,
) bool {
	req := s.previewRequest(bundleDir, body.Bundle, rootPath, entry.repo)
	req.NoPersist = true
	resp, ref := s.jobs.runnerPostPreview()(ctx, req)
	if ref != nil {
		if typed := s.phaseRefusal(ctx, phaseReRender); typed != nil && contextOwned(ref) {
			typed.Warnings = ref.Warnings
			ref = typed
		}
		s.writeRefusal(w, verbServe, body.Bundle, ref)
		return false
	}
	if resp.Data.RenderedHash != entry.rendered {
		_, _ = s.previews.consume(body.PreviewNonce, body.Root, body.Bundle, body.PreviewDigest)
		s.problem(w, http.StatusConflict, reasonStalePreview,
			"the review text changed since the preview; re-run the preview before submitting")
		return false
	}
	return true
}

func (s *Server) newSubmitContext(parent context.Context) (context.Context, context.CancelFunc) {
	if s.submitDeadline != nil {
		return s.submitDeadline(parent)
	}
	return context.WithTimeout(parent, s.postTimeout())
}

func (s *Server) postTimeout() time.Duration {
	if s.cfg.PostTimeout > 0 {
		return s.cfg.PostTimeout
	}
	return postSubmitTimeout
}

func (s *Server) postReadRequest(bundle, repoRoot, repo string) core.ReadRequest {
	installRoot := s.cfg.InstallRoot
	return core.ReadRequest{
		Runtime:  s.runtime(),
		Repo:     repo,
		Pr:       bundle,
		Root:     &installRoot,
		RepoRoot: repoRoot,
	}
}

type lockRefusal struct {
	typed   *core.RefusalError
	reason  string
	message string
	status  int
}

func (s *Server) acquireBundleLock(ctx context.Context, storePath string) (func(), *lockRefusal) {
	lockWait := s.cfg.LockWait
	if lockWait <= 0 {
		lockWait = storelock.DefaultWait
	}
	unlock, err := storelock.AcquireContext(ctx, storePath, lockWait)
	if err == nil {
		return unlock, nil
	}
	if typed := s.lockWaitRefusal(ctx); typed != nil {
		return nil, &lockRefusal{typed: typed}
	}
	if errors.Is(err, storelock.ErrBusy) {
		return nil, &lockRefusal{
			status: http.StatusServiceUnavailable, reason: "store-busy",
			message: "another write holds the store lock on " + storePath + " (retry in a moment)",
		}
	}
	return nil, &lockRefusal{
		status: http.StatusInternalServerError, reason: "internal",
		message: fmt.Sprintf("could not take the store lock on %s: %v", storePath, err),
	}
}

type submitPhase struct {
	timeout  string
	shutdown string
}

var (
	phaseLockWait = submitPhase{timeout: "waiting for the bundle lock", shutdown: "waited for the bundle lock"}
	phaseReRender = submitPhase{timeout: "re-rendering the review", shutdown: "re-rendered the review"}
)

func (s *Server) lockWaitRefusal(ctx context.Context) *core.RefusalError {
	return s.phaseRefusal(ctx, phaseLockWait)
}

func (s *Server) phaseRefusal(ctx context.Context, phase submitPhase) *core.RefusalError {
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return &core.RefusalError{Code: codePostTimeout, Message: core.Msgf(
			"the submit did not finish within %s while %s; nothing was posted and "+
				"this attempt did not spend the preview, so retry with the same preview if it has not expired, "+
				"or run a new preview", s.postTimeout(), phase.timeout)}
	case errors.Is(ctx.Err(), context.Canceled):
		return &core.RefusalError{Code: codeCanceled, Message: core.Msgf("the server shut down while the submit "+
			"%s; nothing was posted", phase.shutdown)}
	}
	return nil
}

func (s *Server) invokePostSubmit(
	ctx context.Context, body *postSubmitBody, rootPath, bundleDir string, entry *previewEntry,
) (*postcore.Response, *core.RefusalError) {
	runner := s.runnerPostSubmit()
	read := s.postReadRequest(body.Bundle, rootPath, entry.repo)
	req := &postcore.Request{
		ReadRequest: read,
		Flags:       postcore.Flags{Approve: approveFalse, ReviewFile: bundleDir + "/review.json", DryRun: false},
		Effective:   s.cfg.Effective,

		PinnedContentHash: entry.rendered,
	}
	resp, ref := runner(ctx, req)
	if ref != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) && contextOwned(ref) {
		ref = &core.RefusalError{Code: codePostTimeout, Message: core.Msgf(
			"the host post did not finish within %s and was stopped; the host may or may not have recorded the review%s",
			s.postTimeout(), reportedByPost(ref)), RetryAt: ref.RetryAt, Warnings: ref.Warnings}
	}
	if ref != nil && errors.Is(ctx.Err(), context.Canceled) && contextOwned(ref) {
		ref = &core.RefusalError{
			Code: codeCanceled, Message: core.Msgf(
				"the server shut down while the host post was in flight and the host call was stopped; "+
					"the host may or may not have recorded the review%s", reportedByPost(ref)),
			RetryAt: ref.RetryAt, Warnings: ref.Warnings,
		}
	}
	return resp, ref
}

func reportedByPost(ref *core.RefusalError) string {
	if ref.Code != postcore.CodePostFailed {
		return ""
	}
	return " (post reported: " + ref.Message + ")"
}

func contextOwned(ref *core.RefusalError) bool {
	return ref.Code == codeCanceled || (ref.Code == postcore.CodePostFailed && ref.ContextStopped)
}

func (s *Server) runnerPostSubmit() PostSubmitRunner {
	if s.postSubmitRunner != nil {
		return s.postSubmitRunner
	}
	return prodPostSubmitRunner
}

func prodPostSubmitRunner(
	ctx context.Context, req *postcore.Request,
) (*postcore.Response, *core.RefusalError) {
	req.Flags.DryRun = false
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
