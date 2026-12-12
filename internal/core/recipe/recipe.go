// Package recipe loads the declared review pipeline: one strict
// `.verdict/recipes.json` at the PR base, resolved by name into the four-stage
// plan a run records and renders. Verdict never dispatches the stages and never
// selects a model.
package recipe

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"unicode/utf8"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/strictjson"
)

// SchemaVersion is the only recipe-document format this build reads.
const SchemaVersion = "1"

// Refusal codes this package emits.
const (
	// CodeBad refuses an invalid recipe document or entry.
	CodeBad = "bad-recipe"
	// CodeUnknown refuses a name no repository entry and no built-in answers.
	CodeUnknown = "unknown-recipe"
)

const (
	maxDescription  = 280
	maxVersion      = 64
	maxLenses       = 64
	maxLensID       = 64
	maxModelLength  = 64
	minLensFiles    = 1
	maxLensFiles    = 24
	minLensFindings = 1
	maxLensFindings = 20

	namePattern   = `^[a-z0-9][a-z0-9-]{0,63}$`
	lensIDPattern = `^[a-z0-9][a-z0-9-]{0,63}$`
	semverPattern = `^[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?$`
	modelPattern  = `^[A-Za-z0-9][A-Za-z0-9._:/@+~-]{0,63}$`
)

var (
	nameRE   = regexp.MustCompile(namePattern)
	lensIDRE = regexp.MustCompile(lensIDPattern)
	semverRE = regexp.MustCompile(semverPattern)
	modelRE  = regexp.MustCompile(modelPattern)
)

// ValidLensID reports whether id matches the canonical lens-id grammar: a
// lowercase slug of 1..64 characters.
func ValidLensID(id string) bool {
	return lensIDRE.MatchString(id)
}

var (
	rootKeys       = []string{"schema_version", "recipes"}
	entryKeys      = []string{"version", "description", "budget_usd", "lenses", "synthesize"}
	lensKeys       = []string{"id", "model", "max_files", "max_findings"}
	synthesizeKeys = []string{"model"}
)

// Document is the published .verdict/recipes.json shape: named entries in one
// strict, hash-pinned control document.
type Document struct { //nolint:govet // field order is the published property order
	SchemaVersion string           `const:"1"      json:"schema_version"`
	Recipes       map[string]Entry `json:"recipes" propertyNames:"string"`
}

// Entry is one named pipeline declaration. BudgetUSD and Description are
// recorded, never enforced.
type Entry struct { //nolint:govet // field order is the published property order
	Version     string     `json:"version"               maxLength:"64"`
	Description string     `json:"description,omitempty" maxLength:"280"`
	BudgetUSD   float64    `exclusiveMin:"0"             json:"budget_usd,omitempty"`
	Lenses      []Lens     `json:"lenses,omitempty"      maxItems:"64"               minItems:"1"`
	Synthesize  Synthesize `json:"synthesize"`
}

// Lens is one declared lens row: the id it selects, its model hint, and the
// per-lens dispatch caps.
type Lens struct {
	ID          string `json:"id"`
	Model       string `json:"model,omitempty"`
	MaxFiles    int    `json:"max_files,omitempty"    max:"24" min:"1"`
	MaxFindings int    `json:"max_findings,omitempty" max:"20" min:"1"`
}

// Synthesize declares the synthesizer model hint; the empty object is the
// "no hint" spelling.
type Synthesize struct {
	Model string `json:"model,omitempty"`
}

// Parse decodes and validates one recipes document. Every fault is one
// bad-recipe diagnostic naming the JSON path and the offending key.
func Parse(raw []byte) (*Document, *core.RefusalError) {
	tree, err := strictjson.Decode(raw)
	if err != nil {
		return nil, refuse(CodeBad, "%s", err)
	}
	root, ok := tree.(map[string]any)
	if !ok {
		return nil, refuse(CodeBad, "$: want an object, got %s", strictjson.Kind(tree))
	}
	if ref := checkKeys(root, "$", rootKeys); ref != nil {
		return nil, ref
	}
	doc := &Document{Recipes: map[string]Entry{}}
	if ref := doc.rootAt(root); ref != nil {
		return nil, ref
	}
	return doc, nil
}

func (d *Document) rootAt(root map[string]any) *core.RefusalError {
	version, ref := requiredString(root, "$", "schema_version")
	if ref != nil {
		return ref
	}
	if version != SchemaVersion {
		return refuse(CodeBad, "schema_version: want the string %q, got %q", SchemaVersion, version)
	}
	d.SchemaVersion = version
	recipes, ref := member(root, "$", "recipes")
	if ref != nil {
		return ref
	}
	named, ref := objectAt(recipes, "$.recipes")
	if ref != nil {
		return ref
	}
	for _, name := range slices.Sorted(maps.Keys(named)) {
		if ref := d.entryAt(name, named[name]); ref != nil {
			return ref
		}
	}
	return nil
}

func (d *Document) entryAt(name string, raw any) *core.RefusalError {
	if !nameRE.MatchString(name) {
		return refuse(CodeBad, "$.recipes: recipe key %q is not a lowercase slug", name)
	}
	path := "$.recipes." + name
	obj, ref := objectAt(raw, path)
	if ref != nil {
		return ref
	}
	if ref := checkKeys(obj, path, entryKeys); ref != nil {
		return ref
	}
	entry, ref := entryOf(obj, path)
	if ref != nil {
		return ref
	}
	d.Recipes[name] = entry
	return nil
}

func entryOf(obj map[string]any, path string) (Entry, *core.RefusalError) {
	entry, ref := versionAt(obj, path)
	if ref != nil {
		return Entry{}, ref
	}
	if entry.Description, ref = descriptionAt(obj, path); ref != nil {
		return Entry{}, ref
	}
	if entry.BudgetUSD, ref = budgetAt(obj, path); ref != nil {
		return Entry{}, ref
	}
	if entry.Lenses, ref = lensesFieldAt(obj, path); ref != nil {
		return Entry{}, ref
	}
	synthesize, ref := synthesizeAt(obj, path)
	if ref != nil {
		return Entry{}, ref
	}
	entry.Synthesize = synthesize
	return entry, nil
}

func versionAt(obj map[string]any, path string) (Entry, *core.RefusalError) {
	version, ref := requiredString(obj, path, "version")
	if ref != nil {
		return Entry{}, ref
	}
	if n := utf8.RuneCountInString(version); n > maxVersion {
		return Entry{}, refuse(CodeBad, "%s.version: %d characters, over the %d-character cap",
			path, n, maxVersion)
	}
	if !semverRE.MatchString(version) {
		return Entry{}, refuse(CodeBad, "%s.version: %q is not semver", path, version)
	}
	return Entry{Version: version}, nil
}

func descriptionAt(obj map[string]any, path string) (string, *core.RefusalError) {
	raw, ok := obj["description"]
	if !ok {
		return "", nil
	}
	description, ref := stringAt(raw, path+".description")
	if ref != nil {
		return "", ref
	}
	if n := utf8.RuneCountInString(description); n > maxDescription {
		return "", refuse(CodeBad, "%s.description: %d characters, over the %d-character cap",
			path, n, maxDescription)
	}
	return description, nil
}

func budgetAt(obj map[string]any, path string) (float64, *core.RefusalError) {
	raw, ok := obj["budget_usd"]
	if !ok {
		return 0, nil
	}
	num, ok := raw.(json.Number)
	if !ok {
		return 0, refuse(CodeBad, "%s.budget_usd: want a number, got %s", path, strictjson.Kind(raw))
	}
	amount, err := strconv.ParseFloat(num.String(), floatBits)
	if err != nil {
		return 0, refuse(CodeBad, "%s.budget_usd: want a number, got %s", path, num)
	}
	if amount <= 0 {
		return 0, refuse(CodeBad, "%s.budget_usd: want a number above 0, got %s", path, num)
	}
	return amount, nil
}

func lensesFieldAt(obj map[string]any, path string) ([]Lens, *core.RefusalError) {
	raw, ok := obj["lenses"]
	if !ok {
		return nil, nil
	}
	return lensRowsAt(raw, path+".lenses")
}

func synthesizeAt(obj map[string]any, path string) (Synthesize, *core.RefusalError) {
	raw, ref := member(obj, path, "synthesize")
	if ref != nil {
		return Synthesize{}, ref
	}
	nodePath := path + ".synthesize"
	node, ref := objectAt(raw, nodePath)
	if ref != nil {
		return Synthesize{}, ref
	}
	if ref := checkKeys(node, nodePath, synthesizeKeys); ref != nil {
		return Synthesize{}, ref
	}
	model, ref := modelAt(node, nodePath)
	if ref != nil {
		return Synthesize{}, ref
	}
	return Synthesize{Model: model}, nil
}

func lensRowsAt(raw any, path string) ([]Lens, *core.RefusalError) {
	items, ok := raw.([]any)
	if !ok {
		return nil, refuse(CodeBad, "%s: want an array, got %s", path, strictjson.Kind(raw))
	}
	if len(items) == 0 {
		return nil, refuse(CodeBad, "%s: want at least one lens", path)
	}
	if len(items) > maxLenses {
		return nil, refuse(CodeBad, "%s: %d lenses, over the %d-lens cap", path, len(items), maxLenses)
	}
	lenses := make([]Lens, 0, len(items))
	seen := make(map[string]bool, len(items))
	for i, item := range items {
		lens, ref := lensAt(item, fmt.Sprintf("%s[%d]", path, i), seen)
		if ref != nil {
			return nil, ref
		}
		lenses = append(lenses, lens)
	}
	return lenses, nil
}

func lensAt(raw any, path string, seen map[string]bool) (Lens, *core.RefusalError) {
	obj, ref := objectAt(raw, path)
	if ref != nil {
		return Lens{}, ref
	}
	if ref := checkKeys(obj, path, lensKeys); ref != nil {
		return Lens{}, ref
	}
	id, ref := lensIDAt(obj, path, seen)
	if ref != nil {
		return Lens{}, ref
	}
	model, ref := modelAt(obj, path)
	if ref != nil {
		return Lens{}, ref
	}
	maxFiles, maxFindings, ref := lensCapsAt(obj, path)
	if ref != nil {
		return Lens{}, ref
	}
	return Lens{ID: id, Model: model, MaxFiles: maxFiles, MaxFindings: maxFindings}, nil
}

func lensIDAt(obj map[string]any, path string, seen map[string]bool) (string, *core.RefusalError) {
	id, ref := requiredString(obj, path, "id")
	if ref != nil {
		return "", ref
	}
	if n := utf8.RuneCountInString(id); n > maxLensID {
		return "", refuse(CodeBad, "%s.id: %d characters, over the %d-character cap", path, n, maxLensID)
	}
	if !lensIDRE.MatchString(id) {
		return "", refuse(CodeBad, "%s.id: %q is not a lowercase slug", path, id)
	}
	if seen[id] {
		return "", refuse(CodeBad, "%s.id: duplicate lens id %q", path, id)
	}
	seen[id] = true
	return id, nil
}

func lensCapsAt(obj map[string]any, path string) (int, int, *core.RefusalError) {
	maxFiles, ref := capAt(obj, path, "max_files", minLensFiles, maxLensFiles)
	if ref != nil {
		return 0, 0, ref
	}
	maxFindings, ref := capAt(obj, path, "max_findings", minLensFindings, maxLensFindings)
	if ref != nil {
		return 0, 0, ref
	}
	return maxFiles, maxFindings, nil
}

func modelAt(obj map[string]any, path string) (string, *core.RefusalError) {
	raw, ok := obj["model"]
	if !ok {
		return "", nil
	}
	model, ref := stringAt(raw, path+".model")
	if ref != nil {
		return "", ref
	}
	if !modelRE.MatchString(model) {
		return "", refuse(CodeBad, "%s.model: %q is not a model hint (an allowlisted spelling of at most %d characters)",
			path, model, maxModelLength)
	}
	return model, nil
}

func capAt(obj map[string]any, path, key string, lo, hi int) (int, *core.RefusalError) {
	raw, ok := obj[key]
	if !ok {
		return 0, nil
	}
	return intAt(raw, path+"."+key, lo, hi)
}

func intAt(raw any, path string, lo, hi int) (int, *core.RefusalError) {
	num, ok := raw.(json.Number)
	if !ok {
		return 0, refuse(CodeBad, "%s: want a number, got %s", path, strictjson.Kind(raw))
	}
	value, err := strconv.Atoi(num.String())
	if err != nil {
		return 0, refuse(CodeBad, "%s: want an integer, got %s", path, num)
	}
	if value < lo || value > hi {
		return 0, refuse(CodeBad, "%s: want an integer %d..%d, got %s", path, lo, hi, num)
	}
	return value, nil
}

const floatBits = 64

func checkKeys(obj map[string]any, path string, want []string) *core.RefusalError {
	for _, key := range slices.Sorted(maps.Keys(obj)) {
		if !slices.Contains(want, key) {
			return refuse(CodeBad, "%s: unknown key %q", path, key)
		}
	}
	return nil
}

func member(obj map[string]any, path, key string) (any, *core.RefusalError) {
	raw, ok := obj[key]
	if !ok {
		return nil, refuse(CodeBad, "%s: missing %q", path, key)
	}
	return raw, nil
}

func requiredString(obj map[string]any, path, key string) (string, *core.RefusalError) {
	raw, ref := member(obj, path, key)
	if ref != nil {
		return "", ref
	}
	return stringAt(raw, path+"."+key)
}

func objectAt(raw any, path string) (map[string]any, *core.RefusalError) {
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil, refuse(CodeBad, "%s: want an object, got %s", path, strictjson.Kind(raw))
	}
	return obj, nil
}

func stringAt(raw any, path string) (string, *core.RefusalError) {
	text, ok := raw.(string)
	if !ok {
		return "", refuse(CodeBad, "%s: want a string, got %s", path, strictjson.Kind(raw))
	}
	return text, nil
}

func refuse(code, format string, args ...any) *core.RefusalError {
	return &core.RefusalError{Code: code, Message: core.Msgf(format, args...)}
}
