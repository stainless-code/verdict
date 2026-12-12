package config

import (
	"encoding/hex"
	"regexp"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/gitsource"
)

const (
	orgSHAHexLen = 40
	controlFloor = 0x20
	controlDEL   = 0x7f
	rootDot      = "."
)

var (
	packToggleNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*/[a-z0-9][a-z0-9-]*$`)
	packToggleSlugRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
	packToggleRuleRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,64}$`)
)

func buildPacks(raw any, path string) (*core.ConfigPacks, *core.RefusalError) {
	obj, ref := asObject(raw, path)
	if ref != nil {
		return nil, ref
	}
	out := &core.ConfigPacks{}
	var err *core.RefusalError
	if out.MergeBuiltin, err = presentValue(obj, "merge_builtin", path, asBool); err != nil {
		return nil, err
	}
	if out.DisablePacks, err = presentStrings(obj, "disable_packs", path, func(raw any, at string) ([]string, *core.RefusalError) {
		return toggleList(raw, at, packToggleNameRE, packToggleSlugRE)
	}); err != nil {
		return nil, err
	}
	if out.DisableLenses, err = presentStrings(obj, "disable_lenses", path, func(raw any, at string) ([]string, *core.RefusalError) {
		return toggleList(raw, at, packToggleSlugRE)
	}); err != nil {
		return nil, err
	}
	if out.DisableRules, err = presentStrings(obj, "disable_rules", path, func(raw any, at string) ([]string, *core.RefusalError) {
		return toggleList(raw, at, packToggleRuleRE)
	}); err != nil {
		return nil, err
	}
	if out.OrgPack, err = presentNested(obj, "org_pack", path, buildOrgPack); err != nil {
		return nil, err
	}
	return out, nil
}

func buildOrgPack(raw any, path string) (*core.ConfigOrgPack, *core.RefusalError) {
	obj, ref := asObject(raw, path)
	if ref != nil {
		return nil, ref
	}
	repo, ref := requiredString(obj, "repo", path, CodeBadConfig)
	if ref != nil {
		return nil, ref
	}
	if err := checkOrgRepo(repo, path); err != nil {
		return nil, err
	}
	pinRef, ref := requiredString(obj, "ref", path, CodeBadConfig)
	if ref != nil {
		return nil, ref
	}
	if err := checkOrgRef(pinRef, path); err != nil {
		return nil, err
	}
	pinPath, ref := orgPinPath(obj, path)
	if ref != nil {
		return nil, ref
	}
	return &core.ConfigOrgPack{Repo: repo, Ref: pinRef, Path: pinPath}, nil
}

func orgPinPath(obj map[string]any, path string) (string, *core.RefusalError) {
	present, ok := obj["path"]
	if !ok {
		return "", nil
	}
	parsed, err := nonEmptyString(present, path+".path")
	if err != nil {
		return "", err
	}
	if err := checkOrgPath(parsed, path); err != nil {
		return "", err
	}
	return parsed, nil
}

func checkOrgRepo(repo, path string) *core.RefusalError {
	if strings.HasPrefix(repo, "-") {
		return refuse(CodeBadConfig, "%s.repo: %q starts with '-'", path, maskedOrgRepo(repo))
	}
	if strings.ContainsAny(repo, "?#") || !cleanOrgString(repo) {
		return refuse(CodeBadConfig, "%s.repo: %q is not a repository spelling", path, maskedOrgRepo(repo))
	}
	if looksLikeOrgGitSource(repo) || orgSecretShaped(repo) {
		if _, ok := gitsource.ParseURL(repo); !ok {
			return refuse(CodeBadConfig, "%s.repo: %q is not an allowlisted git remote", path, maskedOrgRepo(repo))
		}
	}
	return nil
}

func looksLikeOrgGitSource(s string) bool { return gitsource.LooksLike(s) }

func orgSecretShaped(s string) bool { return gitsource.SecretShaped(s) }

func maskedOrgRepo(repo string) string {
	if orgSecretShaped(repo) || strings.ContainsAny(repo, "?#") {
		return "<invalid source>"
	}
	return repo
}

func checkOrgRef(ref, path string) *core.RefusalError {
	if hex40Ref(ref) || validOrgTag(ref) {
		return nil
	}
	return refuse(CodeBadConfig,
		"%s.ref: %q is not immutable — use a 40-hex commit SHA or a semver tag like v1.2.3, never a branch name",
		path, ref)
}

func checkOrgPath(pinPath, base string) *core.RefusalError {
	if strings.HasPrefix(pinPath, "/") || strings.HasPrefix(pinPath, "-") ||
		strings.ContainsAny(pinPath, `\:`) || !cleanOrgString(pinPath) {
		return refuse(CodeBadConfig, "%s.path: %q is not a repository-relative slash path", base, pinPath)
	}
	if pinPath == rootDot {
		return nil
	}
	for seg := range strings.SplitSeq(pinPath, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return refuse(CodeBadConfig, "%s.path: %q escapes the central repository root", base, pinPath)
		}
	}
	return nil
}

func cleanOrgString(s string) bool {
	for _, r := range s {
		if r < controlFloor || r == controlDEL {
			return false
		}
	}
	return true
}

func hex40Ref(s string) bool {
	if len(s) != orgSHAHexLen {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil && s == strings.ToLower(s)
}

var orgTagRE = regexp.MustCompile(`^v?(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)` +
	`(?:-(?:0|[1-9][0-9]*|[0-9A-Za-z-]*[A-Za-z-][0-9A-Za-z-]*)(?:\.(?:0|[1-9][0-9]*|[0-9A-Za-z-]*[A-Za-z-][0-9A-Za-z-]*))*` +
	`)?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$`)

// validOrgTag reports whether ref is a strict SemVer tag Git can carry as a
// tag: orgTagRE must match and the value must not end in `.lock`, the suffix
// Git forbids on any ref. The suffix check is separate because the build
// grammar above admits `v1.2.3+build.lock` as SemVer while Git refuses it.
func validOrgTag(ref string) bool {
	if strings.HasSuffix(ref, ".lock") {
		return false
	}
	return orgTagRE.MatchString(ref)
}

func toggleList(raw any, path string, accept ...*regexp.Regexp) ([]string, *core.RefusalError) {
	items, ok := raw.([]any)
	if !ok {
		return nil, refuse(CodeBadConfig, "%s: want an array of ids, got %s", path, jsonKind(raw))
	}
	if len(items) == 0 {
		return nil, refuse(CodeBadConfig, "%s: want at least one id; omit the key to disable nothing", path)
	}
	out := make([]string, 0, len(items))
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		id, ref := toggleID(item, path, accept)
		if ref != nil {
			return nil, ref
		}
		if seen[id] {
			return nil, refuse(CodeBadConfig, "%s: %q is listed twice", path, id)
		}
		seen[id] = true
		out = append(out, id)
	}
	return out, nil
}

func toggleID(item any, path string, accept []*regexp.Regexp) (string, *core.RefusalError) {
	id, ok := item.(string)
	if !ok {
		return "", refuse(CodeBadConfig, "%s: want a string id, got %s", path, jsonKind(item))
	}
	for _, re := range accept {
		if re.MatchString(id) {
			return id, nil
		}
	}
	return "", refuse(CodeBadConfig, "%s: %q is not a lowercase slug%s", path, id, toggleShape(accept))
}

func toggleShape(accept []*regexp.Regexp) string {
	if len(accept) > 1 {
		return " or a <namespace>/<slug> pack name"
	}
	return ""
}
