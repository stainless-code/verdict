package config

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	"github.com/stainless-code/verdict/internal/core"
)

// PersonalExtension is one external program the operator allowed verdict to
// run. The entry is the whole allowlist: verdict runs no program it does not
// name here, looks nothing up on PATH, and reads no entry from a repository.
type PersonalExtension struct {
	Name string
	Kind string
	// Path is the program's absolute path, and SHA256 the digest the operator
	// recorded for it.
	Path   string
	SHA256 string
	// Tools are the other programs the extension runs, each pinned the same
	// way, in name order.
	Tools []PersonalExtensionTool
	// The launch limits, defaulted when the entry names none.
	TimeoutSeconds int
	CPUSeconds     int
	MemoryMiB      int
}

// PersonalExtensionTool is one pinned program an extension runs.
type PersonalExtensionTool struct {
	Name   string
	Path   string
	SHA256 string
}

// ExtensionKindEvidence is the one extension kind verdict runs.
const ExtensionKindEvidence = "evidence"

// The launch limits an entry gets when it names none, and the ranges it may
// name.
const (
	DefaultExtensionTimeoutSeconds = 300
	DefaultExtensionCPUSeconds     = 120
	DefaultExtensionMemoryMiB      = 2048

	maxExtensionSeconds   = 1800
	minExtensionMemoryMiB = 64
	maxExtensionMemoryMiB = 16384

	maxExtensions     = 32
	maxExtensionTools = 16
	maxExtensionName  = 64
)

// extensionsPath addresses the extension allowlist.
const extensionsPath = "$.extensions"

const (
	extensionToolsKey = "tools"
	extensionPathKey  = "path"
	extensionPinKey   = "sha256"
)

var (
	extensionFields = []string{
		"kind", extensionPathKey, extensionPinKey, extensionToolsKey, "timeout_seconds", "cpu_seconds", "memory_mib",
	}
	extensionToolFields = []string{extensionPathKey, extensionPinKey}
	sha256Pattern       = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// checkExtensionKeys refuses unknown keys and wrong shapes inside the
// allowlist before the semantic pass reads any field.
func checkExtensionKeys(raw any) *core.RefusalError {
	obj, ok := raw.(map[string]any)
	if !ok {
		return extensionRefuse(extensionsPath, wantObjectMsg, jsonKind(raw))
	}
	for _, name := range sortedObjectKeys(obj) {
		if ref := checkExtensionEntryKeys(extensionsPath+pathDot+name, obj[name]); ref != nil {
			return ref
		}
	}
	return nil
}

func checkExtensionEntryKeys(path string, raw any) *core.RefusalError {
	entry, ref := extensionObject(path, raw, extensionFields)
	if ref != nil {
		return ref
	}
	return checkExtensionToolKeys(entry, path)
}

// extensionObject reads one object of the allowlist, which holds no key
// outside fields.
func extensionObject(path string, raw any, fields []string) (map[string]any, *core.RefusalError) {
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil, extensionRefuse(path, wantObjectMsg, jsonKind(raw))
	}
	if ref := checkKeys(path, obj, fields); ref != nil {
		return nil, settingsRefusal(ref)
	}
	return obj, nil
}

func checkExtensionToolKeys(entry map[string]any, path string) *core.RefusalError {
	raw, ok := entry[extensionToolsKey]
	if !ok {
		return nil
	}
	path += pathDot + extensionToolsKey
	tools, ok := raw.(map[string]any)
	if !ok {
		return extensionRefuse(path, wantObjectMsg, jsonKind(raw))
	}
	for _, name := range sortedObjectKeys(tools) {
		if _, ref := extensionObject(path+pathDot+name, tools[name], extensionToolFields); ref != nil {
			return ref
		}
	}
	return nil
}

func extensionRefuse(path, format string, args ...any) *core.RefusalError {
	return refuse(CodeBadSettings, "%s: %s", path, fmt.Sprintf(format, args...))
}

// buildPersonalExtensions validates the allowlist, in name order.
func buildPersonalExtensions(raw any) ([]PersonalExtension, *core.RefusalError) {
	obj, ref := asObject(raw, extensionsPath)
	if ref != nil {
		return nil, settingsRefusal(ref)
	}
	if len(obj) > maxExtensions {
		return nil, extensionRefuse(extensionsPath, "%d entries, over the cap of %d", len(obj), maxExtensions)
	}
	out := make([]PersonalExtension, 0, len(obj))
	for _, name := range sortedObjectKeys(obj) {
		extension, ref := buildPersonalExtension(name, obj[name])
		if ref != nil {
			return nil, ref
		}
		out = append(out, extension)
	}
	return out, nil
}

func buildPersonalExtension(name string, raw any) (PersonalExtension, *core.RefusalError) {
	var zero PersonalExtension
	path := extensionsPath + pathDot + name
	if ref := checkExtensionName(path, name); ref != nil {
		return zero, ref
	}
	entry, ref := asObject(raw, path)
	if ref != nil {
		return zero, settingsRefusal(ref)
	}
	out := PersonalExtension{Name: name}
	if out.Kind, ref = extensionKind(entry, path); ref != nil {
		return zero, ref
	}
	if out.Path, out.SHA256, ref = extensionPin(entry, path); ref != nil {
		return zero, ref
	}
	if want := "verdict-" + out.Kind + "-" + name; filepath.Base(out.Path) != want {
		return zero, extensionRefuse(path+pathDot+extensionPathKey, "the program must be named %q", want)
	}
	if out.Tools, ref = extensionTools(entry, path); ref != nil {
		return zero, ref
	}
	if ref = extensionLimits(&out, entry, path); ref != nil {
		return zero, ref
	}
	return out, nil
}

func extensionKind(entry map[string]any, path string) (string, *core.RefusalError) {
	kind, ref := extensionString(entry, "kind", path)
	if ref == nil && kind != ExtensionKindEvidence {
		ref = extensionRefuse(path+".kind", "%q is not a kind verdict runs: want %q", kind, ExtensionKindEvidence)
	}
	return kind, ref
}

func checkExtensionName(path, name string) *core.RefusalError {
	if len(name) > maxExtensionName || !agentNamePattern.MatchString(name) {
		return extensionRefuse(path, "a name is lowercase letters, digits and hyphens, starts with a letter or digit, "+
			"and is at most %d characters", maxExtensionName)
	}
	return nil
}

func extensionString(entry map[string]any, key, path string) (string, *core.RefusalError) {
	raw, ok := entry[key]
	if !ok {
		return "", extensionRefuse(path+pathDot+key, "is required")
	}
	value, ok := raw.(string)
	if !ok {
		return "", extensionRefuse(path+pathDot+key, "want a string, got %s", jsonKind(raw))
	}
	return value, nil
}

// extensionPin reads one program's path and digest. A relative path would
// resolve against whatever directory a review runs in, and a program without
// a digest could be replaced without the operator saying so.
func extensionPin(entry map[string]any, path string) (program, digest string, ref *core.RefusalError) {
	if program, ref = extensionString(entry, extensionPathKey, path); ref != nil {
		return "", "", ref
	}
	if !filepath.IsAbs(program) || filepath.Clean(program) != program || strings.ContainsFunc(program, unicode.IsControl) {
		return "", "", extensionRefuse(path+pathDot+extensionPathKey,
			"want an absolute path with no . or .. element, repeated separator or control character")
	}
	if digest, ref = extensionString(entry, extensionPinKey, path); ref != nil {
		return "", "", ref
	}
	if !sha256Pattern.MatchString(digest) {
		return "", "", extensionRefuse(path+pathDot+extensionPinKey, "want 64 lowercase hexadecimal characters")
	}
	return program, digest, nil
}

func extensionTools(entry map[string]any, path string) ([]PersonalExtensionTool, *core.RefusalError) {
	raw, ok := entry[extensionToolsKey]
	if !ok {
		return []PersonalExtensionTool{}, nil
	}
	path += pathDot + extensionToolsKey
	tools, ref := asObject(raw, path)
	if ref != nil {
		return nil, settingsRefusal(ref)
	}
	if len(tools) > maxExtensionTools {
		return nil, extensionRefuse(path, "%d entries, over the cap of %d", len(tools), maxExtensionTools)
	}
	out := make([]PersonalExtensionTool, 0, len(tools))
	for _, name := range sortedObjectKeys(tools) {
		tool, ref := extensionTool(path+pathDot+name, name, tools[name])
		if ref != nil {
			return nil, ref
		}
		out = append(out, tool)
	}
	return out, nil
}

func extensionTool(path, name string, raw any) (PersonalExtensionTool, *core.RefusalError) {
	tool := PersonalExtensionTool{Name: name}
	if ref := checkExtensionName(path, name); ref != nil {
		return tool, ref
	}
	fields, shape := asObject(raw, path)
	if shape != nil {
		return tool, settingsRefusal(shape)
	}
	var ref *core.RefusalError
	tool.Path, tool.SHA256, ref = extensionPin(fields, path)
	return tool, ref
}

func extensionLimits(out *PersonalExtension, entry map[string]any, path string) *core.RefusalError {
	for _, limit := range []struct {
		dst          *int
		key          string
		fallback     int
		lowest, high int64
	}{
		{&out.TimeoutSeconds, "timeout_seconds", DefaultExtensionTimeoutSeconds, 1, maxExtensionSeconds},
		{&out.CPUSeconds, "cpu_seconds", DefaultExtensionCPUSeconds, 1, maxExtensionSeconds},
		{&out.MemoryMiB, "memory_mib", DefaultExtensionMemoryMiB, minExtensionMemoryMiB, maxExtensionMemoryMiB},
	} {
		*limit.dst = limit.fallback
		raw, ok := entry[limit.key]
		if !ok {
			continue
		}
		value, ref := boundedIntRange(raw, path+pathDot+limit.key, limit.lowest, limit.high)
		if ref != nil {
			return settingsRefusal(ref)
		}
		*limit.dst = value
	}
	return nil
}
