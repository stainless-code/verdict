package readcommon

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/noblock"
	"github.com/stainless-code/verdict/internal/untrusted"
)

const contextManifestCap = 2097152

// ContextEntry is one source record from a bundle's context.json manifest.
type ContextEntry struct {
	Source string `json:"source"`
	Role   string `json:"role"`
}

// ContextEntries reads the source names and roles from context.json.
func ContextEntries(dir string) []ContextEntry {
	f, err := noblock.OpenRegular(filepath.Join(dir, "context.json"))
	if err != nil {
		return nil
	}
	defer f.Close()
	var rows []ContextEntry
	if err := json.NewDecoder(io.LimitReader(f, contextManifestCap)).Decode(&rows); err != nil {
		return nil
	}
	return rows
}

// HasSpec reports a bundle with a specification. Without one, no point can be
// met or missed, whatever a review says about points of its own. A list of
// sources that cannot be read may name one.
func HasSpec(dir string) bool {
	entries := ContextEntries(dir)
	if len(entries) == 0 {
		raw, err := noblock.ReadFile(filepath.Join(dir, "context.json"))
		return err == nil && strings.TrimSpace(string(raw)) != "[]" || err != nil && !errors.Is(err, fs.ErrNotExist)
	}
	return slices.ContainsFunc(entries, func(entry ContextEntry) bool { return entry.Role == "spec" })
}

// ContextBlock is one source of the context text with its place in the file.
type ContextBlock struct {
	Body  string
	Index int
}

// ContextBlocks reads the sources of one role from context.txt.
func ContextBlocks(dir, role string) []ContextBlock {
	raw, err := noblock.ReadFile(filepath.Join(dir, "context.txt"))
	if err != nil {
		return nil
	}
	roles := make(map[string]string)
	for _, entry := range ContextEntries(dir) {
		roles[entry.Source] = entry.Role
	}
	var blocks []ContextBlock
	for i, lines := range contextBlockLines(string(raw)) {
		if len(lines) > 0 && roles[lines[0]] == role {
			blocks = append(blocks, ContextBlock{Index: i, Body: strings.Join(lines[1:], "\n")})
		}
	}
	return blocks
}

func contextBlockLines(text string) [][]string {
	const (
		openPrefix  = "<<<UNTRUSTED "
		closePrefix = "<<<END UNTRUSTED "
	)
	var blocks [][]string
	var current []string
	inBlock := false
	for line := range strings.SplitSeq(text, "\n") {
		switch {
		case strings.HasPrefix(line, closePrefix):
			blocks = append(blocks, current)
			current, inBlock = nil, false
		case strings.HasPrefix(line, openPrefix):
			current, inBlock = nil, true
		case inBlock:
			current = append(current, line)
		}
	}
	return blocks
}

// ContextSources lists the source names in an explicitly fetched bundle.
func ContextSources(dir string) []string {
	rows := ContextEntries(dir)
	var out []string
	for _, row := range rows {
		out = append(out, row.Source)
	}
	return out
}

// SourcesLine renders finding citations on one line.
func SourcesLine(value any) string {
	entry, ok := value.(*jq.Obj)
	if !ok || entry == nil {
		return ""
	}
	raw, _ := entry.Get("sources")
	items := contextArray(raw)
	var sources []string
	for _, item := range items {
		if s, ok := item.(string); ok {
			sources = append(sources, untrusted.InlineProse(s))
		}
	}
	if len(sources) == 0 {
		return ""
	}
	return "Sources used: " + strings.Join(sources, ", ")
}

// WarnContextSources keeps unrecognized citations advisory.
func WarnContextSources(dir string, review *jq.Obj, warn func(string)) {
	known := ContextSources(dir)
	raw, _ := review.Get("findings")
	comments := contextArray(raw)
	for _, comment := range comments {
		obj, ok := comment.(*jq.Obj)
		if !ok {
			continue
		}
		raw, _ := obj.Get("sources")
		items := contextArray(raw)
		warnUnknownSources(known, items, warn)
	}
}

func contextArray(v any) []any {
	items, ok := v.([]any)
	if !ok {
		return nil
	}
	return items
}

func warnUnknownSources(known []string, items []any, warn func(string)) {
	for _, item := range items {
		if s, ok := item.(string); ok && !slices.Contains(known, s) {
			warn("unknown context source: " + strings.Join(strings.Fields(s), " "))
		}
	}
}

// ContextLine lists handed-over evidence for human reports.
func ContextLine(dir string) []string {
	sources := ContextSources(dir)
	if len(sources) == 0 {
		return nil
	}
	return []string{"Context used: " + strings.Join(sources, ", ")}
}

// CitationLines returns the optional citation line.
func CitationLines(entry any) []string {
	if line := SourcesLine(entry); line != "" {
		return []string{line}
	}
	return nil
}
