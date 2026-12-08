package fetchcore

import (
	"fmt"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/hunks"
	"github.com/stainless-code/verdict/internal/jq"
)

// linePart is one line-range slice of a file over its cap: the plan unit that
// is smaller than a file.
type linePart struct {
	text     string
	old      hunks.Span
	added    hunks.Span
	capBytes int64
	index    int
	of       int
}

// describe names the part by the file's own line numbers, the words both
// checklists carry.
func (p *linePart) describe() string {
	words := []string{fmt.Sprintf("slice %d/%d", p.index, p.of)}
	if p.added != (hunks.Span{}) {
		words = append(words, fmt.Sprintf("new lines %d-%d", p.added.Start, p.added.End))
	}
	if p.old != (hunks.Span{}) {
		words = append(words, fmt.Sprintf("old lines %d-%d", p.old.Start, p.old.End))
	}
	return strings.Join(words, ", ")
}

func (p *linePart) json(path string) any {
	return jq.NewObj(
		"file", path,
		"part", p.index,
		"of", p.of,
		"cap_bytes", p.capBytes,
		"new_lines", spanJSON(p.added),
		"old_lines", spanJSON(p.old),
	)
}

func spanJSON(s hunks.Span) any {
	if s == (hunks.Span{}) {
		return nil
	}
	return jq.NewObj("start", s.Start, "end", s.End)
}

// oversized reports the files over maxBytes among members (every file when
// members is nil). blocked names the first that cannot be sliced, with why.
func oversized(table []fileSlice, members map[string]bool, maxBytes int64) (paths []string, blocked string) {
	for i := range table {
		if (members != nil && !members[table[i].path]) || table[i].size <= maxBytes {
			continue
		}
		if _, err := hunks.SliceSection(table[i].text, maxBytes); err != nil {
			return nil, impactSafe(table[i].path) + ": " + err.Error()
		}
		paths = append(paths, table[i].path)
	}
	return paths, ""
}

// sliceOversized replaces each file over its own cap with its line-range
// parts, so the packer plans them like any other unit. It reads the table the
// privacy exclusions already filtered, so a part never carries withheld text.
func sliceOversized(table []fileSlice, limits []groupLimit, maxBytes int64) []fileSlice {
	out := make([]fileSlice, 0, len(table))
	for _, file := range table {
		capBytes := maxBytes
		if len(limits) > 0 {
			capBytes, _ = sliceCap(file, limits, maxBytes)
		}
		out = append(out, partsOf(file, capBytes)...)
	}
	return out
}

// partsOf returns the plan units of one file. A file that cannot be sliced
// stays whole: the cap gate already refused it.
func partsOf(file fileSlice, capBytes int64) []fileSlice {
	if file.size <= capBytes {
		return []fileSlice{file}
	}
	parts, err := hunks.SliceSection(file.text, capBytes)
	if err != nil {
		return []fileSlice{file}
	}
	out := make([]fileSlice, len(parts))
	for i := range parts {
		out[i] = file
		out[i].size = int64(len(parts[i].Text))
		out[i].part = &linePart{
			text: parts[i].Text, old: parts[i].Old, added: parts[i].New,
			capBytes: capBytes, index: i + 1, of: len(parts),
		}
	}
	return out
}

// reviewable keeps the paths the privacy exclusions leave in the review, with
// their summed bytes.
func reviewable(table []fileSlice, paths, exclusions []string) (kept []string, total int64) {
	for i := range table {
		file := table[i]
		if slices.Contains(paths, file.path) && !config.ExcludedEndpoint(file.path, file.oldPath, exclusions) {
			kept = append(kept, file.path)
			total += file.size
		}
	}
	return kept, total
}

// sliceNames renders the oversized paths a refusal offers to slice.
func sliceNames(paths []string) string {
	shown := paths[:min(len(paths), numShownPaths)]
	safe := make([]string, len(shown))
	for i, p := range shown {
		safe[i] = impactSafe(p)
	}
	names := strings.Join(safe, ", ")
	if more := len(paths) - len(shown); more > 0 {
		names += fmt.Sprintf(" and %d more", more)
	}
	return names
}

// offerSlices turns an over-cap refusal into one whose first step is the
// chunked re-run that slices the named files. A withheld file is never offered:
// the chunked run would drop it, not review it.
func offerSlices(ref *core.RefusalError, table []fileSlice, paths, exclusions []string) {
	paths, total := reviewable(table, paths, exclusions)
	if len(paths) == 0 {
		return
	}
	files := make([]any, len(paths))
	for i, p := range paths {
		files[i] = p
	}
	names := sliceNames(paths)
	ref.SliceOffered = true
	head := core.Trusted(strings.TrimSuffix(ref.Message, diffFitNext))
	ref.Message = core.Msgf("%s"+sliceFitNext, head, names)
	ref.Candidates = append([]any{jq.NewObj(
		keyKind, "slice", keyFiles, files, keyEstimated, total,
		keySuggestion, fmt.Sprintf("re-fetch with --chunk to review %s as line-range slices (~%d bytes)", names, total),
	)}, ref.Candidates...)
}

// slicedFiles lists the paths the plan carries as parts, in plan order.
func slicedFiles(plan []chunkEntry) []any {
	var out []any
	for _, ch := range plan {
		for _, m := range ch.members {
			if m.part != nil && m.part.index == 1 {
				out = append(out, m.path)
			}
		}
	}
	return out
}

// chunkMembers renders one chunk's file list and, when it holds any, the line
// ranges it carries.
func chunkMembers(ch chunkEntry) (files, parts []any) {
	files = make([]any, len(ch.members))
	for j, m := range ch.members {
		files[j] = m.path
		if m.part != nil {
			parts = append(parts, m.part.json(m.path))
		}
	}
	return files, parts
}

// sliceSection renders the bundle checklist's slice rows, one per part.
func sliceSection(plan []chunkEntry) string {
	var sb strings.Builder
	sb.WriteString("## slices (a file over the cap, reviewed as line ranges: read every listed chunk)\n")
	for _, ch := range plan {
		for _, m := range ch.members {
			if m.part != nil {
				fmt.Fprintf(&sb, "- %s: %s %s\n", ch.name, impactSafe(m.path), m.part.describe())
			}
		}
	}
	return sb.String()
}

// announceSlices tells the operator which files became line ranges.
func announceSlices(plan []chunkEntry) []string {
	var out []string
	for _, ch := range plan {
		for _, m := range ch.members {
			if m.part != nil && m.part.index == 1 {
				out = append(out, core.Msgf("» sliced %s into %d line-range slices\n", impactSafe(m.path), m.part.of))
			}
		}
	}
	return out
}
