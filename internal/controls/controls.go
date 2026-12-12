// Package controls snapshots the review control files at the PR base commit
// (`git show <base>:<path>` through [core.Commander], or the GitHub contents
// API when the checkout cannot supply the base) into a bundle; the one
// opt-out reads the worktree and is stamped in controls.json. post/record
// re-hash the snapshot and refuse when it is stale or missing. The inventory
// is the typed configuration plus its tracked shared support files; legacy
// `.review/` knobs are never read under any name.
package controls

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/storepath"
)

// Snapshot locations, caps (a control file is never truncated), refusal
// codes, and policies.
const (
	DirName       = "controls"
	FileName      = "controls.json"
	schemaVersion = "1"
	MaxFileBytes  = 256 << 10
	MaxTotalBytes = 1 << 20

	// CodeUnavailable: no or invalid snapshot, or the base object is not
	// reachable locally.
	CodeUnavailable = "controls-unavailable"

	// CodeCanceled names an interrupted controls read: a stopped context is the
	// operator's cancel, never an absent or unreadable repository layer.
	CodeCanceled = "canceled"
	// CodeStale: the snapshot base or a used-file hash does not match.
	CodeStale = "controls-stale"
	// CodeTooLarge: a control file exceeds its cap.
	CodeTooLarge = "controls-too-large"

	// PolicyBase is the default; PolicyHead is the recorded opt-out.
	PolicyBase = "base"
	PolicyHead = "head"

	statusUsed    = "used"
	statusMissing = "missing"
	dirPerm       = 0o755
)

// VerdictDir prefixes every typed control path at the Git root, and
// Inventory is the closed control set: the one typed configuration plus
// the tracked shared support files that ride beside it. The snapshot sheds
// this prefix, so control "config.json" is the tracked ".verdict/config.json".
const VerdictDir = ".verdict"

// PacksPrefix is the repo pack tree's tracked root. Every regular file under
// it is a control: the pack a PR is reviewed by is read at the PR base, never
// from the head. LockPath rides beside it as a fixed control.
const PacksPrefix = VerdictDir + "/packs"

// LockPath is the repo layer's pin file, in the fixed inventory.
const LockPath = VerdictDir + "/verdict.lock"

// VerifyEnvPath is the repo layer's verify child-environment opt-in list,
// resolved at the PR base with the rest of the inventory.
const VerifyEnvPath = VerdictDir + "/verify-env"

// RecipesPath is the declared review pipelines document a run resolves by
// name at the PR base, never from the head.
const RecipesPath = VerdictDir + "/recipes.json"

const (
	packSep           = "/"
	controlPrefix     = "control "
	localBundlePrefix = "local-"
	sourceRecordCap   = 64 << 10
)

// Inventory is the closed control set (v1); new controls add rows.
var Inventory = []string{
	VerdictDir + "/ignore",
	".gitattributes",
	VerdictDir + "/config.json",
	VerdictDir + "/kb.jsonl",
	VerdictDir + "/learnings.md",
	VerdictDir + "/overrides/preamble.md",
	VerdictDir + "/overrides/footer-order.md",
	VerdictDir + "/overrides/walkthrough-threshold.md",
	VerdictDir + "/overrides/attribution.md",
	VerifyEnvPath,
	LockPath,
	RecipesPath,
}

func snapshotRel(path string) string { return strings.TrimPrefix(path, VerdictDir+"/") }

// Request is one control resolution.
//
//nolint:govet // named request fields stay in call-site order
type Request struct {
	BundleDir      string
	BaseSHA        string
	Repo           string
	Root           string
	Env            map[string]string
	AllowHead      bool
	AllowEmptyBase bool
	Optional       bool
}

// Snapshot is one resolved control set plus its on-disk location and the
// concrete inventory (fixed paths plus the pack files found at base).
type Snapshot struct {
	Dir       string
	File      core.ControlsFile
	Inventory []string
}

// Resolve reads every inventory path from the PR base commit (or the
// worktree under the explicit opt-out) and writes the snapshot plus
// controls.json. It never falls back to the head on the default path.
func Resolve(ctx context.Context, cmd core.Commander, req *Request) (*Snapshot, *core.RefusalError) {
	snap := &Snapshot{Dir: filepath.Join(req.BundleDir, DirName), File: core.ControlsFile{
		SchemaVersion: schemaVersion, Policy: PolicyBase, BaseSHA: req.BaseSHA, SHA: req.BaseSHA,
	}}
	var contents map[string][]byte
	var ref *core.RefusalError
	switch {
	case req.AllowHead:
		snap.File.Policy, snap.File.SHA = PolicyHead, ""
		contents, ref = readWorktree(req.Root)
	case req.AllowEmptyBase && req.BaseSHA == "":
		contents = map[string][]byte{}
	default:
		contents, ref = readBase(ctx, cmd, req.Repo, req.Root, req.BaseSHA, req.Optional)
	}
	if ref == nil {
		snap.File.StrictInput = strictInput(req.Env)
		ref = snap.write(req.BundleDir, contents)
	}
	if ref != nil {
		return nil, ref
	}
	return snap, nil
}

func strictInput(env map[string]string) bool {
	raw, ok := env["REVIEW_STRICT_INPUT"]
	return ok && strings.TrimSpace(raw) != "" && strings.TrimSpace(raw) == "1"
}

func (s *Snapshot) write(bundleDir string, contents map[string][]byte) *core.RefusalError {
	inventory, ref := inventoryFor(contents)
	if ref != nil {
		return ref
	}
	s.Inventory = inventory
	if err := storepath.RemoveAll(s.Dir); err != nil {
		return refuse(CodeUnavailable, fmt.Sprintf("could not clear %s: %v", s.Dir, err))
	}
	for _, path := range s.Inventory {
		raw, used := contents[path]
		if ref := s.record(path, raw, used); ref != nil {
			return ref
		}
	}
	doc, err := jq.MarshalIndent(s.File, "", "  ")
	if err != nil {
		return refuse(CodeUnavailable, fmt.Sprintf("could not encode %s: %v", FileName, err))
	}
	return writeAt(filepath.Join(bundleDir, FileName), append(doc, '\n'))
}

func (s *Snapshot) record(path string, raw []byte, used bool) *core.RefusalError {
	entry := core.ControlsFileEntry{Path: path, Status: statusMissing}
	if used {
		entry = core.ControlsFileEntry{Path: path, Status: statusUsed, Bytes: int64(len(raw)), SHA256: hash(raw)}
		if ref := writeAt(filepath.Join(s.Dir, filepath.FromSlash(snapshotRel(path))), raw); ref != nil {
			return ref
		}
	}
	s.File.Files = append(s.File.Files, entry)
	return nil
}

func inventoryFor(contents map[string][]byte) ([]string, *core.RefusalError) {
	paths := append([]string{}, Inventory...)
	var packs []string
	for path := range contents {
		switch {
		case slices.Contains(Inventory, path):
		case validPackRel(path):
			packs = append(packs, path)
		default:
			return nil, refuse(CodeUnavailable, controlPrefix+path+
				" is not a path the snapshot can carry — rename it at base")
		}
	}
	slices.Sort(packs)
	return append(paths, packs...), nil
}

func validPackRel(rel string) bool {
	tail, ok := strings.CutPrefix(rel, PacksPrefix+packSep)
	if !ok || tail == "" || strings.ContainsAny(tail, `\:`) {
		return false
	}
	for segment := range strings.SplitSeq(tail, packSep) {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

func writeAt(dest string, raw []byte) *core.RefusalError {
	err := storepath.MkdirAll(filepath.Dir(dest), dirPerm)
	if err == nil {
		err = atomic.WriteFile(dest, raw)
	}
	if err != nil {
		return refuse(CodeUnavailable, fmt.Sprintf("could not write %s: %v", dest, err))
	}
	return nil
}

// Gate loads a bundle's controls.json and verifies it against the bundle's
// base commit and the bytes on disk; drift is a typed refusal.
func Gate(bundleDir, bundleBase string) (*Snapshot, *core.RefusalError) {
	s, ref := readControls(bundleDir)
	if ref != nil {
		return nil, ref
	}
	if ref := s.verify(bundleBase); ref != nil {
		return nil, ref
	}
	return s, nil
}

// GateRecorded loads a bundle's controls.json and re-hashes the snapshot
// against the base the file records. Read-only verbs (config preview,
// explanation) use it when they hold no bundle base of their own: the
// hashes still prove the captured bytes are unchanged.
func GateRecorded(bundleDir string) (*Snapshot, *core.RefusalError) {
	s, ref := readControls(bundleDir)
	if ref != nil {
		return nil, ref
	}
	if ref := s.verify(s.File.BaseSHA); ref != nil {
		return nil, ref
	}
	return s, nil
}

// GateRecordedPath loads a bundle's controls.json and re-hashes one named
// control row against the base the file records. A verb that reads one control
// refuses only for that control: absence (no controls.json, no row, a missing
// row) is found=false, and an unrelated control edited after the fetch never
// decides this read.
func GateRecordedPath(bundleDir, path string) (*Snapshot, bool, *core.RefusalError) {
	s, ref := readControlsIfPresent(bundleDir)
	if ref != nil || s == nil {
		return nil, false, ref
	}
	if ref := s.verifyBase(s.File.BaseSHA); ref != nil {
		return nil, false, ref
	}
	entry := s.Entry(path)
	if entry == nil || entry.Status != statusUsed {
		return s, false, nil
	}
	if s.drifted(*entry) {
		return nil, false, staleFile(entry.Path)
	}
	return s, true, nil
}

const msgNoControls = "bundle has no valid controls.json — re-fetch it (fetch resolves controls at the PR base)"

func readControlsIfPresent(bundleDir string) (*Snapshot, *core.RefusalError) {
	raw, err := jq.CappedFile(filepath.Join(bundleDir, FileName), MaxTotalBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, refuse(CodeUnavailable, msgNoControls)
	}
	file, ref := parseControls(raw)
	if ref != nil {
		return nil, ref
	}
	return &Snapshot{Dir: filepath.Join(bundleDir, DirName), File: *file}, nil
}

func readControls(bundleDir string) (*Snapshot, *core.RefusalError) {
	s, ref := readControlsIfPresent(bundleDir)
	if ref != nil {
		return nil, ref
	}
	if s == nil {
		return nil, refuse(CodeUnavailable, msgNoControls)
	}
	return s, nil
}

func parseControls(raw []byte) (*core.ControlsFile, *core.RefusalError) {
	file := &core.ControlsFile{}
	if json.Unmarshal(raw, file) != nil || file.SchemaVersion != schemaVersion ||
		(file.Policy != PolicyBase && file.Policy != PolicyHead) {
		return nil, refuse(CodeUnavailable, msgNoControls)
	}
	return file, nil
}

// Entry finds one inventory row in the snapshot by its tracked path,
// including rows recorded missing.
func (s *Snapshot) Entry(rel string) *core.ControlsFileEntry {
	if s == nil {
		return nil
	}
	for i := range s.File.Files {
		if s.File.Files[i].Path == rel {
			return &s.File.Files[i]
		}
	}
	return nil
}

func (s *Snapshot) verify(bundleBase string) *core.RefusalError {
	if ref := s.verifyBase(bundleBase); ref != nil {
		return ref
	}
	for _, e := range s.File.Files {
		if s.drifted(e) {
			return staleFile(e.Path)
		}
	}
	return nil
}

func (s *Snapshot) verifyBase(bundleBase string) *core.RefusalError {
	if s.headlessBase(bundleBase) {
		return nil
	}
	f := s.File
	if bundleBase == "" || f.BaseSHA != bundleBase || (f.Policy == PolicyBase && f.SHA != bundleBase) {
		return refuse(CodeStale, fmt.Sprintf("controls base %q does not match the bundle base %q — re-fetch", f.BaseSHA, bundleBase))
	}
	return nil
}

func (s *Snapshot) headlessBase(bundleBase string) bool {
	f := s.File
	if bundleBase != "" || f.BaseSHA != "" || f.SHA != "" {
		return false
	}
	if f.Policy != PolicyBase && f.Policy != PolicyHead {
		return false
	}
	bundle := filepath.Dir(s.Dir)
	if !strings.HasPrefix(filepath.Base(bundle), localBundlePrefix) {
		return false
	}
	return headlessSourceBase(filepath.Join(bundle, "source.json"))
}

func headlessSourceBase(path string) bool {
	raw, err := jq.CappedFile(path, sourceRecordCap)
	if err != nil {
		return false
	}
	var doc struct {
		BaseSHA json.RawMessage `json:"base_sha"`
		HeadSHA json.RawMessage `json:"head_sha"`
		PR      json.RawMessage `json:"pr"`
		URL     json.RawMessage `json:"url"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return false
	}
	return sourceBaseAbsent(doc.BaseSHA) && sourceFieldEmpty(doc.HeadSHA) &&
		sourceFieldEmpty(doc.PR) && sourceFieldEmpty(doc.URL)
}

func sourceBaseAbsent(raw json.RawMessage) bool {
	value := strings.TrimSpace(string(raw))
	return value == "null" || value == `""`
}

func sourceFieldEmpty(raw json.RawMessage) bool {
	value := strings.TrimSpace(string(raw))
	return value == "" || value == "null" || value == `""` || value == "0" || value == `"0"`
}

func staleFile(path string) *core.RefusalError {
	return refuse(CodeStale, fmt.Sprintf("controls snapshot file %s changed under the bundle — re-fetch the bundle", path))
}

func (s *Snapshot) drifted(e core.ControlsFileEntry) bool {
	body, ok := s.ReadFile(e.Path)
	return e.Status == statusUsed && (!ok || int64(len(body)) != e.Bytes || hash(body) != e.SHA256)
}

// Path maps an inventory path to its snapshot file, or "" when it is not a
// used control (so no other name can escape the snapshot directory).
func (s *Snapshot) Path(rel string) string {
	if s == nil || (!slices.Contains(Inventory, rel) && !validPackRel(rel)) {
		return ""
	}
	for _, e := range s.File.Files {
		if e.Path == rel && e.Status == statusUsed {
			return filepath.Join(s.Dir, filepath.FromSlash(snapshotRel(rel)))
		}
	}
	return ""
}

// Has reports whether rel is a used control in this snapshot.
func (s *Snapshot) Has(rel string) bool { return s.Path(rel) != "" }

// PackNames lists the direct pack directories the snapshot carries, sorted.
func (s *Snapshot) PackNames() []string {
	if s == nil {
		return nil
	}
	seen := map[string]bool{}
	for _, entry := range s.File.Files {
		if name := packNameOf(entry); name != "" {
			seen[name] = true
		}
	}
	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func packNameOf(entry core.ControlsFileEntry) string {
	if entry.Status != statusUsed {
		return ""
	}
	tail, ok := strings.CutPrefix(entry.Path, PacksPrefix+packSep)
	if !ok {
		return ""
	}
	name, _, nested := strings.Cut(tail, packSep)
	if !nested || strings.HasPrefix(name, ".") {
		return ""
	}
	return name
}

// ReadFile reads one used control from the snapshot, capped like its source.
func (s *Snapshot) ReadFile(rel string) ([]byte, bool) {
	path := s.Path(rel)
	if path == "" {
		return nil, false
	}
	raw, err := jq.CappedFile(path, MaxFileBytes)
	return raw, err == nil
}

// ReadUsed reads one inventory row the snapshot recorded as used, telling an
// absent control from a failed read: a row recorded missing reports ok=false
// with no refusal (the source has no such control), while a used row whose
// captured file cannot be read or has grown past its cap refuses. A caller
// enforcing a control must never read a captured but unreadable file as "the
// base declares nothing".
func (s *Snapshot) ReadUsed(rel string) ([]byte, bool, *core.RefusalError) {
	entry := s.Entry(rel)
	if entry == nil || entry.Status != statusUsed {
		return nil, false, nil
	}
	path := s.Path(rel)
	if path == "" {
		return nil, false, refuse(CodeUnavailable, controlPrefix+rel+" has no captured file in this snapshot")
	}
	raw, err := jq.CappedFile(path, MaxFileBytes)
	if err != nil {
		return nil, false, refuse(CodeUnavailable, controlPrefix+rel+" is unreadable or over its size cap")
	}
	if int64(len(raw)) != entry.Bytes || hash(raw) != entry.SHA256 {
		return nil, false, staleFile(entry.Path)
	}
	return raw, true, nil
}

// StrictInput reports the snapshot's strict_input control: warnings in the
// agent's review.json become errors, and record refuses when any remain.
func (s *Snapshot) StrictInput() bool { return s != nil && s.File.StrictInput }

// OverridesDir is the snapshot's overrides fragment directory.
func (s *Snapshot) OverridesDir() string { return filepath.Join(s.Dir, "overrides") }

// Used reports how many inventory files were materialized.
func (s *Snapshot) Used() int {
	n := 0
	for _, e := range s.File.Files {
		if e.Status == statusUsed {
			n++
		}
	}
	return n
}

func readWorktree(root string) (map[string][]byte, *core.RefusalError) {
	contents, total, ref := readWorktreeInventory(root)
	if ref != nil {
		return nil, ref
	}
	if ref := readWorktreePacks(root, contents, &total); ref != nil {
		return nil, ref
	}
	return contents, nil
}

func readWorktreeInventory(root string) (map[string][]byte, int, *core.RefusalError) {
	contents, total := map[string][]byte{}, 0
	for _, path := range Inventory {
		full := filepath.Join(root, path)
		if fi, err := os.Stat(full); err != nil || fi.IsDir() {
			continue
		}
		raw, err := jq.CappedFile(full, MaxFileBytes)
		if total += len(raw); err != nil || total > MaxTotalBytes {
			return nil, 0, refuse(CodeTooLarge, controlPrefix+path+" is unreadable or the controls are over their size caps")
		}
		contents[path] = raw
	}
	return contents, total, nil
}

func readWorktreePacks(root string, contents map[string][]byte, total *int) *core.RefusalError {
	dir := filepath.Join(root, PacksPrefix)
	if _, err := os.Lstat(dir); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return refuse(CodeUnavailable, "could not inspect "+PacksPrefix)
	}
	budget := treeBudget{root: PacksPrefix}
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, walkErr error) error {
		return readWorktreePackEntry(root, contents, total, &budget, path, entry, walkErr)
	})
	if err == nil {
		return nil
	}
	if ref, ok := errors.AsType[*core.RefusalError](err); ok {
		return ref
	}
	return refuse(CodeUnavailable, fmt.Sprintf("could not walk %s: %v", PacksPrefix, err))
}

func readWorktreePackEntry(
	root string, contents map[string][]byte, total *int, budget *treeBudget,
	path string, entry fs.DirEntry, walkErr error,
) error {
	if walkErr != nil {
		return refuse(CodeUnavailable, fmt.Sprintf("could not walk %s: %v", PacksPrefix, walkErr))
	}
	rel, relErr := filepath.Rel(root, path)
	if relErr != nil {
		return refuse(CodeUnavailable, controlPrefix+path+" is outside "+PacksPrefix)
	}
	tail, inside := strings.CutPrefix(filepath.ToSlash(rel), PacksPrefix+packSep)
	if !inside {
		return nil
	}
	if ref := budget.charge(tail, entry.IsDir()); ref != nil {
		return ref
	}
	if entry.IsDir() {
		return nil
	}
	return recordWorktreePackFile(filepath.ToSlash(rel), path, entry, contents, total)
}

func recordWorktreePackFile(rel, path string, entry fs.DirEntry, contents map[string][]byte, total *int) error {
	if !validPackRel(rel) {
		return refuse(CodeUnavailable, controlPrefix+path+" is outside "+PacksPrefix)
	}
	if ref := regularPackEntry(path, entry); ref != nil {
		return ref
	}
	raw, rerr := jq.CappedFile(path, MaxFileBytes)
	if *total += len(raw); rerr != nil || *total > MaxTotalBytes {
		return refuse(CodeTooLarge, controlPrefix+path+" is unreadable or the controls are over their size caps")
	}
	contents[rel] = raw
	return nil
}

func regularPackEntry(path string, entry fs.DirEntry) *core.RefusalError {
	info, err := entry.Info()
	if entry.Type()&fs.ModeSymlink != 0 || err != nil || !info.Mode().IsRegular() {
		return refuse(CodeUnavailable, controlPrefix+path+" is not a regular file — replace it with one")
	}
	return nil
}

func refuse(code, message string) *core.RefusalError {
	return &core.RefusalError{Code: code, Message: core.Msgf("%s", message)}
}

func hash(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
