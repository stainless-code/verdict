package config

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/storepath"
)

// State layout: the `.verdict` directory itself is never ignored. Only
// `/state/` is ignored through the nested file, so review state stays
// local while every control stays trackable. Legacy `.review/` is
// untouched: no migration, no rewrite, no shim.
const (
	// VerdictDir is the repository configuration directory at the Git root.
	VerdictDir = ".verdict"
	// ConfigPath is the one tracked typed configuration, at the Git root.
	ConfigPath = ".verdict/config.json"
	// KBPath is the tracked shared knowledge corpus beside the config.
	KBPath = ".verdict/kb.jsonl"
	// LearningsPath is the tracked shared heading memory.
	LearningsPath = ".verdict/learnings.md"
	// OverridesDir is the tracked shared override fragments directory.
	OverridesDir = ".verdict/overrides"
	// GitignorePath carries the tracked-shape `/state/`, `/backtest/`,
	// `/index/`, and lock-file lines.
	GitignorePath = ".verdict/.gitignore"
	// StateDirName is the ignored local review state directory.
	StateDirName = "state"
	// LoopDirName is the ignored directory of loop's receipts.
	LoopDirName = "loop"
	// StateGitignorePath pins a second ignore layer inside the state
	// directory: even a parent negation that names a generated file
	// cannot re-admit it, because the deeper `*` decides last.
	StateGitignorePath    = ".verdict/state/.gitignore"
	gitignoreStateLine    = "/state/\n"
	gitignoreBacktestLine = "/backtest/\n"
	gitignoreIndexLine    = "/index/\n"
	gitignoreIncidentLock = "incidents.jsonl.lock\n"
	gitignoreKBLock       = "kb.jsonl.lock\n"
	gitignoreRevertLock   = "reverts.jsonl.lock\n"
	stateDirPerm          = 0o755
)

type stateError struct {
	cause    error
	msg      string
	code     string
	operator bool
}

// Error implements error.
func (e *stateError) Error() string { return e.msg }

// Refusal maps an operator-caused state failure to the typed bad-config
// refusal; local failures map to nil so the caller wraps them with its
// own verb code.
func (e *stateError) Refusal() *core.RefusalError {
	if e == nil || !e.operator {
		return nil
	}
	code := CodeBadConfig
	if e.code != "" {
		code = e.code
	}
	return &core.RefusalError{Code: code, Message: core.Msgf("%s", e.msg)}
}

// Unwrap exposes the cause to [errors.Is]/[errors.As].
func (e *stateError) Unwrap() error { return e.cause }

// RefusalOf maps a layout failure to the operator refusal it carries, or nil
// when the failure is local and the caller owns the sentence. A caller that
// receives a wrapped layout error maps it here before adding its own prefix, so
// the operator reads one path and one fix.
func RefusalOf(err error) *core.RefusalError {
	var serr *stateError
	if !errors.As(err, &serr) {
		return nil
	}
	return serr.Refusal()
}

// Layout resolves the state paths under one repository root.
type Layout struct {
	Root string
}

// NewLayout builds the layout for root, defaulting empty root to the
// working directory.
func NewLayout(root string) Layout {
	if root == "" {
		root = "."
	}
	return Layout{Root: root}
}

// VerdictDir returns the configuration directory path.
func (l Layout) VerdictDir() string { return filepath.Join(l.Root, VerdictDir) }

// ConfigFile returns the tracked configuration path.
func (l Layout) ConfigFile() string { return filepath.Join(l.Root, ConfigPath) }

// StateDir returns the ignored local state directory path.
func (l Layout) StateDir() string {
	return filepath.Join(l.Root, VerdictDir, StateDirName)
}

// GitignoreFile returns the nested ignore file path.
func (l Layout) GitignoreFile() string { return filepath.Join(l.Root, GitignorePath) }

const msgBundleName = "bundle name must be one path element (a PR number or fetch-local name), not a path"

const (
	minControlByte = 0x20
	maxControlByte = 0x7f
)

// BundleDir joins one bundle name under root's bundle home. It refuses a name
// that is not exactly one path element, so no verb reads or writes outside the
// bundle home however its positional was spelled.
func BundleDir(root, name string) (string, *core.RefusalError) {
	if !validBundleName(name) {
		return "", &core.RefusalError{Code: CodeBadBundleName, Message: msgBundleName}
	}
	return filepath.Join(ifEmpty(root), VerdictDir, StateDirName, name), nil
}

func validBundleName(name string) bool {
	if !filepath.IsLocal(name) || strings.ContainsAny(name, `/\`) {
		return false
	}
	return !rereadAsAnotherPath(name) && printableName(name)
}

func rereadAsAnotherPath(name string) bool {
	return strings.ContainsRune(name, ':') || strings.HasSuffix(name, ".") ||
		strings.HasSuffix(name, " ") || reservedBundleName(name)
}

func printableName(name string) bool {
	for i := range len(name) {
		if name[i] < minControlByte || name[i] == maxControlByte {
			return false
		}
	}
	return true
}

const (
	devicePrefixCOM = "COM"
	devicePrefixLPT = "LPT"
)

// reservedBundleName reports whether name is a DOS device name, which Windows
// resolves in every directory and before any extension: `NUL` and `nul.txt`
// both name the device.
func reservedBundleName(name string) bool {
	stem, _, _ := strings.Cut(strings.ToUpper(name), ".")
	switch stem {
	case "CON", "PRN", "AUX", "NUL":
		return true
	}
	if len(stem) != len(devicePrefixCOM)+1 {
		return false
	}
	prefix, digit := stem[:len(devicePrefixCOM)], stem[len(devicePrefixCOM)]
	return (prefix == devicePrefixCOM || prefix == devicePrefixLPT) && digit >= '1' && digit <= '9'
}

// EnsureStateHome creates the managed `.verdict` directory and nothing else.
// A store's lock file lives inside that home, so a writer takes the home before
// the lock that serializes the ignore contract below: the contract cannot be
// written under a lock whose own file the contract is what keeps untracked.
func (l Layout) EnsureStateHome() *stateError {
	_, serr := l.managedRoot()
	return serr
}

func (l Layout) managedRoot() (string, *stateError) {
	root, serr := confineRoot(l.Root)
	if serr != nil {
		return "", serr
	}
	if serr := ensureManagedDir(root, VerdictDir); serr != nil {
		return "", serr
	}
	return root, nil
}

// GeneratedGitignore is the ignore file EnsureStateIgnore writes into a
// checkout that has none.
const GeneratedGitignore = gitignoreStateLine + gitignoreBacktestLine +
	gitignoreIndexLine + gitignoreIncidentLock + gitignoreKBLock + gitignoreRevertLock

// EnsureStateIgnore creates the `.verdict` directory and its `.gitignore`
// with the `/state/`, `/backtest/`, `/index/`, and lock-file lines before any
// generated file is written, so review state, mined artifacts, the local
// index, and the lock files of the tracked stores are never tracked. It never
// runs on reads: validation, explanation, and preview paths must not create
// files, shared or local. An existing ignore file is preserved, gaining each
// line only when missing, and is never rewritten when every line is present; a
// negation that re-admits `state` refuses loudly naming the line instead of
// being silently honored.
func (l Layout) EnsureStateIgnore() *stateError {
	root, serr := l.managedRoot()
	if serr != nil {
		return serr
	}
	ignorePath, serr := confineJoin(root, GitignorePath)
	if serr != nil {
		return serr
	}
	if serr := refuseSymlinkLeaf(ignorePath, GitignorePath); serr != nil {
		return serr
	}
	return ensureStateLine(ignorePath)
}

func ensureStateLine(ignorePath string) *stateError {
	raw, err := atomic.ReadFileRetry(ignorePath)
	if errors.Is(err, os.ErrNotExist) {
		if werr := atomic.WriteFile(ignorePath, []byte(GeneratedGitignore)); werr != nil {
			return &stateError{msg: "could not write " + ignorePath, cause: werr}
		}
		return nil
	}
	if err != nil {
		return &stateError{msg: "could not read " + ignorePath, cause: err}
	}
	if line, bad := conflictingStateNegation(string(raw)); bad {
		return &stateError{msg: ignorePath + " negates the state ignore with " + line + ": remove the negation", operator: true}
	}
	return writeIgnoreLines(ignorePath, raw)
}

func writeIgnoreLines(ignorePath string, raw []byte) *stateError {
	var err error
	for _, want := range []string{
		gitignoreStateLine, gitignoreBacktestLine, gitignoreIndexLine,
		gitignoreIncidentLock, gitignoreKBLock,
	} {
		if raw, err = ensureIgnoreLine(ignorePath, raw, want); err != nil {
			return &stateError{msg: "could not write " + ignorePath, cause: err}
		}
	}
	return nil
}

func ensureIgnoreLine(ignorePath string, raw []byte, want string) ([]byte, error) {
	if hasIgnoreLine(string(raw), want) {
		return raw, nil
	}
	if len(raw) > 0 && raw[len(raw)-1] != '\n' {
		raw = append(raw, '\n')
	}
	raw = append(raw, want...)
	if err := atomic.WriteFile(ignorePath, raw); err != nil {
		return nil, err
	}
	return raw, nil
}

func bundleDirPath(name string) string { return filepath.Join(VerdictDir, StateDirName, name) }

// RefuseBundleSymlink refuses a bundle directory that is already a symlink and
// creates nothing: a write through the link lands in its target, which is
// outside the bundle home even when it resolves inside the repository. name is
// a bundle name, the last element of the path BundleDir returns.
func (l Layout) RefuseBundleSymlink(name string) *stateError {
	root, serr := confineRoot(l.Root)
	if serr != nil {
		return serr
	}
	_, serr = anchoredManagedPath(root, bundleDirPath(name))
	return serr
}

// EnsureBundleDir creates one bundle's directory under the state home after
// the same refusal: no bundle write follows a symlinked leaf.
func (l Layout) EnsureBundleDir(name string) *stateError {
	root, serr := confineRoot(l.Root)
	if serr != nil {
		return serr
	}
	return ensureManagedDir(root, bundleDirPath(name))
}

// CreateBundleDir creates one bundle's leaf directory under the state home
// and reports whether this call created it. The create is exclusive
// (os.Mkdir), so two runs racing on one name never both own it: only the
// run whose Mkdir succeeded may later remove it. An existing leaf is kept
// and re-checked, so one swapped for a symlink still refuses.
func (l Layout) CreateBundleDir(name string) (bool, *stateError) {
	root, serr := confineRoot(l.Root)
	if serr != nil {
		return false, serr
	}
	rel := bundleDirPath(name)
	full, serr := anchoredManagedPath(root, rel)
	if serr != nil {
		return false, serr
	}
	if err := storepath.MkdirAll(filepath.Dir(full), stateDirPerm); err != nil {
		return false, &stateError{msg: "could not create " + filepath.Dir(full), cause: err}
	}
	err := storepath.Mkdir(full, stateDirPerm)
	if err == nil {
		return true, nil
	}
	if !errors.Is(err, fs.ErrExist) {
		return false, &stateError{msg: "could not create " + full, cause: err}
	}
	return false, refuseSymlinkLeaf(full, rel)
}

// RemoveBundleDir removes one bundle directory a refused run created. The
// removal runs through an [os.Root] anchored at the state home and refuses a
// symlinked leaf, so a link planted after the create never redirects it
// outside the bundle home.
func (l Layout) RemoveBundleDir(name string) *stateError {
	state, serr := l.openStateRoot()
	if serr != nil {
		return serr
	}
	defer state.Close()
	return removeLeaf(state, name)
}

func (l Layout) openStateRoot() (*os.Root, *stateError) {
	root, serr := confineRoot(l.Root)
	if serr != nil {
		return nil, serr
	}
	stateRel := filepath.Join(VerdictDir, StateDirName)
	if _, serr := anchoredManagedPath(root, stateRel); serr != nil {
		return nil, serr
	}
	repo, err := os.OpenRoot(root)
	if err != nil {
		return nil, &stateError{msg: "could not open " + root, cause: err}
	}
	defer repo.Close()
	state, err := repo.OpenRoot(stateRel)
	if err != nil {
		return nil, &stateError{msg: "could not open " + stateRel, cause: err}
	}
	return state, nil
}

func removeLeaf(state *os.Root, name string) *stateError {
	info, err := state.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return &stateError{msg: "could not inspect " + bundleDirPath(name), cause: err}
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return &stateError{msg: bundleDirPath(name) + " is a symlink: refusing to remove through it", operator: true}
	}
	if err := state.RemoveAll(name); err != nil {
		return &stateError{msg: "could not remove " + bundleDirPath(name), cause: err}
	}
	return nil
}

func ensureManagedDir(root, name string) *stateError {
	full, serr := anchoredManagedPath(root, name)
	if serr != nil {
		return serr
	}
	if err := storepath.MkdirAll(full, stateDirPerm); err != nil {
		return &stateError{msg: "could not create " + full, cause: err}
	}
	return nil
}

func anchoredManagedPath(root, name string) (string, *stateError) {
	full := filepath.Join(root, name)
	for component := full; len(component) > len(root); component = filepath.Dir(component) {
		rel := strings.TrimPrefix(component, root+string(filepath.Separator))
		if serr := refuseSymlinkLeaf(component, rel); serr != nil {
			return "", serr
		}
	}
	return confineJoin(root, name)
}

// EnsureStateDir creates the ignored local state directory with its
// second ignore layer, after EnsureStateIgnore. The nested `*` keeps
// every generated state file local even against parent negations that
// name generated files. The layer file is generated-local, so a
// divergent one is rewritten rather than merged.
func (l Layout) EnsureStateDir() *stateError {
	root, serr := confineRoot(l.Root)
	if serr != nil {
		return serr
	}
	if serr := ensureManagedDir(root, VerdictDir); serr != nil {
		return serr
	}
	return ensureLocalDir(root, StateDirName)
}

// EnsureLoopDir creates the folder of loop's receipts. It has only the ignore
// layer of its own: a line in the shared file would change it in every
// repository that has one.
func (l Layout) EnsureLoopDir() error {
	root, serr := confineRoot(l.Root)
	if serr == nil {
		serr = ensureManagedDir(root, VerdictDir)
	}
	if serr == nil {
		serr = ensureLocalDir(root, LoopDirName)
	}
	if serr != nil {
		return serr
	}
	return nil
}

func ensureLocalDir(root, name string) *stateError {
	dir := filepath.Join(VerdictDir, name)
	if serr := ensureManagedDir(root, dir); serr != nil {
		return serr
	}
	ignore := filepath.Join(dir, ".gitignore")
	layer, serr := confineJoin(root, ignore)
	if serr != nil {
		return serr
	}
	if serr := refuseSymlinkLeaf(layer, ignore); serr != nil {
		return serr
	}
	return ensureLayer(layer, "# generated by verdict: everything under "+name+"/ stays local\n*\n")
}

func ensureLayer(layer, body string) *stateError {
	raw, err := os.ReadFile(layer)
	if err == nil && string(raw) == body {
		return nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return &stateError{msg: "could not read " + layer, cause: err}
	}
	if werr := atomic.WriteFile(layer, []byte(body)); werr != nil {
		return &stateError{msg: "could not write " + layer, cause: werr}
	}
	return nil
}

func confineRoot(root string) (string, *stateError) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", &stateError{msg: "could not resolve repository root " + root, cause: err}
	}
	resolvedRoot, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", &stateError{msg: "could not resolve repository root " + root, cause: err}
	}
	return resolvedRoot, nil
}

func confineJoin(root, name string) (string, *stateError) {
	full := filepath.Join(root, name)
	prefix, rest, serr := existingPrefix(name, full)
	if serr != nil {
		return "", serr
	}
	if serr := checkAnchored(root, prefix, name, rest); serr != nil {
		return "", serr
	}
	return full, nil
}

func existingPrefix(name, full string) (string, []string, *stateError) {
	prefix := full
	var rest []string
	for {
		_, err := os.Lstat(prefix)
		if err == nil {
			return prefix, rest, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", nil, &stateError{msg: "could not inspect " + name, cause: err}
		}
		parent := filepath.Dir(prefix)
		if parent == prefix {
			return "", nil, &stateError{msg: "could not resolve " + name}
		}
		rest = append(rest, filepath.Base(prefix))
		prefix = parent
	}
}

func checkAnchored(root, prefix, name string, rest []string) *stateError {
	resolved, err := filepath.EvalSymlinks(prefix)
	if err != nil {
		return &stateError{msg: "could not resolve " + name, cause: err}
	}
	anchored := resolved
	for _, r := range slices.Backward(rest) {
		anchored = filepath.Join(anchored, r)
	}
	rel, err := filepath.Rel(root, anchored)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return &stateError{msg: "refuses to write outside the repository: " + name, operator: true}
	}
	return nil
}

func refuseSymlinkLeaf(full, name string) *stateError {
	info, err := os.Lstat(full)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return &stateError{msg: "could not inspect " + name, cause: err}
	}
	if storepath.IsLink(info.Mode()) {
		return &stateError{msg: storepath.Linked(name).Error(), operator: true}
	}
	return nil
}

func conflictingStateNegation(raw string) (string, bool) {
	for _, line := range splitIgnoreLines(raw) {
		if isStateNegation(line) {
			return line, true
		}
	}
	return "", false
}

func trimDepthPrefixes(pattern string) string {
	for strings.HasPrefix(pattern, "**/") {
		pattern = strings.TrimPrefix(pattern, "**/")
	}
	return pattern
}

func isStateNegation(line string) bool {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "!") {
		return false
	}
	pattern := strings.TrimSpace(strings.TrimPrefix(trimmed, "!"))
	pattern = strings.Trim(pattern, "/")
	pattern = trimDepthPrefixes(pattern)
	if pattern == "" {
		return false
	}
	if pattern == "**" {
		return true
	}
	if !strings.Contains(pattern, ignoreSeparator) {
		matched, err := path.Match(pattern, StateDirName)
		return err == nil && matched
	}
	if strings.HasPrefix(pattern, StateDirName+ignoreSeparator) {
		return true
	}
	matched, err := path.Match(pattern, StateDirName)
	return err == nil && matched
}

const ignoreSeparator = "/"

func hasIgnoreLine(raw, want string) bool {
	trimmed := strings.Trim(strings.TrimSpace(want), ignoreSeparator)
	for _, line := range splitIgnoreLines(raw) {
		if strings.Trim(line, ignoreSeparator) == trimmed {
			return true
		}
	}
	return false
}

func splitIgnoreLines(raw string) []string {
	var out []string
	start := 0
	for i := 0; i <= len(raw); i++ {
		if i == len(raw) || raw[i] == '\n' {
			line := raw[start:i]
			line = trimRight(line)
			out = append(out, line)
			start = i + 1
		}
	}
	return out
}

func trimRight(s string) string {
	for len(s) > 0 && (s[len(s)-1] == ' ' || s[len(s)-1] == '\t' || s[len(s)-1] == '\r') {
		s = s[:len(s)-1]
	}
	return s
}
