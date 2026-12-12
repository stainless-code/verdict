package pack

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/controls"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/storepath"
)

// LockFile is the repo layer's pin file: one entry per vendored pack. It is
// the controls inventory spelling, so the two cannot diverge.
const LockFile = controls.LockPath

// LockSchemaVersion is the only accepted verdict.lock format.
const LockSchemaVersion = "1"

// Lock refusal codes.
const (
	CodeLockMissing   = "pack-lock-missing"
	CodeLockDrift     = "pack-lock-drift"
	CodeBadLockSource = "bad-lock-source"
)

const lockTreeField = "tree"

const sigLen = 64

const (
	controlEnd = 0x20
	controlDEL = 0x7f
)

// LockEntry pins one vendored pack: the manifest identity, where it came from,
// the canonical tree hash, and an integrity digest over those fields. A
// central org pack also records the pin path and ref it was synced from.
type LockEntry struct {
	Name    string `json:"name"`
	Source  string `json:"source"`
	Version string `json:"version"`
	Hash    string `json:"hash"`
	Sig     string `json:"sig"`
	OrgPath string `json:"org_path,omitempty"`
	OrgRef  string `json:"org_ref,omitempty"`
}

// Lock is the published verdict.lock document: strict JSON, entries sorted by
// name, one row per pack under .verdict/packs/.
type Lock struct {
	SchemaVersion string      `const:"1"    json:"schema_version"`
	Packs         []LockEntry `json:"packs"`
}

// LockSig digests one entry's identity fields. The encoding is
// "key=value" lines in name, source, version, hash order, so a hand edit to
// any field breaks the digest while the tree hash stays recomputable. An
// org pack adds its pin path and ref after hash; a row with neither hashes
// exactly as it did before they existed.
func LockSig(entry *LockEntry) string {
	h := sha256.New()
	fmt.Fprintf(h, "name=%s\nsource=%s\nversion=%s\nhash=%s\n",
		entry.Name, entry.Source, entry.Version, entry.Hash)
	if entry.OrgPath != "" {
		fmt.Fprintf(h, "org_path=%s\n", entry.OrgPath)
	}
	if entry.OrgRef != "" {
		fmt.Fprintf(h, "org_ref=%s\n", entry.OrgRef)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// CheckLock refuses a repo pack tree that does not match verdict.lock, or a
// lock entry whose pack is gone or edited. It reads both sides from the
// trusted-base controls snapshot, so all three verbs share one code path.
// It also enforces the base-owned org pin from the snapshot's config.json.
//
//nolint:revive // snapshot lock and org pin share one gate; factoring hurts atomicity
func CheckLock(snap *controls.Snapshot) *core.RefusalError {
	if snap == nil {
		return nil
	}
	names := snap.PackNames()
	raw, ok := snap.ReadFile(LockFile)
	if !ok {
		if ref := checkUnlocked(snap, names); ref != nil {
			return ref
		}
		if ref := CheckOrgPin(snap); ref != nil {
			return ref
		}
		return nil
	}
	lock, ref := parseLock(raw)
	if ref != nil {
		return ref
	}
	if ref := checkLockEntries(snap, lock); ref != nil {
		return ref
	}
	if ref := checkLockedPacks(snap, lock, names); ref != nil {
		return ref
	}
	return CheckOrgPin(snap)
}

func checkUnlocked(snap *controls.Snapshot, names []string) *core.RefusalError {
	if len(names) == 0 {
		return nil
	}
	missing, ref := manifestNames(snap, names)
	if ref != nil {
		return ref
	}
	return lockMissing(missing)
}

func checkLockEntries(snap *controls.Snapshot, lock *Lock) *core.RefusalError {
	for i := range lock.Packs {
		if ref := checkLockEntry(snap, &lock.Packs[i]); ref != nil {
			return ref
		}
	}
	return nil
}

func checkLockEntry(snap *controls.Snapshot, entry *LockEntry) *core.RefusalError {
	origin, ref := lockedPack(snap, entry.Name)
	if ref != nil {
		return ref
	}
	if origin == nil {
		return lockDrift(entry.Name, lockTreeField, entry.Hash, "no vendored pack")
	}
	if origin.Hash != entry.Hash {
		return lockDrift(entry.Name, lockTreeField, entry.Hash, origin.Hash)
	}
	if want := LockSig(entry); entry.Sig != want {
		return lockDrift(entry.Name, "sig", entry.Sig, want)
	}
	return nil
}

func checkLockedPacks(snap *controls.Snapshot, lock *Lock, names []string) *core.RefusalError {
	locked := map[string]bool{}
	for i := range lock.Packs {
		locked[lock.Packs[i].Name] = true
	}
	for _, name := range names {
		p, ref := LoadAt(snap.Dir, "packs/"+name)
		if ref != nil {
			return ref
		}
		if p != nil && !locked[p.Name] {
			return lockMissing([]string{p.Name})
		}
	}
	return nil
}

func manifestNames(snap *controls.Snapshot, names []string) ([]string, *core.RefusalError) {
	out := make([]string, 0, len(names))
	for _, name := range names {
		p, ref := LoadAt(snap.Dir, "packs/"+name)
		if ref != nil {
			return nil, ref
		}
		if p != nil {
			out = append(out, p.Name)
		}
	}
	return out, nil
}

func lockedPack(snap *controls.Snapshot, name string) (*Pack, *core.RefusalError) {
	p, ref := LoadAt(snap.Dir, "packs/"+packSlug(name))
	if ref != nil {
		return nil, ref
	}
	if p == nil || p.Name != name {
		return nil, nil
	}
	return p, nil
}

func lockDrift(name, field, want, got string) *core.RefusalError {
	return &core.RefusalError{Code: CodeLockDrift, Message: core.Msgf(
		"repo pack %s drift: %s records %s %s, found %s — re-add the pack or restore it",
		name, LockFile, field, want, got)}
}

func lockMissing(names []string) *core.RefusalError {
	return &core.RefusalError{Code: CodeLockMissing, Message: core.Msgf(
		"repo pack %s has no %s entry — run 'verdict pack add <dir>' to vendor and lock it",
		strings.Join(names, ", "), LockFile)}
}

func parseLock(raw []byte) (*Lock, *core.RefusalError) {
	if ref := checkLockKeys(raw); ref != nil {
		return nil, ref
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var lock Lock
	if err := dec.Decode(&lock); err != nil {
		return nil, badLock(fmt.Sprintf("%s is not a lock file: %v", LockFile, err))
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, badLock(LockFile + " carries trailing data after the lock object")
	}
	if lock.Packs == nil {
		return nil, badLock(LockFile + " carries no packs array")
	}
	if ref := validateLock(&lock); ref != nil {
		return nil, ref
	}
	return &lock, nil
}

func checkLockKeys(raw []byte) *core.RefusalError {
	var top map[string]json.RawMessage
	if json.Unmarshal(raw, &top) != nil {
		//nolint:nilerr // the strict decoder owns the syntax refusal
		return nil
	}
	if ref := checkExactKeys(top, []string{"schema_version", "packs"}, LockFile); ref != nil {
		return ref
	}
	var shape struct {
		Packs []map[string]json.RawMessage `json:"packs"`
	}
	if json.Unmarshal(raw, &shape) != nil {
		//nolint:nilerr // the strict decoder owns the syntax refusal
		return nil
	}
	for _, row := range shape.Packs {
		if ref := checkExactKeys(row, []string{"name", "source", "version", "hash", "sig", "org_path", "org_ref"}, LockFile); ref != nil {
			return ref
		}
	}
	return nil
}

func validateLock(lock *Lock) *core.RefusalError {
	if lock.SchemaVersion != LockSchemaVersion {
		return badLock(fmt.Sprintf("%s schema_version is %q, want %q",
			LockFile, lock.SchemaVersion, LockSchemaVersion))
	}
	for i := range lock.Packs {
		entry := &lock.Packs[i]
		if ref := validateLockEntry(entry); ref != nil {
			return ref
		}
		if i > 0 && lock.Packs[i-1].Name >= entry.Name {
			return badLock(fmt.Sprintf("%s pack entries are not sorted by unique name at %q", LockFile, entry.Name))
		}
	}
	return nil
}

func validateLockEntry(entry *LockEntry) *core.RefusalError {
	if ref := checkLockOrgFields(entry); ref != nil {
		return ref
	}
	if !nameRE.MatchString(entry.Name) {
		return badLock(fmt.Sprintf("%s pack name %q is not <namespace>/<slug>", LockFile, entry.Name))
	}
	if strings.HasPrefix(entry.Name, reservedPrefix) {
		return reservedNamespace(fmt.Sprintf(
			"%s pack %q uses the reserved verdict/ namespace — delete this entry and %s/%s, "+
				"rename the pack into your own namespace, then add or sync it again",
			LockFile, entry.Name, RepoPacksDir, packSlug(entry.Name)))
	}
	if !validLockSource(entry.Source) {
		return badLockSource(fmt.Sprintf(
			"%s pack %q source %q is not dir:<path> or an allowlisted git remote pinned to a 40-hex sha",
			LockFile, entry.Name, displaySource(entry.Source)))
	}
	if !versionRE.MatchString(entry.Version) {
		return badLock(fmt.Sprintf("%s pack %q version %q is not semver", LockFile, entry.Name, entry.Version))
	}
	if !hex64(entry.Hash) {
		return badLock(fmt.Sprintf("%s pack %q hash %q is not a sha256", LockFile, entry.Name, entry.Hash))
	}
	if !hex64(entry.Sig) {
		return badLock(fmt.Sprintf("%s pack %q sig %q is not a sha256", LockFile, entry.Name, entry.Sig))
	}
	return nil
}

func checkLockOrgFields(entry *LockEntry) *core.RefusalError {
	if entry.OrgPath != "" && !confinedRoot(entry.OrgPath) {
		return badLock(fmt.Sprintf("%s pack %q org_path %q escapes the central repository", LockFile, entry.Name, entry.OrgPath))
	}
	if entry.OrgRef != "" && !orgRefShape(entry.OrgRef) {
		return badLock(fmt.Sprintf("%s pack %q org_ref %q is not a 40-hex commit or a semver tag",
			LockFile, entry.Name, entry.OrgRef))
	}
	return nil
}

func validLockSource(source string) bool {
	if dir, ok := strings.CutPrefix(source, sourceDirPrefix); ok {
		return validDirSource(dir)
	}
	rest, ok := strings.CutPrefix(source, sourceGitPrefix)
	if !ok || !cleanSource(source) {
		return false
	}
	at := strings.LastIndex(rest, refSep)
	if at <= 0 || !hex40(rest[at+1:]) {
		return false
	}
	g, ok := parseGitSource(rest[:at])
	return ok && g.ref == "" && source == sourceGitPrefix+g.url+refSep+rest[at+1:]
}

func validDirSource(dir string) bool {
	return dir != "" && !strings.HasPrefix(dir, "-") &&
		!strings.Contains(dir, `\`) && cleanSource(dir)
}

func cleanSource(s string) bool {
	for _, r := range s {
		if r < controlEnd || r == controlDEL {
			return false
		}
	}
	return true
}

func hex64(s string) bool {
	if len(s) != sigLen {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil && s == strings.ToLower(s)
}

func hex40(s string) bool {
	if len(s) != shaHexLen {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil && s == strings.ToLower(s)
}

func badLock(reason string) *core.RefusalError {
	return &core.RefusalError{Code: CodeBadPack, Message: core.Msgf("%s", reason)}
}

func badLockSource(reason string) *core.RefusalError {
	return &core.RefusalError{Code: CodeBadLockSource, Message: core.Msgf("%s", reason)}
}

func loadLock(root string) (*Lock, *core.RefusalError) {
	path := filepath.Join(root, filepath.FromSlash(LockFile))
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, badLock(fmt.Sprintf("inspect %s: %v", LockFile, err))
	}
	if info.Mode()&fs.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, unsafePath(LockFile)
	}
	if info.Size() > MaxFileBytes {
		return nil, tooLarge(fmt.Sprintf("%s is %d bytes, over the %d-byte cap", LockFile, info.Size(), MaxFileBytes))
	}
	raw, err := jq.CappedFile(path, MaxFileBytes)
	if err != nil {
		return nil, badLock(fmt.Sprintf("read %s: %v", LockFile, err))
	}
	return parseLock(raw)
}

func writeLock(root string, lock *Lock) *core.RefusalError {
	raw, ref := encodeLock(lock)
	if ref != nil {
		return ref
	}
	path := filepath.Join(root, filepath.FromSlash(LockFile))
	if err := storepath.MkdirAll(filepath.Dir(path), packDirPerm); err != nil {
		return badLock(fmt.Sprintf("create %s: %v", filepath.Dir(LockFile), err))
	}
	if err := atomic.WriteFile(path, raw); err != nil {
		return badLock(fmt.Sprintf("write %s: %v", LockFile, err))
	}
	return nil
}

func encodeLock(lock *Lock) ([]byte, *core.RefusalError) {
	slices.SortFunc(lock.Packs, func(a, b LockEntry) int { return strings.Compare(a.Name, b.Name) })
	raw, err := jq.MarshalIndent(lock, "", "  ")
	if err != nil {
		return nil, badLock(fmt.Sprintf("encode %s: %v", LockFile, err))
	}
	raw = append(raw, '\n')
	if len(raw) > MaxFileBytes {
		return nil, badLock(fmt.Sprintf("%s would be %d bytes, over the %d-byte cap",
			LockFile, len(raw), MaxFileBytes))
	}
	return raw, nil
}

func upsertLock(lock *Lock, entry *LockEntry) *Lock {
	if lock == nil {
		lock = &Lock{SchemaVersion: LockSchemaVersion, Packs: []LockEntry{}}
	}
	replaced := false
	for i := range lock.Packs {
		if lock.Packs[i].Name == entry.Name {
			lock.Packs[i] = *entry
			replaced = true
			break
		}
	}
	if !replaced {
		lock.Packs = append(lock.Packs, *entry)
	}
	slices.SortFunc(lock.Packs, func(a, b LockEntry) int { return strings.Compare(a.Name, b.Name) })
	return lock
}

// CheckOrgPin proves the base-owned org pin read from snap's config.json is
// vendored and hash-locked in snap's verdict.lock. A missing pin is clean;
// a present pin with no matching lock row, a drifted tree, or a pin/lock
// mismatch all refuse — never a silent fallback. A base config the parser
// rejects refuses here too, so a corrupt pin cannot read as no pin.
func CheckOrgPin(snap *controls.Snapshot) *core.RefusalError {
	pin, ref := orgPinFromSnapshot(snap)
	if ref != nil {
		return ref
	}
	if pin == nil {
		return nil
	}
	raw, ok := snap.ReadFile(LockFile)
	if !ok {
		return lockMissingOrg(pin)
	}
	lock, ref := parseLock(raw)
	if ref != nil {
		return ref
	}
	entry := findOrgEntry(lock, pin)
	if entry == nil {
		return lockMissingOrg(pin)
	}
	return verifyOrgEntryFromSnapshot(snap, entry, pin)
}

func lockMissingOrg(pin *OrgPin) *core.RefusalError {
	return &core.RefusalError{Code: CodeLockMissing, Message: core.Msgf(
		"org pack %s@%s has no %s entry — run 'verdict pack sync' to vendor and lock it",
		pin.Repo, pin.Ref, LockFile)}
}

func orgPinFromSnapshot(snap *controls.Snapshot) (*OrgPin, *core.RefusalError) {
	raw, ok, ref := snap.ReadUsed(config.ConfigPath)
	if ref != nil {
		return nil, ref
	}
	if !ok {
		return nil, nil
	}
	cfg, ref := config.ParseFile(config.ConfigPath, raw)
	if ref != nil {
		return nil, ref
	}
	return OrgPinFromConfig(cfg), nil
}

func verifyOrgEntryFromSnapshot(snap *controls.Snapshot, entry *LockEntry, pin *OrgPin) *core.RefusalError {
	p, ref := lockedPack(snap, entry.Name)
	if ref != nil {
		return ref
	}
	if p == nil {
		return &core.RefusalError{Code: CodeLockDrift, Message: core.Msgf(
			"org pack %s drift: %s records %s %s, found no vendored pack — run 'verdict pack sync'",
			entry.Name, LockFile, lockTreeField, entry.Hash)}
	}
	if p.Hash != entry.Hash {
		return &core.RefusalError{Code: CodeLockDrift, Message: core.Msgf(
			"org pack %s drift: %s records %s %s, found %s — run 'verdict pack sync'",
			entry.Name, LockFile, lockTreeField, entry.Hash, p.Hash)}
	}
	if want := LockSig(entry); entry.Sig != want {
		return &core.RefusalError{Code: CodeLockDrift, Message: core.Msgf(
			"org pack %s drift: %s records %s %s, found %s — run 'verdict pack sync'",
			entry.Name, LockFile, "sig", entry.Sig, want)}
	}
	if !orgPathMatch(entry, pin) {
		return &core.RefusalError{Code: CodeLockMissing, Message: core.Msgf(
			"org pack %s@%s path %q does not match lock for %q:%s — run 'verdict pack sync'",
			pin.Repo, pin.Ref, orgPinPath(pin), pin.Repo, pin.Ref)}
	}
	if !orgRefMatch(entry, pin) {
		return orgRefRefusal(entry, pin)
	}
	return nil
}

func lockEntry(lock *Lock, name string) *LockEntry {
	if lock == nil {
		return nil
	}
	for i := range lock.Packs {
		if lock.Packs[i].Name == name {
			return &lock.Packs[i]
		}
	}
	return nil
}
