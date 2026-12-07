// Package query is verdict's read model: it composes every served view from
// the same verb services the CLI calls, records the artifacts each view read,
// and returns one transport-neutral [View]. Transports render the envelope;
// the layer never does.
package query

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	reportcore "github.com/stainless-code/verdict/internal/core/report"
	threadscore "github.com/stainless-code/verdict/internal/core/threads"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
)

const (
	// DefaultMaxBundles bounds a root's listing, the cache, and every tick a
	// later slice builds on it.
	DefaultMaxBundles = 500
	// DefaultSweep is the fingerprint interval for catching in-place edits.
	DefaultSweep = 30 * time.Second
	// rootIDLen is the visible root identity width: 12 hex characters, the
	// same shape a bundle sig prefix uses.
	rootIDLen = 12
	// defaultCheck is the gate tier a detail composes: the spec's default.
	defaultCheck = "critical"
	// slashSep is the portable separator every wire path uses.
	slashSep = "/"
	// parentDir is the one relative path segment that leaves the root.
	parentDir = ".."
)

// Source is one artifact a view was composed from: the serving root, the
// bundle it belongs to (empty for a root-level input such as an override
// fragment), the root-relative slash path, its SHA-256, and its byte count.
type Source struct {
	Root   string `json:"root"`
	Bundle string `json:"bundle"`
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

// ErrRow is one bundle failure a composed view tolerated: a corrupt store, a
// refused patch, or a feed it could not read. It never replaces a row.
type ErrRow struct {
	Root    string `json:"root"`
	Bundle  string `json:"bundle"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// View is one composed read: the envelope metadata a transport renders, the
// verb data object, the artifacts the view read, and the failures it kept as
// rows.
type View struct {
	Truncation *core.Truncation
	At         string
	Next       string
	Repo       string
	Pr         string
	Warnings   []string
	Data       *jq.Obj
	Sources    []Source
	Errors     []ErrRow
}

// Root is one served repository root: its visible identity and absolute path.
type Root struct {
	ID   string
	Path string
}

// Snapshot is the layer's fixed input: the roots this process serves, the
// build version a health row reports, and the runtime seam every composed
// service receives.
type Snapshot struct {
	Version   string
	Roots     []Root
	Runtime   *core.Runtime
	Discovery Discovery
}

// Options are the layer's resolved serve flags.
type Options struct {
	Stat    func(string) (os.FileInfo, error)
	ReadDir func(string) ([]os.DirEntry, error)
	Clock   func() time.Time
	Check   string
	// Verb names the caller actually running (serve, dashboard, mcp, …) at
	// the head of every warning and refusal this layer composes; empty
	// reads as serve, the spelling existing serve output pins.
	Verb       string
	NoWatch    bool
	MaxBundles int
	Interval   time.Duration
	Sweep      time.Duration
}

// defaultVerb is the caller a layer names when none was supplied.
const defaultVerb = "serve"

func verbOrDefault(verb string) string {
	if verb == "" {
		return defaultVerb
	}
	return verb
}

// Layer is the in-memory read model. Its cache is a derived optimisation,
// never a source of truth: the stamp comparison rebuilds a stale entry.
type Layer struct { //nolint:govet // fields group by role (options, read seams, derived state), not alignment
	version    string
	discovery  Discovery
	roots      []Root
	runtime    *core.Runtime
	verb       string
	check      string
	maxBundles int
	noWatch    bool
	interval   time.Duration
	sweep      time.Duration
	stat       func(string) (os.FileInfo, error)
	readDir    func(string) ([]os.DirEntry, error)
	clock      func() time.Time
	// stampFn reads a bundle's cache stamp; a test replaces it to observe the
	// read a canceled request must never make.
	beforeThreadRead func(string)
	stampFn          func(Root, string) (stamp, bool)
	mu               sync.Mutex
	cache            map[cacheKey]entry
	seq              uint64
}

// New builds the read model over a snapshot of roots.
func New(s Snapshot, o Options) *Layer { //nolint:gocritic // public API keeps the fixed construction snapshot as a value.
	layer := &Layer{
		version:    s.Version,
		discovery:  s.Discovery,
		runtime:    s.Runtime,
		verb:       verbOrDefault(o.Verb),
		check:      o.Check,
		maxBundles: o.MaxBundles,
		noWatch:    o.NoWatch,
		interval:   o.Interval,
		sweep:      o.Sweep,
		stat:       o.Stat,
		readDir:    o.ReadDir,
		clock:      o.Clock,
		stampFn:    bundleStamp,
		cache:      map[cacheKey]entry{},
	}
	layer.applyDefaults()
	layer.roots = normalizeRoots(s.Roots)
	return layer
}

// prefixed names this layer's caller at the head of one composed line, so
// a dashboard run never reports a warning as serve's.
func (l *Layer) prefixed(line string) string {
	return l.verb + ": " + line
}

// applyDefaults fills the zero values the constructor accepts.
func (l *Layer) applyDefaults() {
	if l.version == "" {
		l.version = core.VersionUnknown
	}
	if l.runtime == nil {
		l.runtime = &core.Runtime{}
	}
	if l.check == "" {
		l.check = defaultCheck
	}
	if l.maxBundles <= 0 {
		l.maxBundles = DefaultMaxBundles
	}
	l.applyWatchDefaults()
}

func (l *Layer) applyWatchDefaults() {
	if l.interval <= 0 {
		l.interval = time.Second
	}
	if l.sweep <= 0 {
		l.sweep = DefaultSweep
	}
	if l.stat == nil {
		l.stat = os.Stat
	}
	if l.readDir == nil {
		l.readDir = os.ReadDir
	}
	if l.clock == nil {
		l.clock = l.now
	}
}

// normalizeRoots makes every served root absolute and dedupes by identity.
func normalizeRoots(roots []Root) []Root {
	out := make([]Root, 0, len(roots))
	seen := map[string]bool{}
	for _, root := range roots {
		abs, err := filepath.Abs(root.Path)
		if err != nil {
			abs = filepath.Clean(root.Path)
		}
		id := RootID(abs)
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, Root{ID: id, Path: abs})
	}
	return out
}

// RootID derives the 12-hex identity a route addresses a root by. Windows
// volume letters and separators normalize first, so C:\work, c:/work, and a
// trailing separator hash to one id.
func RootID(root string) string {
	sum := sha256.Sum256([]byte(rootIdentity(root)))
	return hex.EncodeToString(sum[:])[:rootIDLen]
}

// rootIdentity normalizes one root path spelling before hashing.
func rootIdentity(root string) string {
	clean := strings.ReplaceAll(root, `\`, slashSep)
	clean = path.Clean(clean)
	if len(clean) >= 2 && clean[1] == ':' {
		clean = strings.ToUpper(clean[:1]) + clean[1:]
	}
	return clean
}

// now reads the injected clock, defaulting to the wall clock.
func (l *Layer) now() time.Time {
	if l.runtime != nil && l.runtime.Now != nil {
		return l.runtime.Now()
	}
	return time.Now()
}

// runtimeFor clones the injection seam so one compose cannot mutate another.
func (l *Layer) runtimeFor() *core.Runtime {
	rt := &core.Runtime{}
	if l.runtime != nil {
		*rt = *l.runtime
	}
	rt.Progress = nil
	return rt
}

// newView starts a view at the injected clock.
func (l *Layer) newView() *View {
	return &View{At: core.NowUTC(l.now())}
}

// rootByID resolves one route id.
func (l *Layer) rootByID(id string) (Root, bool) {
	for _, root := range l.roots {
		if root.ID == id {
			return root, true
		}
	}
	return Root{}, false
}

// resolve maps one bundle name onto its discovered directory. The shared
// bundle-name guard decides what a name may be, so the route and the CLI
// refuse the same spellings; a name outside the discovered set is not found.
// A name whose ResolveBundleDir answer points at a sibling is refused
// bundle-ambiguous instead of reading that sibling.
func (l *Layer) resolve(root Root, bundle string) (string, bool, *core.RefusalError) {
	names, _, _ := l.listBundles(root)
	return l.resolveAmong(root, bundle, bundleSet(names))
}

func bundleSet(names []string) map[string]bool {
	set := make(map[string]bool, len(names))
	for _, name := range names {
		set[name] = true
	}
	return set
}

// resolveAmong maps one bundle name onto its directory against the names a
// listing already discovered, so one request scans the state directory once
// however many rows it composes.
func (l *Layer) resolveAmong(root Root, bundle string, names map[string]bool) (string, bool, *core.RefusalError) {
	dir, ref := readcommon.ResolveBundleDir(root.Path, bundle)
	if ref != nil {
		return "", false, ref
	}
	if ref := l.rootTrust(root); ref != nil {
		return "", false, ref
	}
	if storeOutside(root) {
		return "", false, l.outsideRoot(bundle)
	}
	if !names[bundle] {
		return "", false, nil
	}
	if !insideRoot(root.Path, dir) {
		return "", false, l.outsideRoot(bundle)
	}
	want := filepath.ToSlash(filepath.Join(readcommon.StateDir(root.Path), bundle))
	if dir != want {
		return "", false, &core.RefusalError{
			Code: "bundle-ambiguous",
			Message: core.Msgf("%s: bundle %q resolves to %s, not %s "+
				"(address the local bundle as local-%s)", l.verb, bundle, dir, want, bundle),
		}
	}
	return dir, true, nil
}

// outsideRoot refuses a bundle whose directory resolves outside the served
// root: a committed .verdict or .verdict/state symlink must not let one
// repository serve another's bundles.
func (l *Layer) outsideRoot(bundle string) *core.RefusalError {
	return &core.RefusalError{
		Code:    config.CodeBadConfig,
		Message: core.Msgf("%s: bundle %q resolves outside this served root — refusing to read through it", l.verb, bundle),
	}
}

// storeOutsideError is readStore's refusal of a home outside the served root.
type storeOutsideError struct{}

func (storeOutsideError) Error() string { return "resolves outside this served root" }

// errStoreOutside is the one storeOutsideError value [errors.Is] matches.
var errStoreOutside error = storeOutsideError{}

// readStore lists a root's bundle home. It is the one gate every reader of
// the home passes (the listing, the watcher), so none can follow a committed
// .verdict or .verdict/state symlink out of the root.
func (l *Layer) readStore(root Root) ([]os.DirEntry, error) {
	if ref := l.rootTrust(root); ref != nil {
		return nil, ref
	}
	if storeOutside(root) {
		return nil, errStoreOutside
	}
	return l.readDir(readcommon.StateDir(root.Path))
}

// storeOutside reports a bundle home that exists but resolves outside the
// served root, so every name addressed through it refuses typed instead of
// reading as not found. An absent home is not outside: it serves nothing.
// Threat model: committed symlinks are refused here; one swapped in after
// this check needs a live local writer who can already read the target.
func storeOutside(root Root) bool {
	state := readcommon.StateDir(root.Path)
	if _, err := os.Lstat(filepath.FromSlash(state)); err != nil {
		return false
	}
	return !insideRoot(root.Path, state)
}

// compose runs the report service with the offline posture the spec fixes.
func (l *Layer) compose(
	ctx context.Context, root Root, bundle, dir string, flags *reportcore.Flags,
) (*reportcore.Response, *core.RefusalError) {
	read := core.ReadRequest{
		Runtime:  l.runtimeFor(),
		Repo:     bundleRepo(dir),
		Pr:       bundle,
		RepoRoot: root.Path,
	}
	req := &reportcore.Request{
		ReadRequest:  read,
		Flags:        *flags,
		OverridesDir: filepath.Join(root.Path, config.VerdictDir, "overrides"),
	}
	return reportcore.Run(ctx, req)
}

// inboxFlags compose one inbox row: every status and kind, the offline live
// posture, and the cost rollup.
func inboxFlags() reportcore.Flags {
	return reportcore.Flags{Status: "all", Kind: "all", Live: "skip", Cost: true}
}

// detailFlags compose one detail: the inbox flags plus the requested tier.
func (l *Layer) detailFlags() reportcore.Flags {
	flags := inboxFlags()
	flags.Check = l.check
	return flags
}

// errRow builds one tolerated failure row.
func errRow(root Root, bundle, code, message string) ErrRow {
	return ErrRow{Root: root.ID, Bundle: bundle, Code: code, Message: message}
}

// listBundles reads one root's state directory: sorted directory names that
// are addressable bundle slugs, truncated at the bundle cap. An absent home is
// empty; a file sitting at the store path and a home that will not list are
// each one corrupt-store row naming it. The directory test comes from Stat
// rather than ReadDir because Windows reports a regular file opened as a
// directory as [fs.ErrNotExist], which would read a file sitting at the store
// path as an empty root.
func (l *Layer) listBundles(root Root) ([]string, bool, []ErrRow) {
	state := readcommon.StateDir(root.Path)
	info, err := l.stat(state)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil || info == nil {
		return nil, false, corruptRoot(root, readcommon.UnreadableStore(state).Error())
	}
	if !info.IsDir() {
		return nil, false, corruptRoot(root, readcommon.NotADirectory(state).Error())
	}
	entries, err := l.readStore(root)
	if ref, ok := errors.AsType[*core.RefusalError](err); ok {
		return nil, false, []ErrRow{errRow(root, "", ref.Code, ref.Message)}
	}
	if errors.Is(err, errStoreOutside) {
		return nil, false, corruptRoot(root, core.Msgf("%s %v", state, err))
	}
	if err != nil {
		return nil, false, corruptRoot(root, readcommon.UnreadableStore(state).Error())
	}
	names, truncated := l.capBundles(bundleNames(root, entries))
	return names, truncated, nil
}

// corruptRoot reports one root whose bundle home will not list.
func corruptRoot(root Root, message string) []ErrRow {
	return []ErrRow{errRow(root, "", "corrupt-store", message)}
}

// bundleNames keeps the addressable bundle directories in readdir order,
// asking the shared guard the same question every verb asks.
func bundleNames(root Root, entries []os.DirEntry) []string {
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if _, ref := config.BundleDir(root.Path, entry.Name()); ref != nil {
			continue
		}
		names = append(names, entry.Name())
	}
	return names
}

// capBundles applies the bundle cap and reports whether it truncated.
func (l *Layer) capBundles(names []string) ([]string, bool) {
	if len(names) <= l.maxBundles {
		return names, false
	}
	return names[:l.maxBundles], true
}

// bundleRepo names the repository a bundle belongs to. The parsing lives in
// readcommon so every surface folds a review URL the same way.
func bundleRepo(dir string) string {
	return readcommon.BundleProject(dir)
}

// numericPr reads a bundle name as the envelope's numeric pr, null when the
// name is not a number (a local or corpus slug).
func numericPr(bundle string) any {
	if n, err := strconv.Atoi(bundle); err == nil && n >= 0 {
		return n
	}
	return nil
}

// bundleDir is the root-relative bundle path a row and report carry.
func bundleDir(bundle string) string {
	return filepath.ToSlash(filepath.Join(config.VerdictDir, config.StateDirName, bundle))
}

// postModel reads the agent model triple's model name from post.json, null
// when the receipt is absent or carries none.
func postModel(dir string) any {
	record := readcommon.PostRecord(dir)
	if record == nil {
		return nil
	}
	if model, ok := record["model"].(string); ok && model != "" {
		return model
	}
	return nil
}

// nullableString renders a nullable string field.
func nullableString(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}

// normalizeReportData renders report data and makes dir root-relative: the
// CLI run from the repository root prints the same path, so the served data
// stays byte-identical.
func normalizeReportData(root string, data *core.ReportData) *jq.Obj {
	wire := data.Wire()
	normalizeRootPath(root, wire, "dir")
	if baseline, ok := fieldOf(wire, "compare", "baseline"); ok {
		normalizeRootPath(root, baseline, "dir")
	}
	return wire
}

// fieldOf walks a nested comparison object down a key path, reporting the
// final object when every step is one.
func fieldOf(obj *jq.Obj, keys ...string) (*jq.Obj, bool) {
	current := obj
	for _, key := range keys {
		value, ok := current.Get(key)
		if !ok {
			return nil, false
		}
		next, ok := value.(*jq.Obj)
		if !ok || next == nil {
			return nil, false
		}
		current = next
	}
	return current, true
}

// normalizeRootPath rewrites one object's path field to root-relative form
// when it lives under root, so a served run from another directory prints the
// same spelling a CLI run from the root does.
func normalizeRootPath(root string, obj *jq.Obj, key string) {
	value, ok := obj.Get(key)
	if !ok {
		return
	}
	text, ok := value.(string)
	if !ok {
		return
	}
	rel, err := filepath.Rel(root, filepath.FromSlash(text))
	if err != nil || rel == "." || rel == parentDir || strings.HasPrefix(rel, parentDir+string(filepath.Separator)) {
		return
	}
	obj.Set(key, filepath.ToSlash(rel))
}

// sourceWire renders one source in the published key order.
func sourceWire(source Source) *jq.Obj {
	return jq.NewObj(
		"root", source.Root,
		"bundle", source.Bundle,
		"path", source.Path,
		"sha256", source.SHA256,
		"bytes", source.Bytes,
	)
}

// sourcesWire renders sources in the published array shape.
func sourcesWire(sources []Source) []any {
	out := make([]any, 0, len(sources))
	for _, source := range sources {
		out = append(out, sourceWire(source))
	}
	return out
}

// errorsWire renders tolerated failures in the published array shape.
func errorsWire(rows []ErrRow) []any {
	out := make([]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, jq.NewObj(
			"root", row.Root,
			"bundle", row.Bundle,
			"code", row.Code,
			"message", row.Message,
		))
	}
	return out
}

func mergeSources(left, right []Source) []Source {
	type sourceIdentity struct {
		root, bundle, path string
	}
	seen := make(map[sourceIdentity]bool, len(left)+len(right))
	out := make([]Source, 0, len(left)+len(right))
	for _, source := range append(append([]Source{}, left...), right...) {
		key := sourceIdentity{root: source.Root, bundle: source.Bundle, path: source.Path}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, source)
	}
	slices.SortFunc(out, func(a, b Source) int {
		if order := strings.Compare(a.Root, b.Root); order != 0 {
			return order
		}
		if order := strings.Compare(a.Bundle, b.Bundle); order != 0 {
			return order
		}
		return strings.Compare(a.Path, b.Path)
	})
	return out
}

// threadView reads one bundle's thread feed. A missing feed is absence, not
// an error; an unreadable or wrong-version feed is a tolerated error row.
func (l *Layer) threadView(root Root, bundle, dir string) (any, *ErrRow) {
	feedPath := dir + slashSep + threadscore.KeyThreadsJSON
	info, err := os.Lstat(feedPath)
	if err != nil || !info.Mode().IsRegular() {
		return nil, nil
	}
	if l.beforeThreadRead != nil {
		l.beforeThreadRead(feedPath)
	}
	feed, err := threadscore.ReadFile(feedPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		row := errRow(root, bundle, "corrupt-store", err.Error())
		return nil, &row
	}
	return feed.Wire(), nil
}

// artifactNames is the bundle inventory the evidence ledger reports, in the
// order a reader expects: the store first, then the receipts, then the raw
// inputs.
var artifactNames = []string{
	"findings.json",
	"PR.json",
	"source.json",
	"post.json",
	"record.json",
	"patch.json",
	"panel",
	"budget.json",
	"cost.json",
	"controls.json",
	"run.json",
	"threads.json",
	"review.json",
	"full.diff",
	"chunks/manifest.json",
}

// artifacts renders the ledger: every inventoried name with its presence and,
// when present, the hash and size the source list already carries.
func artifacts(bundle string, sources []Source) []any {
	byPath := make(map[string]Source, len(sources))
	for _, source := range sources {
		byPath[source.Path] = source
	}
	out := make([]any, 0, len(artifactNames))
	for _, name := range artifactNames {
		rel := path.Join(bundleDir(bundle), name)
		source, present := byPath[rel]
		var digest, size any
		if present {
			digest = source.SHA256
			size = source.Bytes
		}
		out = append(out, jq.NewObj(
			"path", filepath.ToSlash(name),
			"present", present,
			"sha256", digest,
			"bytes", size,
		))
	}
	return out
}

// digestBytes hashes one capped read. It never allocates a second copy of the
// bytes: the hash is the only thing a Source keeps.
func digestBytes(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
