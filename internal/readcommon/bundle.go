package readcommon

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/gitcmd"
	"github.com/stainless-code/verdict/internal/jq"
)

const localPrefix = "local-"

const corpusPrefix = "corpus-"

const prSuffix = "/PR.json"

// PostSuffix and RecordSuffix name the bundle receipt files relative to a
// bundle dir.
const (
	PostSuffix   = "/post.json"
	RecordSuffix = "/record.json"
)

// BacktestMarkerFile marks a bundle a backtest replay built. The marker keeps
// the bundle out of the operator's history rollups: it is benchmark input, not
// a review of their work. It sits in the bundle root so a reader finds it with
// one stat, the way cost.json and record.json are found.
const BacktestMarkerFile = "backtest.json"

const (
	fieldHeadSHA = "head_sha"
	fieldBaseSHA = "base_sha"
	fieldState   = "state"
	fieldAuthor  = "author"
)

// ResolveBundleDir resolves the bundle dir under the reviewed repository
// root: local-* and corpus-* slugs map straight to their own bundle
// directory; bare slugs with a matching local-* dir (and no PR bundle)
// resolve local. Every run artifact for the bundle lives here — the diff,
// the normalized metadata, the review/store/history/receipts, and the
// typed config evidence — never in a cwd-relative legacy directory. The
// returned path is slash-form on every OS: the portable public, wire, and
// human contract. Filesystem probes inside stay native, and every caller
// opens the returned path through the OS, which accepts the slash form on
// Windows exactly like the native one.
//
// It refuses a name that is not exactly one path element, so no verb reads or
// writes outside the bundle home however its positional was spelled.
func ResolveBundleDir(root, pr string) (string, *core.RefusalError) {
	local, ref := bundleDir(root, localPrefix+pr)
	if ref != nil {
		return "", ref
	}
	if strings.HasPrefix(pr, localPrefix) || strings.HasPrefix(pr, corpusPrefix) {
		return bundleDir(root, pr)
	}
	exact, ref := bundleDir(root, pr)
	if ref != nil {
		return "", ref
	}
	if IsDir(local) && !Exists(exact+prSuffix) {
		return local, nil
	}
	return exact, nil
}

// ResolveWritableBundleDir resolves a bundle and refuses symlinked
// managed paths.
func ResolveWritableBundleDir(root, pr string) (string, *core.RefusalError) {
	dir, ref := ResolveBundleDir(root, pr)
	if ref != nil {
		return "", ref
	}
	if err := config.NewLayout(root).RefuseBundleSymlink(filepath.Base(dir)); err != nil {
		return "", &core.RefusalError{Code: "bad-config", Message: core.Msgf("could not prepare %s: %v", dir, err)}
	}
	return dir, nil
}

// bundleDir resolves one already-chosen bundle name, in the slash form every
// bundle path publishes.
func bundleDir(root, name string) (string, *core.RefusalError) {
	dir, ref := config.BundleDir(root, name)
	if ref != nil {
		return "", ref
	}
	return filepath.ToSlash(dir), nil
}

// repoRootTimeout bounds the git top-level probe: a hung git must not hang
// the verb.
const repoRootTimeout = 5 * time.Second

// repoRootBudget is the budget, in nanoseconds, a test of another package gave
// [RepoRoot]; zero keeps [repoRootTimeout].
var repoRootBudget atomic.Int64

// RepoRootBudgetForTest sets the budget [RepoRoot] gives its git probe for the
// rest of this process and returns the function that restores the shipped one.
// It is the seam a test that re-executes the front door needs: the child's git
// must start inside the probe's budget, and a loaded machine can take longer
// than five seconds to start it while the code is right, which refuses the verb
// before the call the test waits on (docs/ci-and-tests.md). No product caller
// touches it, and [repoRootTimeout] stays the shipped budget.
func RepoRootBudgetForTest(budget time.Duration) (restore func()) {
	prev := repoRootBudget.Swap(int64(budget))
	return func() { repoRootBudget.Store(prev) }
}

// absentCheckoutError marks a probe that ran and answered "no repository here";
// every other probe failure (spawn, cap, cancellation) proves nothing.
type absentCheckoutError struct{}

func (absentCheckoutError) Error() string { return "no checkout" }

var errNoCheckout error = absentCheckoutError{}

// repoRootOutputCap bounds the probe's captured streams: a top-level path is
// far shorter, so a capped stdout is never parsed as a legitimate root.
const repoRootOutputCap = 4096

// ErrRootUnresolved reports a root probe that could not answer: a failing git,
// a canceled or expired context, an unreadable working directory, or a probe
// that failed inside a checkout. It is never reported as ErrNoCheckout, so a
// broken probe cannot be mistaken for a verified absence of policy.
var ErrRootUnresolved = errors.New("repository root unresolved")

// rootUnresolvedError seals a failed probe behind ErrRootUnresolved: callers
// match that sentinel, and [errors.Is] still answers for the underlying cause
// (cancellation, a capability error), so neither is lost in the diagnostic.
type rootUnresolvedError struct{ cause error }

func (e rootUnresolvedError) Error() string {
	return ErrRootUnresolved.Error() + ": " + e.cause.Error()
}

// Unwrap exposes the sentinel and the cause, in that order.
func (e rootUnresolvedError) Unwrap() []error { return []error{ErrRootUnresolved, e.cause} }

// rootUnresolved seals a probe failure behind ErrRootUnresolved.
func rootUnresolved(cause error) error { return rootUnresolvedError{cause: cause} }

// noCheckoutError seals a probe that ran and answered "no repository here".
// Only this answer may be read as an absent checkout, and the detail git
// printed stays in the diagnostic.
type noCheckoutError struct{ detail string }

func (e noCheckoutError) Error() string { return errNoCheckout.Error() + ": " + e.detail }

func (e noCheckoutError) Unwrap() error { return errNoCheckout }

// noCheckout seals the observed "no repository" answer behind errNoCheckout.
func noCheckout(detail string) error { return noCheckoutError{detail: detail} }

// probeFailureError labels one failed probe step, keeping the cause matchable.
type probeFailureError struct {
	cause error
	label string
}

func (e probeFailureError) Error() string { return e.label + ": " + e.cause.Error() }

func (e probeFailureError) Unwrap() error { return e.cause }

// probeFailure labels one probe step, keeping the cause matchable.
func probeFailure(label string, cause error) error {
	return probeFailureError{cause: cause, label: label}
}

// RepoRoot resolves the reviewed repository root for the working directory:
// the git top level, so a subdirectory invocation yields the same bundles and
// policy as the root. The root itself reads "." so repo-relative output stays
// stable; elsewhere the resolved top level is named. Outside a verified
// checkout it reads ".", which is the documented cwd-anchored workflow. A
// probe that fails inside a checkout, a canceled or expired context, and an
// unreadable working directory report ErrRootUnresolved wrapped with the
// cause, so no caller can mistake a broken probe for an absent checkout.
func RepoRoot(ctx context.Context) (string, error) {
	return repoRoot(ctx, cmp.Or(time.Duration(repoRootBudget.Load()), repoRootTimeout))
}

// repoRoot is RepoRoot under a caller-chosen probe budget, so a test whose
// fixture process is slow to start measures the probe, not the budget.
func repoRoot(ctx context.Context, budget time.Duration) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", rootUnresolved(err)
	}
	top, err := gitTopLevel(ctx, budget)
	if err == nil {
		if sameDir(top) {
			return ".", nil
		}
		return canonicalTop(top), nil
	}
	if probeFailed(err) {
		return "", rootUnresolved(err)
	}
	evidence, eerr := checkoutEvidence()
	if eerr != nil {
		return "", rootUnresolved(eerr)
	}
	if evidence {
		return "", rootUnresolved(err)
	}
	return ".", nil
}

// canonicalTop names the probed top level the way the rest of the checkout
// spells it: cleaned to the native separator (git prints C:/Users on
// Windows) and resolved through symlinks, so the answer is physically the
// same directory the tests seed. A resolution failure keeps the cleaned
// spelling instead of falling back to the working directory: an unresolved
// probe must never read as a verified absent checkout.
func canonicalTop(top string) string {
	cleaned := filepath.Clean(top)
	if physical, err := filepath.EvalSymlinks(cleaned); err == nil {
		return physical
	}
	return cleaned
}

// probeFailed reports whether a probe error must surface as ErrRootUnresolved
// instead of standing as proof that there is no checkout here: only a probe
// that actually answered "no repository" may be read as absence.
func probeFailed(err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	return !errors.Is(err, errNoCheckout)
}

// gitTopLevel probes the git top level under the caller's context.
func gitTopLevel(ctx context.Context, budget time.Duration) (string, error) {
	probe, stop := context.WithTimeout(ctx, budget)
	defer stop()
	res, err := (coreexec.Runner{OutputCap: repoRootOutputCap}).Run(probe, &core.Command{
		Argv: gitcmd.Argv("", "rev-parse", "--show-toplevel"), Env: gitcmd.Env(nil), OutputCap: repoRootOutputCap,
	})
	if perr := probe.Err(); perr != nil {
		return "", probeFailure("probe git rev-parse --show-toplevel", perr)
	}
	if err != nil {
		return "", probeFailure("run git rev-parse --show-toplevel", err)
	}
	if res.StdoutTruncated {
		return "", &core.OutputCappedError{Stream: "stdout", Limit: repoRootOutputCap}
	}
	if res.ExitCode != 0 {
		if cause := strings.TrimSpace(res.Stderr); cause != "" {
			return "", noCheckout("git rev-parse --show-toplevel: " + cause)
		}
		return "", noCheckout(fmt.Sprintf("git rev-parse --show-toplevel: exit status %d", res.ExitCode))
	}
	return strings.TrimSpace(res.Stdout), nil
}

// checkoutEvidence reports whether anything positively identifies a checkout
// whose probe failed: a .git entry (directory or linked-worktree file) between
// the working directory and the filesystem root, or an explicit Git root
// override. An unreadable directory is an error, never absence.
func checkoutEvidence() (bool, error) {
	for _, key := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_CEILING_DIRECTORIES"} {
		if os.Getenv(key) != "" {
			return true, nil
		}
	}
	dir, err := os.Getwd()
	if err != nil {
		return false, probeFailure("read working directory", err)
	}
	return gitEntryAbove(dir)
}

// InsideCheckout reports whether dir or one of its ancestors carries a .git
// entry (a directory for a normal checkout, a file for a linked worktree).
// It runs no git and walks dir's lexical ancestors as given: it does not
// resolve symlinks, so a caller validating an operator- or client-supplied
// root resolves it (filepath.EvalSymlinks) first, or a link inside a
// checkout that points outside it would pass. An unreadable entry is an
// error, never absence.
func InsideCheckout(dir string) (bool, error) {
	return gitEntryAbove(dir)
}

// gitEntryAbove walks dir and its ancestors for a .git entry: a directory for a
// normal checkout, a file for a linked worktree.
func gitEntryAbove(dir string) (bool, error) {
	for {
		found, err := gitEntryAt(dir)
		if err != nil || found {
			return found, err
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false, nil
		}
		dir = parent
	}
}

// gitEntryAt reports whether dir itself carries a .git entry. An unreadable
// entry is an error, never absence.
func gitEntryAt(dir string) (bool, error) {
	entry := filepath.Join(dir, ".git")
	switch _, err := os.Lstat(entry); {
	case err == nil:
		return true, nil
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	default:
		return false, probeFailure("stat "+entry, err)
	}
}

// sameDir reports whether the repository top level is the process working
// directory, so the repo-relative spelling needs no directory prefix.
func sameDir(top string) bool {
	cwd, err := os.Getwd()
	if err != nil {
		return false
	}
	realCwd, cwdErr := filepath.EvalSymlinks(cwd)
	realTop, topErr := filepath.EvalSymlinks(top)
	if cwdErr != nil || topErr != nil {
		return cwd == top
	}
	return realCwd == realTop
}

// DisplayPath renders path for operator-facing output: repository-relative
// when it lives under root, so a human line never carries an absolute local
// path. A path outside root, or an empty root, renders unchanged.
func DisplayPath(root, path string) string {
	if root == "" || !filepath.IsAbs(path) {
		return path
	}
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return path
	}
	return filepath.ToSlash(rel)
}

// LocalName strips the store's local- prefix from a bundle name, so a
// suggestion hands fetch-local the slug the store prefixes itself.
func LocalName(bundle string) string {
	return strings.TrimPrefix(bundle, localPrefix)
}

// IsLocalBundleDir reports whether dir is a local-bundle directory: the
// last segment carries the local- prefix, whatever root anchors it.
func IsLocalBundleDir(dir string) bool {
	return strings.HasPrefix(filepath.Base(dir), localPrefix)
}

// IsCorpusBundleDir reports whether dir is a corpus-bundle directory:
// the last segment carries the corpus- prefix, whatever root anchors it.
func IsCorpusBundleDir(dir string) bool {
	return strings.HasPrefix(filepath.Base(dir), corpusPrefix)
}

// BundleName renders the bundle slug for display: the last segment of
// the bundle directory.
func BundleName(dir string) string {
	return filepath.Base(dir)
}

// StateDir returns the bundle home under root: the ignored local review
// state directory every bundle lives in. The path is slash-form on every
// OS, like [ResolveBundleDir]: callers open it through the OS, which
// accepts the slash form on Windows exactly like the native one.
func StateDir(root string) string {
	return filepath.ToSlash(filepath.Join(root, config.VerdictDir, config.StateDirName))
}

// RepoKey returns the bundle's repository identity: a local bundle's
// source.json repo, else a PR bundle's record URL with its trailing review
// segment removed (so the github pull and the gitlab merge-request paths
// both fold to their host plus repository path). It returns "" when the
// bundle carries neither (legacy or hand-made records): such bundles never
// match, so patch identity cannot cross repository or host boundaries by
// default, and legacy bundles simply fall back to SHA behavior.
func RepoKey(dir string) string {
	if repo := JSONStr(dir+"/source.json", "repo"); repo != "" {
		return "local:" + repo
	}
	if url := OpenBundle(dir).StrField("url"); url != "" {
		return "pr:" + repoPrefix(url)
	}
	return ""
}

// repoPrefix folds a review URL to its repository collection: the URL
// without its trailing segment and slash (github .../pull/7 and gitlab
// .../-/merge_requests/7 both shed the review number).
func repoPrefix(url string) string {
	trimmed := strings.TrimSuffix(url, "/")
	if i := strings.LastIndex(trimmed, "/"); i > 0 {
		return trimmed[:i]
	}
	return trimmed
}

// SameRepo reports whether two bundles share a known repository identity.
// Unknown keys never match: a bundle that cannot prove its repository does
// not participate in patch matching.
func SameRepo(aDir, bDir string) bool {
	a, b := RepoKey(aDir), RepoKey(bDir)
	return a != "" && a == b
}

// Bundle is one bundle's decoded provider records. PR.json and post.json are
// read and decoded at most once per Bundle, so a verb that needs the
// provider, head, base, state, author, and post receipt pays one store read
// instead of one per field. It is not safe for concurrent use: a run owns its
// Bundle.
type Bundle struct {
	pr         any
	post       any
	dir        string
	prLoaded   bool
	prOK       bool
	postLoaded bool
	postOK     bool
}

// OpenBundle returns a Bundle for dir without reading anything yet; each
// record decodes on first use. Missing, over-cap, and undecodable records
// read as absent — callers keep their own defaults and refusal postures on
// top (post defaults the provider to github, record refuses not-local, the
// finalizer distinguishes an unreadable post receipt from an absent one).
func OpenBundle(dir string) *Bundle {
	return &Bundle{dir: dir}
}

// Provider reads .provider with `jq -r '.provider // empty'` semantics: ""
// when the record is missing, unreadable, or carries no string provider.
func (b *Bundle) Provider() string {
	m := b.prMap()
	return jq.StrOf(m["provider"])
}

// ProviderMarker reads .provider as a present marker: the rendered value and
// whether the record carries one at all (a missing, null, or false marker is
// absent, and a present marker renders even when it is not a string,
// mirroring `jq -r '.provider // empty'`). Callers with a routing default use
// this; [Bundle.Provider] keeps the string-only read.
func (b *Bundle) ProviderMarker() (string, bool) {
	m := b.prMap()
	v, has := m["provider"]
	if !has || jq.Falsey(v) {
		return "", false
	}
	return jq.R(v), true
}

// PrField is [PrField] over this Bundle's decoded record.
func (b *Bundle) PrField(field string) string {
	m := b.prMap()
	if prov := jq.StrOf(m["provider"]); prov == "" {
		return githubField(m, field)
	}
	return neutralField(m, field)
}

// Head reads the provider-aware head SHA or a local bundle's captured head.
func (b *Bundle) Head() string {
	head := b.PrField(fieldHeadSHA)
	if head != "" || !strings.HasPrefix(filepath.Base(b.dir), localPrefix) {
		return head
	}
	if _, err := os.Stat(b.dir + prSuffix); !errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	return JSONStr(filepath.Join(b.dir, "source.json"), fieldHeadSHA)
}

// StrField reads one record field with `jq -r '.<field> // empty'`
// string-only semantics, bypassing the provider-aware mapping (callers that
// need a schema-specific field, e.g. a GitHub baseRefOid).
func (b *Bundle) StrField(name string) string {
	return jq.StrOf(b.prMap()[name])
}

// Base reads the provider-aware base SHA.
func (b *Bundle) Base() string { return b.PrField(fieldBaseSHA) }

// State reads the provider-aware state (GitHub states are lowercased).
func (b *Bundle) State() string { return b.PrField(fieldState) }

// Author reads the provider-aware author.
func (b *Bundle) Author() string { return b.PrField(fieldAuthor) }

// PostedHead reads `.head // empty` from post.json: the stored reviewed
// head, with readable reporting whether the record decoded at all. Missing,
// unreadable, and non-object records never arm the finalizer; a JSON null
// document reads ("", true), exactly like the old per-verb reader.
func (b *Bundle) PostedHead() (string, bool) {
	if !b.loadPost() {
		return "", false
	}
	if b.post == nil {
		return "", true
	}
	m, ok := jq.AsMap(b.post)
	if !ok {
		return "", false
	}
	return scalarOrEmpty(m["head"]), true
}

// PostedAt reads .posted_at with jq's `//` presence rule: present is false
// when the record or the field is missing, null, or false, so the caller
// supplies its own default (post renders "unknown time").
func (b *Bundle) PostedAt() (value string, present bool) {
	if !b.loadPost() {
		return "", false
	}
	m, ok := jq.AsMap(b.post)
	if !ok {
		return "", false
	}
	v, ok := m["posted_at"]
	if !ok || jq.Falsey(v) {
		return "", false
	}
	return jq.R(v), true
}

// PostMap returns the decoded post record, or nil when it is missing,
// unreadable, or not an object. Callers that inspect the whole receipt (the
// review id, provenance notes) read it through here so the file is capped and
// decoded once, like every other bundle record.
func (b *Bundle) PostMap() map[string]any {
	if !b.loadPost() {
		return nil
	}
	m, _ := jq.AsMap(b.post)
	return m
}

// PostRecord is [Bundle.PostMap] for a whole directory: the shared
// post.json read for callers that do not otherwise need a Bundle.
func PostRecord(dir string) map[string]any {
	return OpenBundle(dir).PostMap()
}

func (b *Bundle) prMap() map[string]any {
	if !b.loadPR() {
		return nil
	}
	m, _ := jq.AsMap(b.pr)
	return m
}

func (b *Bundle) loadPR() bool {
	if !b.prLoaded {
		b.pr, b.prOK = decodeStore(b.dir+prSuffix, jq.MaxPRBytes)
		b.prLoaded = true
	}
	return b.prOK
}

func (b *Bundle) loadPost() bool {
	if !b.postLoaded {
		b.post, b.postOK = decodeStore(b.dir+PostSuffix, jq.MaxPRBytes)
		b.postLoaded = true
	}
	return b.postOK
}

// IsConcreteHead reports whether head names a real commit SHA rather than a
// missing or placeholder worktree marker.
func IsConcreteHead(head string) bool {
	return head != "" && head != "dirty" && head != "unknown"
}

// ReceiptIdentity resolves the commit or diff-digest key stored on a
// post.json or record.json receipt.
func ReceiptIdentity(m map[string]any) string {
	head := jq.StrOf(m["head"])
	if IsConcreteHead(head) {
		return head
	}
	if diff := jq.StrOf(m["diff_sha256"]); diff != "" {
		return "diff:" + diff
	}
	return head
}

// readStoreFile is [jq.CappedFile] behind a seam so tests can count the
// store reads a [Bundle] performs.
var readStoreFile = jq.CappedFile

// decodeStore reads one capped bundle record and decodes it, reporting
// whether a document was read. The cap is PRE-01's, so an oversized record is
// unreadable here exactly as it is for every other store read.
func decodeStore(path string, maxBytes int64) (any, bool) {
	raw, err := readStoreFile(path, maxBytes)
	if err != nil {
		return nil, false
	}
	doc, err := jq.Decode(raw)
	if err != nil {
		return nil, false
	}
	return doc, true
}

// PrField reads the provider-aware PR meta (head_sha,
// base_sha, state, author). Missing or unreadable records read "" (an
// over-cap record is unreadable too, never allocated).
func PrField(dir, field string) string {
	return OpenBundle(dir).PrField(field)
}

// ProviderOf reads .provider from PR.json ("" when missing or unreadable,
// mirroring `jq -r '.provider // empty' ... || true`). Callers apply their
// own default (post/record use github for a missing marker).
func ProviderOf(dir string) string {
	return OpenBundle(dir).Provider()
}

func githubField(m map[string]any, field string) string {
	switch field {
	case fieldHeadSHA:
		return jq.StrOf(m["headRefOid"])
	case fieldBaseSHA:
		return jq.StrOf(m["baseRefOid"])
	case fieldState:
		return ASCIILower(jq.StrOf(m["state"]))
	case fieldAuthor:
		author, ok := m["author"].(map[string]any)
		if !ok {
			return ""
		}
		return jq.StrOf(author["login"])
	default:
		return ""
	}
}

func neutralField(m map[string]any, field string) string {
	switch field {
	case fieldHeadSHA:
		return jq.StrOf(m["head_sha"])
	case fieldBaseSHA:
		return jq.StrOf(m["base_sha"])
	case fieldState:
		return jq.StrOf(m["state"])
	case fieldAuthor:
		return jq.StrOf(m["author"])
	default:
		return ""
	}
}

// scalarOrEmpty renders a `jq -r '... // empty'` value: null, false, and
// missing read "", everything else renders -r style.
func scalarOrEmpty(v any) string {
	if jq.Falsey(v) {
		return ""
	}
	return jq.R(v)
}

// ShortSHA renders the 7-character short form of a full SHA.
func ShortSHA(head string) string {
	if len(head) > shortSHALen {
		return head[:shortSHALen]
	}
	return head
}

const shortSHALen = 7

// Exists reports whether path exists (files or dirs), mirroring `[[ -e ]]`.
func Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// IsDir reports whether path is a directory, mirroring `[[ -d ]]`.
func IsDir(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

// IsFile reports whether path is a regular file, mirroring `[[ -f ]]`.
func IsFile(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular()
}

// CodeArtifactUnsafe is the refusal for a symlink at a bundle path an agent
// or verdict is about to write.
const CodeArtifactUnsafe = "artifact-path-unsafe"

// RefuseUnsafeArtifacts refuses when any of names under dir is unsafe the way
// the bundle walk judges an entry: a symlink, a non-regular file, or (on
// unix) a regular file with a second hard link. Each is a path verdict or its
// agent writes or reads back inside the bundle; a checked-in link there
// (`patch.json -> ../../../src/main.go`, or a hard link to a source file)
// would carry the agent's write, or verdict's read, onto the file it names.
// An absent path is fine: the writer creates it. The refusal names the path
// relative to root, the repository, in slash form, as every bundle refusal
// does.
func RefuseUnsafeArtifacts(root, dir string, names ...string) *core.RefusalError {
	for _, name := range names {
		path := filepath.Join(dir, name)
		info, err := os.Lstat(path)
		if err != nil {
			continue
		}
		if why := unsafeEntry(path, fs.FileInfoToDirEntry(info)); why != "" {
			return &core.RefusalError{Code: CodeArtifactUnsafe, Message: core.Msgf("%s is %s; "+
				"verdict and its agent write that path, and it would carry the write to another file — "+
				"remove it, then re-run", bundlePath(root, path), why)}
		}
	}
	return nil
}

// bundlePath is path as a bundle refusal names it: relative to root, the
// repository, in slash form on every platform.
func bundlePath(root, path string) string {
	return filepath.ToSlash(DisplayPath(root, path))
}

// RefuseUnsafeBundle refuses a launch over a bundle whose tree holds a
// symlink, a non-regular entry (a FIFO, a socket, a device), or a regular file
// with more than one hard link. An agent's review write grant covers the whole
// bundle, so any such entry — a checked-in `cost.json -> ../../src/main.go`, a
// `review.json` hard-linked to a source file — would carry that write, or
// verdict's read back, to a file outside it. The bundle is small and verdict
// owns it, so the whole tree is walked; a directory is followed only as
// itself, never through a link. The refusal names paths relative to root,
// the repository, in slash form.
func RefuseUnsafeBundle(root, dir string) *core.RefusalError {
	if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		// Nothing there yet: the launch creates its own files.
		return nil
	}
	var ref *core.RefusalError
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ref = unsafeBundleEntry(root, dir, path, entry); ref != nil {
			return fs.SkipAll
		}
		return nil
	})
	if ref == nil && err != nil {
		ref = &core.RefusalError{Code: CodeArtifactUnsafe, Message: core.Msgf("cannot inspect the bundle %s: %v",
			bundlePath(root, dir), walkCause(err))}
	}
	return ref
}

// walkCause is a walk failure without the OS path its error carries: the
// refusal already names the bundle.
func walkCause(err error) error {
	if pathErr, ok := errors.AsType[*fs.PathError](err); ok {
		return pathErr.Err
	}
	return err
}

// unsafeBundleEntry is the refusal one walked entry earns, nil when it is
// the bundle itself or safe.
func unsafeBundleEntry(root, dir, path string, entry fs.DirEntry) *core.RefusalError {
	why := unsafeEntry(path, entry)
	if why == "" || path == dir {
		return nil
	}
	return &core.RefusalError{Code: CodeArtifactUnsafe, Message: core.Msgf("%s is %s inside the bundle; "+
		"the agent's write grant covers the bundle, so it would carry a write or a read outside it — "+
		"remove it, then re-run", bundlePath(root, path), why)}
}

// unsafeEntry names what makes one bundle entry unsafe, "" when it is a
// plain directory or a singly linked regular file.
func unsafeEntry(path string, entry fs.DirEntry) string {
	mode := entry.Type()
	switch {
	case mode&fs.ModeSymlink != 0:
		return "a symlink"
	case mode.IsDir():
		return ""
	case !mode.IsRegular():
		return "not a regular file"
	}
	info, err := entry.Info()
	switch {
	case err != nil:
		return "unreadable"
	case HasHardLinks(path, info):
		return "a hard link"
	}
	return ""
}

// IsRegularNoFollow reports a regular file at path without following a
// final symlink.
func IsRegularNoFollow(path string) bool {
	fi, err := os.Lstat(path)
	return err == nil && fi.Mode().IsRegular()
}

const (
	checkoutHeadTimeout = 30 * time.Second
	checkoutHeadCap     = 4 << 10
)

// CheckoutHead reads the commit checked out at root through the injected
// commander, so a verb that acts on the checkout (validation, fix) can prove
// it is on the head a bundle reviewed. exit is git's status when it ran and
// failed; err is a spawn failure. Callers own the refusal wording.
func CheckoutHead(ctx context.Context, commander core.Commander, root string) (head string, exit int, err error) {
	tctx, cancel := context.WithTimeout(ctx, checkoutHeadTimeout)
	defer cancel()
	res, err := commander.Run(tctx, &core.Command{
		Argv:      gitcmd.Argv(root, "rev-parse", "HEAD"),
		Env:       gitcmd.Env(nil),
		OutputCap: checkoutHeadCap,
	})
	if err != nil {
		//nolint:wrapcheck // callers render the spawn error in their own refusal
		return "", 0, err
	}
	if res.ExitCode != 0 {
		return "", res.ExitCode, nil
	}
	if i := strings.IndexAny(res.Stdout, "\r\n"); i >= 0 {
		return res.Stdout[:i], 0, nil
	}
	return res.Stdout, 0, nil
}
