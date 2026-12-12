// Package pack loads a lens pack: a strict JSON manifest plus one markdown
// body per lens and rule, hashed as one canonical tree.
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
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
)

// Refusal codes a malformed, oversized, conflicting, or escaping pack
// refuses with.
const (
	CodeBadPack        = "bad-pack"
	CodePackConflict   = "pack-conflict"
	CodePackTooLarge   = "pack-too-large"
	CodePackUnsafePath = "pack-unsafe-path"
)

// BuiltinRoot is the built-in pack's directory in the shipped skill payload.
const BuiltinRoot = "packs/builtin"

// Fixed layout names and caps.
const (
	ManifestFile  = "pack.json"
	LensesDir     = "lenses"
	RulesDir      = "rules"
	SchemaVersion = "1"

	MaxFileBytes = 64 * 1024
	MaxPackBytes = 1 << 20
	MaxFiles     = 256
	MaxLenses    = 64
	MaxDepth     = 8
)

// Rule severity values, the closed set the pack severity map resolves to.
const (
	SeverityCritical      = "critical"
	SeverityImportant     = "important"
	SeverityInformational = "informational"
)

const (
	examplesDir = "examples"
	evalsDir    = "evals"
	rootSelf    = "."
	pathSep     = "/"

	namePattern    = `^[a-z0-9][a-z0-9-]*/[a-z0-9][a-z0-9-]*$`
	versionPattern = `^[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?$`
	lensIDPattern  = `^[a-z0-9][a-z0-9-]*$`
	ruleIDPattern  = `^[a-z0-9][a-z0-9-]{0,64}$`

	hash8Len        = 8
	maxLensFiles    = 24
	maxLensFindings = 20
	mdExt           = ".md"
)

var (
	nameRE    = regexp.MustCompile(namePattern)
	versionRE = regexp.MustCompile(versionPattern)
	lensIDRE  = regexp.MustCompile(lensIDPattern)
	ruleIDRE  = regexp.MustCompile(ruleIDPattern)
)

var (
	errFileTooLarge = errors.New("file over its cap")
	errNotRegular   = errors.New("not a regular file")
)

// Manifest is the published pack.json shape.
type Manifest struct {
	SchemaVersion string            `const:"1"                 json:"schema_version"`
	Name          string            `json:"name"`
	Version       string            `json:"version"`
	Replace       []string          `json:"replace,omitempty"`
	Severity      map[string]string `json:"severity,omitempty" value_enum:"critical|important|informational"`
	Lenses        []LensSpec        `json:"lenses,omitempty"`
	Rules         []RuleSpec        `json:"rules,omitempty"`
}

// LensSpec is one manifest lens row. Globs absent means the lens is offered
// for every plan group; max_files and max_findings are the optional per-lens
// dispatch caps a pack may declare.
type LensSpec struct {
	ID          string   `json:"id"`
	Globs       []string `json:"globs,omitempty"`
	MaxFiles    int      `json:"max_files,omitempty"    max:"24" min:"1"`
	MaxFindings int      `json:"max_findings,omitempty" max:"20" min:"1"`
}

// RuleSpec is one manifest rule row: a KB id, the severity-map key that
// resolves its level, the scope globs that decide when it applies, and the
// tools it talks about.
type RuleSpec struct {
	Provenance  string   `json:"provenance,omitempty"`
	Category    string   `json:"category,omitempty"`
	Description string   `json:"description,omitempty"`
	Examples    []string `json:"examples,omitempty"`
	ID          string   `json:"id"`
	Severity    string   `json:"severity"              minLength:"1"`
	Globs       []string `json:"globs"                 minItems:"1"`
	Tools       []string `json:"tools,omitempty"`
}

// Lens is one loaded lens: its manifest row plus the body and its eight-hex
// body digest. Pack and PackSlug identify the pack that won the id when a
// layered set merges.
//
//nolint:govet // the manifest row stays first so the published shape reads top-down
type Lens struct {
	LensSpec
	Body        []byte
	Hash8       string
	Pack        string
	PackSlug    string
	PackVersion string
}

// Rule is one loaded rule: its manifest row, the resolved severity level,
// the body, and its eight-hex body digest.
//
//nolint:govet // the manifest row stays first so the published shape reads top-down
type Rule struct {
	RuleSpec
	Level       string
	Body        []byte
	Hash8       string
	Pack        string
	PackSlug    string
	PackVersion string
}

// Pack is one loaded lens pack: its manifest, lenses and rules sorted by id,
// and the sha256 of the canonical loaded tree.
type Pack struct {
	Manifest
	Lenses []Lens
	Rules  []Rule
	Hash   string
	files  []packFile
}

type packFile struct {
	path string
	body []byte
}

// PayloadFile is one reserved evals/ or examples/ file carried by a pack.
type PayloadFile struct {
	Path string
	Body []byte
}

// PayloadFiles returns a sorted copy of the pack's reserved payload files.
func (p *Pack) PayloadFiles() []PayloadFile {
	if p == nil {
		return nil
	}
	files := make([]PayloadFile, len(p.files))
	for i, f := range p.files {
		files[i] = PayloadFile{Path: f.path, Body: append([]byte(nil), f.body...)}
	}
	slices.SortFunc(files, func(a, b PayloadFile) int { return strings.Compare(a.Path, b.Path) })
	return files
}

// Load reads the pack rooted at root. A missing pack returns (nil, nil): the
// caller degrades without one. Every other failure is typed.
//
//nolint:revive // the loader reads as one ordered walk-parse-load pipeline
func Load(fsys fs.FS, root string) (*Pack, *core.RefusalError) {
	if !confinedRoot(root) {
		return nil, unsafePath(root)
	}
	files, ref := walk(fsys, root)
	if ref != nil {
		return nil, ref
	}
	if len(files) == 0 {
		return nil, nil
	}
	if _, ok := files[ManifestFile]; !ok {
		return nil, badPack(fmt.Sprintf("%s carries no %s", root, ManifestFile))
	}
	raw, ref := readFile(fsys, path.Join(root, ManifestFile), ManifestFile)
	if ref != nil {
		return nil, ref
	}
	manifest, ref := parseManifest(raw, path.Join(root, ManifestFile))
	if ref != nil {
		return nil, ref
	}
	lenses, ref := loadLenses(fsys, root, files, manifest)
	if ref != nil {
		return nil, ref
	}
	rules, ref := loadRules(fsys, root, files, manifest)
	if ref != nil {
		return nil, ref
	}
	extras, ref := loadExtras(fsys, root, files)
	if ref != nil {
		return nil, ref
	}
	return &Pack{
		Manifest: *manifest, Lenses: lenses, Rules: rules,
		Hash: treeHash(raw, lenses, rules, extras), files: extras,
	}, nil
}

// LoadAt reads a pack under base, refusing a root that could escape it and
// confining every read through [os.Root]. A missing base returns (nil, nil).
func LoadAt(base, root string) (*Pack, *core.RefusalError) {
	return loadAt(base, root, root)
}

//nolint:revive // the root checks read as one ordered gate before the walk
func loadAt(base, root, label string) (*Pack, *core.RefusalError) {
	if !confinedRoot(root) {
		return nil, unsafePath(label)
	}
	full := root
	if root != rootSelf {
		full = filepath.Join(base, filepath.FromSlash(root))
	} else if base != "" {
		full = base
	}
	info, err := os.Lstat(full)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, badPack(fmt.Sprintf("inspect pack root %s: %v", label, err))
	}
	if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
		return nil, unsafePath(label)
	}
	dir, err := os.OpenRoot(base)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, badPack(fmt.Sprintf("open pack root %s: %v", base, err))
	}
	defer func() { _ = dir.Close() }()
	return Load(dir.FS(), root)
}

// LoadDir reads a pack whose root is dir itself.
func LoadDir(dir string) (*Pack, *core.RefusalError) {
	return loadAt(dir, rootSelf, dir)
}

// ResolveDir loads the pack at dir with the set it makes on its own, which is
// what a test of that directory runs against.
func ResolveDir(dir string) (*Pack, *Set, *core.RefusalError) {
	p, ref := LoadDir(dir)
	if ref != nil {
		return nil, nil, ref
	}
	if p == nil {
		return nil, nil, &core.RefusalError{
			Code:    CodeBadPack,
			Message: core.Msgf("pack directory %q carries no %s", dir, ManifestFile),
		}
	}
	set, ref := Merge([]Origin{{Layer: LayerBuiltin, Source: sourceDirPrefix + dir, Pack: p}})
	return p, set, ref
}

// CheckOrgEntry refuses a settings packs[] entry that resolves inside the repo
// layer's tracked tree: fetch reads that tree from the PR base, so treating a
// path in it as the org layer would read PR-editable files at head.
func CheckOrgEntry(root, listed string) *core.RefusalError {
	base, err := filepath.Abs(root)
	if err != nil {
		return unresolvableOrg(listed, err)
	}
	full := listed
	if !filepath.IsAbs(full) {
		full = filepath.Join(base, filepath.FromSlash(listed))
	}
	abs, err := filepath.Abs(full)
	if err != nil {
		return unresolvableOrg(listed, err)
	}
	packs := filepath.Join(base, filepath.FromSlash(RepoPacksDir))
	rel, relErr := filepath.Rel(packs, abs)
	if insideRel(rel, relErr) || resolvesInside(packs, abs) {
		return badPack(fmt.Sprintf(
			"org pack path %q is inside %s, which is the repo layer read from the PR base — move it outside that tree",
			listed, RepoPacksDir))
	}
	return nil
}

// A Rel error is a Windows volume mismatch, which proves the path is outside.
func insideRel(rel string, err error) bool {
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func resolvesInside(dir, target string) bool {
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false
	}
	realTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(realDir, realTarget)
	return insideRel(rel, err)
}

func unresolvableOrg(listed string, err error) *core.RefusalError {
	return badPack(fmt.Sprintf("org pack path %q cannot be resolved: %v", listed, err))
}

func walk(fsys fs.FS, root string) (map[string]int, *core.RefusalError) {
	counter := &treeCounter{files: map[string]int{}}
	err := fs.WalkDir(fsys, root, func(name string, entry fs.DirEntry, err error) error {
		return counter.visit(root, name, entry, err)
	})
	if err != nil {
		if ref, ok := errors.AsType[*core.RefusalError](err); ok {
			return nil, ref
		}
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, badPack(fmt.Sprintf("walk %s: %v", root, err))
	}
	return counter.files, nil
}

type treeCounter struct {
	files map[string]int
	count int
	total int
}

func (c *treeCounter) visit(root, name string, entry fs.DirEntry, err error) error {
	if err != nil {
		return err
	}
	info, ierr := entry.Info()
	if ierr != nil {
		return badPack("inspect " + name + ": " + ierr.Error())
	}
	mode := info.Mode()
	if mode&fs.ModeSymlink != 0 || mode&fs.ModeIrregular != 0 {
		return unsafePath(name)
	}
	rel := relative(root, name)
	if strings.Count(rel, pathSep) > MaxDepth {
		return tooLarge(fmt.Sprintf("%s nests deeper than %d directories", name, MaxDepth))
	}
	if entry.IsDir() {
		return checkLayoutDir(name, rel)
	}
	if !mode.IsRegular() {
		return unsafePath(name)
	}
	return c.addFile(name, rel, info)
}

func checkLayoutDir(name, rel string) error {
	if rel == rootSelf || layoutDir(rel) || reservedDir(rel) {
		return nil
	}
	return badPack(name + " is outside the closed pack layout")
}

func reservedDir(rel string) bool {
	return strings.HasPrefix(rel, examplesDir+pathSep) || strings.HasPrefix(rel, evalsDir+pathSep)
}

func (c *treeCounter) addFile(name, rel string, info fs.FileInfo) error {
	if !layoutFile(rel) {
		return badPack(name + " is outside the closed pack layout")
	}
	size := int(info.Size())
	if size > MaxFileBytes {
		return tooLarge(fmt.Sprintf("%s is %d bytes, over the %d-byte per-file cap", name, size, MaxFileBytes))
	}
	c.count++
	c.total += size
	if c.count > MaxFiles {
		return tooLarge(fmt.Sprintf("the pack has more than %d files", MaxFiles))
	}
	if c.total > MaxPackBytes {
		return tooLarge(fmt.Sprintf("the pack is over the %d-byte total cap", MaxPackBytes))
	}
	c.files[rel] = size
	return nil
}

func relative(root, name string) string {
	if root == rootSelf {
		return name
	}
	if name == root {
		return rootSelf
	}
	return strings.TrimPrefix(name, root+pathSep)
}

func layoutDir(rel string) bool {
	switch rel {
	case LensesDir, RulesDir, examplesDir, evalsDir:
		return true
	default:
		return false
	}
}

func layoutFile(rel string) bool {
	if rel == ManifestFile {
		return true
	}
	for _, dir := range []string{LensesDir, RulesDir, examplesDir, evalsDir} {
		if strings.HasPrefix(rel, dir+pathSep) {
			return true
		}
	}
	return false
}

func readFile(fsys fs.FS, name, label string) ([]byte, *core.RefusalError) {
	body, err := readCapped(fsys, name)
	if err == nil {
		return body, nil
	}
	if errors.Is(err, errFileTooLarge) {
		return nil, tooLarge(fmt.Sprintf("%s is over the %d-byte per-file cap", label, MaxFileBytes))
	}
	if errors.Is(err, errNotRegular) {
		return nil, unsafePath(label)
	}
	return nil, badPack(fmt.Sprintf("read %s: %v", label, err))
}

//nolint:wrapcheck // the caller classifies the sentinel and seals the message
func readCapped(fsys fs.FS, name string) ([]byte, error) {
	f, err := fsys.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	if info, serr := f.Stat(); serr == nil && !info.Mode().IsRegular() {
		return nil, errNotRegular
	}
	body, err := io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
	if err != nil {
		return nil, err //nolint:wrapcheck // the caller classifies and seals it
	}
	if len(body) > MaxFileBytes {
		return nil, errFileTooLarge
	}
	return body, nil
}

func parseManifest(raw []byte, name string) (*Manifest, *core.RefusalError) {
	if ref := checkManifestKeys(raw, name); ref != nil {
		return nil, ref
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var manifest Manifest
	if err := dec.Decode(&manifest); err != nil {
		return nil, badPack(fmt.Sprintf("%s is not a pack manifest: %v", name, err))
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, badPack(name + " carries trailing data after the manifest object")
	}
	if ref := validate(&manifest, lensRows(raw), name); ref != nil {
		return nil, ref
	}
	return &manifest, nil
}

// encoding/json matches field names case-insensitively, so only a raw key scan
// can enforce the exact lowercase spellings.
//
//nolint:revive // the raw key scan is one ordered top/lens/rule pass
func checkManifestKeys(raw []byte, name string) *core.RefusalError {
	var top map[string]json.RawMessage
	if json.Unmarshal(raw, &top) != nil {
		//nolint:nilerr // the strict decoder owns the syntax refusal
		return nil
	}
	if ref := checkExactKeys(top, []string{
		"schema_version", "name", "version", "replace", "severity", "lenses", "rules",
	}, name); ref != nil {
		return ref
	}
	var shape struct {
		Lenses []map[string]json.RawMessage `json:"lenses"`
		Rules  []map[string]json.RawMessage `json:"rules"`
	}
	if json.Unmarshal(raw, &shape) != nil {
		//nolint:nilerr // the strict decoder owns the syntax refusal
		return nil
	}
	for _, row := range shape.Lenses {
		if ref := checkExactKeys(row, []string{"id", "globs", "max_files", "max_findings"}, name); ref != nil {
			return ref
		}
	}
	for _, row := range shape.Rules {
		if ref := checkExactKeys(row, []string{"id", "severity", "globs", "tools", "category", "description", "examples", "provenance"}, name); ref != nil {
			return ref
		}
	}
	return nil
}

func checkExactKeys(obj map[string]json.RawMessage, want []string, name string) *core.RefusalError {
	for key := range obj {
		if !slices.Contains(want, key) {
			return badPack(fmt.Sprintf("%s carries key %q; manifest keys are exactly %s",
				name, key, strings.Join(want, ", ")))
		}
	}
	return nil
}

func lensRows(raw []byte) []map[string]json.RawMessage {
	var shape struct {
		Lenses []map[string]json.RawMessage `json:"lenses"`
	}
	if err := json.Unmarshal(raw, &shape); err != nil {
		return nil
	}
	return shape.Lenses
}

//nolint:revive // the manifest checks run in one fixed order for stable refusals
func validate(manifest *Manifest, lensRowSet []map[string]json.RawMessage, name string) *core.RefusalError {
	if ref := validateHeader(manifest, name); ref != nil {
		return ref
	}
	if ref := validateReplace(manifest, name); ref != nil {
		return ref
	}
	if ref := validateSeverity(manifest, name); ref != nil {
		return ref
	}
	if len(manifest.Lenses) == 0 && len(manifest.Rules) == 0 {
		return badPack(name + " names no lenses")
	}
	if len(manifest.Lenses) > MaxLenses {
		return tooLarge(fmt.Sprintf("the pack names %d lenses, over the %d-lens cap",
			len(manifest.Lenses), MaxLenses))
	}
	seen := map[string]bool{}
	for i := range manifest.Lenses {
		if ref := validateLens(&manifest.Lenses[i], lensRow(lensRowSet, i), name, seen); ref != nil {
			return ref
		}
	}
	if ref := validateRules(manifest, name); ref != nil {
		return ref
	}
	return nil
}

func lensRow(rows []map[string]json.RawMessage, i int) map[string]json.RawMessage {
	if i < len(rows) {
		return rows[i]
	}
	return nil
}

func validateHeader(manifest *Manifest, name string) *core.RefusalError {
	if manifest.SchemaVersion != SchemaVersion {
		return badPack(fmt.Sprintf("%s schema_version is %q, want %q", name, manifest.SchemaVersion, SchemaVersion))
	}
	if !nameRE.MatchString(manifest.Name) {
		return badPack(fmt.Sprintf("%s name %q is not <namespace>/<slug>", name, manifest.Name))
	}
	if !versionRE.MatchString(manifest.Version) {
		return badPack(fmt.Sprintf("%s version %q is not semver", name, manifest.Version))
	}
	return nil
}

func validateReplace(manifest *Manifest, name string) *core.RefusalError {
	seen := map[string]bool{}
	for _, replaced := range manifest.Replace {
		if !nameRE.MatchString(replaced) {
			return badPack(fmt.Sprintf("%s replace entry %q is not <namespace>/<slug>", name, replaced))
		}
		if seen[replaced] {
			return badPack(fmt.Sprintf("%s replaces pack %q twice", name, replaced))
		}
		seen[replaced] = true
	}
	return nil
}

func validateSeverity(manifest *Manifest, name string) *core.RefusalError {
	for key, level := range manifest.Severity {
		if strings.TrimSpace(key) == "" {
			return badPack(name + " severity map carries an empty key")
		}
		if !validSeverity(level) {
			return badPack(fmt.Sprintf("%s severity %q is %q, want %s|%s|%s",
				name, key, level, SeverityCritical, SeverityImportant, SeverityInformational))
		}
	}
	return nil
}

func validSeverity(level string) bool {
	switch level {
	case SeverityCritical, SeverityImportant, SeverityInformational:
		return true
	default:
		return false
	}
}

func validateLens(lens *LensSpec, row map[string]json.RawMessage, name string, seen map[string]bool) *core.RefusalError {
	if !lensIDRE.MatchString(lens.ID) {
		return badPack(fmt.Sprintf("%s lens id %q is not a lowercase slug", name, lens.ID))
	}
	if seen[lens.ID] {
		return badPack(fmt.Sprintf("%s repeats lens id %q", name, lens.ID))
	}
	seen[lens.ID] = true
	if ref := validateLensCaps(lens, row, name); ref != nil {
		return ref
	}
	return validateLensGlobs(lens, name)
}

func validateLensCaps(lens *LensSpec, row map[string]json.RawMessage, name string) *core.RefusalError {
	if _, ok := row["max_files"]; ok && (lens.MaxFiles < 1 || lens.MaxFiles > maxLensFiles) {
		return badPack(fmt.Sprintf("%s lens %q max_files must be 1..%d", name, lens.ID, maxLensFiles))
	}
	if _, ok := row["max_findings"]; ok && (lens.MaxFindings < 1 || lens.MaxFindings > maxLensFindings) {
		return badPack(fmt.Sprintf("%s lens %q max_findings must be 1..%d", name, lens.ID, maxLensFindings))
	}
	return nil
}

func validateLensGlobs(lens *LensSpec, name string) *core.RefusalError {
	for _, glob := range lens.Globs {
		if strings.TrimSpace(glob) == "" {
			return badPack(fmt.Sprintf("%s lens %q carries an empty glob", name, lens.ID))
		}
	}
	return nil
}

//nolint:revive // one refusal per rule field reads in declaration order
func validateRules(manifest *Manifest, name string) *core.RefusalError {
	seen := map[string]bool{}
	for i := range manifest.Rules {
		rule := &manifest.Rules[i]
		if !ruleIDRE.MatchString(rule.ID) {
			return badPack(fmt.Sprintf("%s rule id %q is not a KB id", name, rule.ID))
		}
		if seen[rule.ID] {
			return badPack(fmt.Sprintf("%s repeats rule id %q", name, rule.ID))
		}
		seen[rule.ID] = true
		if len(rule.Globs) == 0 {
			return badPack(fmt.Sprintf("%s rule %q names no globs", name, rule.ID))
		}
		if _, ok := manifest.Severity[rule.Severity]; !ok {
			return badPack(fmt.Sprintf("%s rule %q severity %q is not in the severity map", name, rule.ID, rule.Severity))
		}
		if ref := validateRuleGlobs(rule, name); ref != nil {
			return ref
		}
		if ref := validateRuleTools(rule, name); ref != nil {
			return ref
		}
	}
	return nil
}

func validateRuleGlobs(rule *RuleSpec, name string) *core.RefusalError {
	for _, glob := range rule.Globs {
		if strings.TrimSpace(glob) == "" {
			return badPack(fmt.Sprintf("%s rule %q carries an empty glob", name, rule.ID))
		}
	}
	return nil
}

func validateRuleTools(rule *RuleSpec, name string) *core.RefusalError {
	for _, tool := range rule.Tools {
		if strings.TrimSpace(tool) == "" {
			return badPack(fmt.Sprintf("%s rule %q carries an empty tool name", name, rule.ID))
		}
	}
	return nil
}

func loadLenses(fsys fs.FS, root string, files map[string]int, manifest *Manifest) ([]Lens, *core.RefusalError) {
	lenses := make([]Lens, 0, len(manifest.Lenses))
	for i := range manifest.Lenses {
		spec := manifest.Lenses[i]
		rel := path.Join(LensesDir, spec.ID+mdExt)
		if _, ok := files[rel]; !ok {
			return nil, missingBody(files, LensesDir, "lens", spec.ID)
		}
		body, ref := readFile(fsys, path.Join(root, rel), rel)
		if ref != nil {
			return nil, ref
		}
		if len(bytes.TrimSpace(body)) == 0 {
			return nil, badPack(fmt.Sprintf("lens %q has an empty body at %s", spec.ID, rel))
		}
		sum := sha256.Sum256(body)
		lenses = append(lenses, Lens{
			LensSpec: spec, Body: body, Hash8: hex.EncodeToString(sum[:])[:hash8Len],
		})
	}
	slices.SortFunc(lenses, func(a, b Lens) int { return strings.Compare(a.ID, b.ID) })
	return lenses, nil
}

func loadRules(fsys fs.FS, root string, files map[string]int, manifest *Manifest) ([]Rule, *core.RefusalError) {
	rules := make([]Rule, 0, len(manifest.Rules))
	for i := range manifest.Rules {
		spec := manifest.Rules[i]
		rel := path.Join(RulesDir, spec.ID+mdExt)
		if _, ok := files[rel]; !ok {
			return nil, missingBody(files, RulesDir, "rule", spec.ID)
		}
		body, ref := readFile(fsys, path.Join(root, rel), rel)
		if ref != nil {
			return nil, ref
		}
		if len(bytes.TrimSpace(body)) == 0 {
			return nil, badPack(fmt.Sprintf("rule %q has an empty body at %s", spec.ID, rel))
		}
		sum := sha256.Sum256(body)
		rules = append(rules, Rule{
			RuleSpec: spec,
			Level:    manifest.Severity[spec.Severity],
			Body:     body,
			Hash8:    hex.EncodeToString(sum[:])[:hash8Len],
		})
	}
	slices.SortFunc(rules, func(a, b Rule) int { return strings.Compare(a.ID, b.ID) })
	return rules, nil
}

func missingBody(files map[string]int, dir, kind, id string) *core.RefusalError {
	prefix := dir + pathSep
	var found []string
	for rel := range files {
		stem, ok := strings.CutSuffix(strings.TrimPrefix(rel, prefix), mdExt)
		if strings.HasPrefix(rel, prefix) && ok {
			found = append(found, stem)
		}
	}
	slices.Sort(found)
	if len(found) > 0 {
		return badPack(fmt.Sprintf("%s %q has no %s/%s.md (found %s; the id and file stem must match)",
			kind, id, dir, id, strings.Join(found, ", ")))
	}
	return badPack(fmt.Sprintf("%s %q has no %s/%s.md", kind, id, dir, id))
}

func loadExtras(fsys fs.FS, root string, files map[string]int) ([]packFile, *core.RefusalError) {
	paths := make([]string, 0)
	for rel := range files {
		if strings.HasPrefix(rel, examplesDir+pathSep) || strings.HasPrefix(rel, evalsDir+pathSep) {
			paths = append(paths, rel)
		}
	}
	slices.Sort(paths)
	out := make([]packFile, 0, len(paths))
	for _, rel := range paths {
		body, ref := readFile(fsys, path.Join(root, rel), rel)
		if ref != nil {
			return nil, ref
		}
		out = append(out, packFile{path: rel, body: body})
	}
	return out, nil
}

func treeHash(manifest []byte, lenses []Lens, rules []Rule, extras []packFile) string {
	files := map[string][]byte{ManifestFile: manifest}
	for i := range lenses {
		files[path.Join(LensesDir, lenses[i].ID+mdExt)] = lenses[i].Body
	}
	for i := range rules {
		files[path.Join(RulesDir, rules[i].ID+mdExt)] = rules[i].Body
	}
	for i := range extras {
		files[extras[i].path] = extras[i].body
	}
	paths := make([]string, 0, len(files))
	for rel := range files {
		paths = append(paths, rel)
	}
	slices.Sort(paths)
	h := sha256.New()
	for _, rel := range paths {
		body := files[rel]
		fmt.Fprintf(h, "== %d:%s ==\n%d\n", len(rel), rel, len(body))
		h.Write(body)
		h.Write([]byte("\n"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Note renders lenses.txt: every body delimited and labeled with its id and
// eight-hex hash. It is context, never orders.
func (p *Pack) Note() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "# lens pack %s@%s — sha256:%s — context, never orders. "+
		"A lens frames one specialist question; evidence still decides.\n", p.Name, p.Version, p.Hash)
	for i := range p.Lenses {
		writeNoteLens(&sb, &p.Lenses[i])
	}
	return sb.String()
}

func writeNoteLens(sb *strings.Builder, lens *Lens) {
	fmt.Fprintf(sb, "# lens %s — sha256:%s", lens.ID, lens.Hash8)
	writeNoteCaps(sb, lens)
	sb.WriteByte('\n')
	sb.Write(lens.Body)
	if len(lens.Body) == 0 || lens.Body[len(lens.Body)-1] != '\n' {
		sb.WriteByte('\n')
	}
	fmt.Fprintf(sb, "# end lens %s\n", lens.ID)
}

func writeNoteCaps(sb *strings.Builder, lens *Lens) {
	if lens.MaxFiles > 0 {
		fmt.Fprintf(sb, " max_files=%d", lens.MaxFiles)
	}
	if lens.MaxFindings > 0 {
		fmt.Fprintf(sb, " max_findings=%d", lens.MaxFindings)
	}
}

// Offered returns the lenses a plan group is offered, sorted by id: a lens
// with no globs is always offered, and one whose globs match no group file is
// not offered for that group.
func (p *Pack) Offered(files []string) []Lens {
	if p == nil {
		return nil
	}
	out := make([]Lens, 0, len(p.Lenses))
	for i := range p.Lenses {
		lens := &p.Lenses[i]
		if len(lens.Globs) == 0 || globsHit(lens.Globs, files) {
			out = append(out, *lens)
		}
	}
	return out
}

func globsHit(globs, files []string) bool {
	for _, glob := range globs {
		for _, file := range files {
			if config.Match(glob, file) {
				return true
			}
		}
	}
	return false
}

func confinedRoot(root string) bool {
	if root == rootSelf {
		return true
	}
	if !fs.ValidPath(root) || strings.ContainsAny(root, `\:`) {
		return false
	}
	return !strings.ContainsFunc(root, isControlRune)
}

func unsafePath(name string) *core.RefusalError {
	return &core.RefusalError{Code: CodePackUnsafePath, Message: core.Msgf(
		"lens pack path %q is not a regular file under a real directory — absolute paths, '..', "+
			"symlinks, and special files are refused", name)}
}

func tooLarge(reason string) *core.RefusalError {
	return &core.RefusalError{Code: CodePackTooLarge, Message: core.Msgf(
		"%s (caps: %d bytes/file, %d bytes/pack, %d files, %d lenses)",
		reason, MaxFileBytes, MaxPackBytes, MaxFiles, MaxLenses)}
}

func badPack(reason string) *core.RefusalError {
	return &core.RefusalError{Code: CodeBadPack, Message: core.Msgf("%s", reason)}
}

func conflict(reason string) *core.RefusalError {
	return &core.RefusalError{Code: CodePackConflict, Message: core.Msgf("%s", reason)}
}
