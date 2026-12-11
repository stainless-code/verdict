package fetchcore

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/hunks"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/noblock"
	"github.com/stainless-code/verdict/internal/storepath"
)

const chunkSchemaVersion = "1"

type chunkEntry struct {
	name    string
	members []fileSlice
	estSize int64
}

func maybeWriteChunks(
	human io.Writer, dir string, maxBytes int64, chunkActive bool, limits []groupLimit,
	headSHA, baseSHA, capSrc string, exclusions []string,
) (any, error) {
	if !chunkActive {
		return nil, nil //nolint:nilnil // (nil, nil) is the gate-not-armed signal, never an error
	}
	fullDiff := dir + suffixFullDiff
	kept, kerr := chunkSourceDiff(fullDiff, exclusions)
	if kerr != nil {
		return nil, kerr
	}
	table := chunkFileTableText(kept)
	cdir := dir + "/chunks"
	_ = storepath.RemoveAll(cdir)
	if merr := storepath.MkdirAll(cdir, dirPerm); merr != nil {
		return nil, internalErrorf("could not create %s: %v", cdir, merr)
	}
	total := diffBytes(fullDiff)
	table = sliceOversized(table, limits, maxBytes)
	plan, maxBytes, capSrc := chunkPlanFor(table, limits, maxBytes, capSrc, chunkOrderAllowed(kept))
	if err := slicePlan(fullDiff, kept, cdir, plan); err != nil {
		return nil, err
	}
	n := len(plan)
	if err := writeChecklists(dir, cdir, plan); err != nil {
		return nil, err
	}
	return writeChunkManifest(human, dir, plan, maxBytes, total, n, headSHA, baseSHA, capSrc)
}

func writeChecklists(dir, cdir string, plan []chunkEntry) error {
	for i, ch := range plan {
		if err := writeChunkFiles(dir, cdir, i+1, len(plan), ch); err != nil {
			return err
		}
	}
	if len(slicedFiles(plan)) == 0 {
		return nil
	}
	return appendTOCSection(dir, sliceSection(plan))
}

func chunkSourceDiff(fullDiff string, exclusions []string) (string, error) {
	raw, err := noblock.ReadFile(fullDiff)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", internalErrorf("could not read %s: %v", fullDiff, err)
	}
	return config.WithoutExcludedSections(string(raw), exclusions), nil
}

func diffBytes(fullDiff string) int64 {
	if fi, err := os.Stat(fullDiff); err == nil {
		return fi.Size()
	}
	return 0
}

func chunkOrderAllowed(diffText string) bool {
	_, sections := hunks.Sections(diffText)
	return terminatedSections(sections)
}

func slicePlan(fullDiff, kept, cdir string, plan []chunkEntry) error {
	if serr := sliceChunks(kept, cdir, plan); serr != nil {
		cwe, _ := errors.AsType[*chunkWriteError](serr)
		if cwe != nil {
			return &core.RefusalError{Code: "chunk-write-failed", Message: core.Msgf(
				"chunk %s missing after slicing %s (re-run the fetch)", cwe.name, fullDiff)}
		}
		return serr
	}
	return nil
}

func writeChunkManifest(
	human io.Writer, dir string, plan []chunkEntry, maxBytes, total int64,
	n int, headSHA, baseSHA, capSrc string,
) (any, error) {
	headVal, baseVal := any(nil), any(nil)
	if headSHA != "" {
		headVal = headSHA
	}
	if baseSHA != "" {
		baseVal = baseSHA
	}
	capSrcVal := any(nil)
	if capSrc != "" {
		capSrcVal = capSrc
	}
	manifest := jq.NewObj(
		keySchema, chunkSchemaVersion,
		"bundle", dir,
		keyHeadSHA, headVal,
		keyBaseSHA, baseVal,
		"cap", jq.NewObj("bytes", maxBytes, keySource, capSrcVal),
		"total_bytes", total,
		"chunk_count", n,
		"chunks", chunksJSON(dir, plan),
	)
	exclusionManifest(dir, manifest)
	cdir := dir + "/chunks"
	if werr := atomic.WriteFile(cdir+"/manifest.json", []byte(jq.PrettyOrdered(manifest))); werr != nil {
		return nil, internalErrorf("could not write %s/manifest.json: %v", cdir, werr)
	}
	for _, line := range announceSlices(plan) {
		fmt.Fprint(human, line)
	}
	fmt.Fprint(human, core.Msgf("» chunked: %d chunk(s) at or under %d bytes + %s/chunks/manifest.json\n", n, maxBytes, dir))
	summary := jq.NewObj("count", n, "manifest", dir+suffixChunkManifest, "total_bytes", total)
	if sliced := slicedFiles(plan); len(sliced) > 0 {
		summary.Set("sliced_files", sliced)
	}
	return summary, nil
}

func chunkPlanFor(
	table []fileSlice, limits []groupLimit, maxBytes int64, capSrc string, reorder bool,
) ([]chunkEntry, int64, string) {
	if reorder {
		table = semanticOrder(table)
	}
	if len(limits) == 0 {
		return packChunks(table, maxBytes), maxBytes, capSrc
	}
	return packChunksWithLimits(table, limits, maxBytes, reorder), maxGroupCap(limits), capSummarySource(limits)
}

func packChunksWithLimits(table []fileSlice, limits []groupLimit, fallback int64, hoist bool) []chunkEntry {
	if !hoist {
		return packChunkRuns(table, limits, fallback)
	}
	groups := chunkGroups(table, limits, fallback)
	var plan []chunkEntry
	for i := range groups {
		plan = packGroup(plan, groups[i])
	}
	return plan
}

func packChunkRuns(table []fileSlice, limits []groupLimit, fallback int64) []chunkEntry {
	runs := chunkRuns(table, limits, fallback)
	var plan []chunkEntry
	for i := range runs {
		plan = packGroup(plan, runs[i])
	}
	return plan
}

func chunkRuns(table []fileSlice, limits []groupLimit, fallback int64) []chunkGroup {
	var runs []chunkGroup
	runID := ""
	for _, slice := range table {
		capBytes, id := sliceCap(slice, limits, fallback)
		if len(runs) == 0 || id != runID {
			runs = append(runs, chunkGroup{capBytes: capBytes})
			runID = id
		}
		runs[len(runs)-1].members = append(runs[len(runs)-1].members, slice)
	}
	return runs
}

type chunkGroup struct {
	members  []fileSlice
	capBytes int64
}

func chunkGroups(table []fileSlice, limits []groupLimit, fallback int64) []chunkGroup {
	byID := map[string]int{}
	var groups []chunkGroup
	for _, slice := range table {
		capBytes, id := sliceCap(slice, limits, fallback)
		at, seen := byID[id]
		if !seen {
			at = len(groups)
			byID[id] = at
			groups = append(groups, chunkGroup{capBytes: capBytes})
		}
		groups[at].members = append(groups[at].members, slice)
	}
	return groups
}

func packGroup(plan []chunkEntry, group chunkGroup) []chunkEntry {
	var curBytes int64
	open := false
	for _, slice := range group.members {
		if open && curBytes+slice.size > group.capBytes {
			open = false
		}
		if !open {
			plan = append(plan, chunkEntry{name: fmt.Sprintf("chunk-%02d", len(plan)+1)})
			curBytes = 0
			open = true
		}
		last := len(plan) - 1
		plan[last].members = append(plan[last].members, slice)
		plan[last].estSize += slice.size
		curBytes += slice.size
	}
	return plan
}

func sliceCap(slice fileSlice, limits []groupLimit, fallback int64) (int64, string) {
	group, known := limitForPath(limits, slice.path)
	if !known {
		return fallback, ""
	}
	return group.MaxBytes, group.ID
}

func maxGroupCap(limits []groupLimit) int64 {
	largest := int64(0)
	for i := range limits {
		if limits[i].MaxBytes > largest {
			largest = limits[i].MaxBytes
		}
	}
	if largest == 0 {
		return DefaultDiffCap
	}
	return largest
}

func packChunks(table []fileSlice, maxBytes int64) []chunkEntry {
	return packGroup(nil, chunkGroup{members: table, capBytes: maxBytes})
}

func sliceChunks(diffText, cdir string, plan []chunkEntry) error {
	if len(plan) == 0 {
		return nil
	}
	byChunk, failed := chunkSections(diffText, plan)
	if failed != "" {
		if len(slicedFiles(plan)) > 0 {
			return &chunkWriteError{name: failed}
		}
		chunkOf := chunkIndex(plan)
		byChunk = sliceLines(diffText, chunkOf, len(plan))
	}
	for i, ch := range plan {
		if err := writeChunkFile(cdir, ch, byChunk[i]); err != nil {
			return err
		}
	}
	return nil
}

func chunkSections(raw string, plan []chunkEntry) (byChunk [][]string, failed string) {
	preamble, sections := hunks.Sections(raw)
	if !terminatedSections(sections) && len(slicedFiles(plan)) == 0 {
		return nil, plan[0].name
	}
	byChunk, count, failed := assignSections(plan, sections, sectionsByPath(sections))
	if failed == "" && count != len(sections) {
		failed = plan[len(plan)-1].name
	}
	if failed != "" {
		return nil, failed
	}
	if preamble != "" {
		byChunk[0] = append([]string{preamble}, byChunk[0]...)
	}
	return byChunk, ""
}

func terminatedSections(sections []string) bool {
	for i := range sections {
		if !strings.HasSuffix(sections[i], newline) {
			return false
		}
	}
	return true
}

func sectionsByPath(sections []string) map[string][]int {
	byPath := make(map[string][]int, len(sections))
	for i := range sections {
		_, newPath := hunks.HeaderPaths(firstLine(sections[i]))
		byPath[newPath] = append(byPath[newPath], i)
	}
	return byPath
}

func assignSections(
	plan []chunkEntry, sections []string, byPath map[string][]int,
) (byChunk [][]string, count int, failed string) {
	used := make([]bool, len(sections))
	byChunk = make([][]string, len(plan))
	for i := range plan {
		for _, member := range plan[i].members {
			text, claimed, ok := placeMember(member, sections, byPath[member.path], used)
			if !ok {
				return nil, 0, plan[i].name
			}
			byChunk[i] = append(byChunk[i], text)
			count += claimed
		}
	}
	return byChunk, count, ""
}

func placeMember(member fileSlice, sections []string, candidates []int, used []bool) (text string, claimed int, ok bool) {
	if member.part != nil && member.part.index > 1 {
		return member.part.text, 0, true
	}
	at := claimSection(candidates, used)
	if at < 0 {
		return "", 0, false
	}
	used[at] = true
	if member.part != nil {
		return member.part.text, 1, true
	}
	return sections[at], 1, true
}

func claimSection(candidates []int, used []bool) int {
	for _, at := range candidates {
		if !used[at] {
			return at
		}
	}
	return -1
}

func firstLine(section string) string {
	header, _, _ := strings.Cut(section, newline)
	return header
}

func chunkIndex(plan []chunkEntry) map[string]int {
	chunkOf := map[string]int{}
	for i, ch := range plan {
		for _, m := range ch.members {
			chunkOf[m.path] = i
		}
	}
	return chunkOf
}

func sliceLines(raw string, chunkOf map[string]int, n int) [][]string {
	byChunk := make([][]string, n)
	current := 0
	for line := range strings.SplitAfterSeq(raw, "\n") {
		if line == "" {
			continue
		}
		current = chunkForLine(line, chunkOf, current)
		byChunk[current] = append(byChunk[current], line)
	}
	return byChunk
}

func writeChunkFile(cdir string, ch chunkEntry, lines []string) error {
	name := cdir + pathSep + ch.name + diffSuffix
	if len(lines) == 0 {
		return &chunkWriteError{name: ch.name}
	}
	var sb strings.Builder
	for _, l := range lines {
		sb.WriteString(l)
	}
	if err := atomic.WriteFile(name, []byte(sb.String())); err != nil {
		return internalErrorf("could not write %s: %v", name, err)
	}
	return nil
}

type chunkWriteError struct {
	name string
}

func (e *chunkWriteError) Error() string { return "chunk " + e.name + " missing" }

func writeChunkFiles(dir, cdir string, i, n int, ch chunkEntry) error {
	var sb strings.Builder
	fmt.Fprintf(&sb, "# Chunk %d/%d for %s — read ranges as coverage checklist\n\n", i, n, dirBase(dir))
	for _, l := range chunkHeaderLines(cdir + pathSep + ch.name + diffSuffix) {
		sb.WriteString(l + newline)
	}
	sb.WriteString("\n## files\n")
	for _, m := range ch.members {
		fmt.Fprintf(&sb, "- %s (%d bytes)", m.path, m.size)
		if m.part != nil {
			sb.WriteString(" " + m.part.describe())
		}
		sb.WriteString(newline)
	}
	if werr := atomic.WriteFile(cdir+pathSep+ch.name+".toc.txt", []byte(sb.String())); werr != nil {
		return internalErrorf("could not write chunk toc: %v", werr)
	}
	paths := make([]string, len(ch.members))
	for j, m := range ch.members {
		paths[j] = m.path
	}
	return atomic.WriteFile(cdir+pathSep+ch.name+".roles.txt", []byte(rolesForPaths(paths)))
}

func chunkHeaderLines(path string) []string {
	raw, err := noblock.ReadFile(path)
	if err != nil {
		return []string{noChunkHeaders}
	}
	sections := hunks.Files(string(raw))
	out := make([]string, 0, len(sections))
	for i := range sections {
		out = append(out, sections[i].HeaderIndex())
	}
	if len(out) == 0 {
		return []string{noChunkHeaders}
	}
	return out
}

const noChunkHeaders = "(no diff headers?)"

func dirBase(dir string) string {
	if _, after, ok := strings.CutLast(dir, pathSep); ok {
		return after
	}
	return dir
}

func chunksJSON(dir string, plan []chunkEntry) []any {
	out := make([]any, 0, len(plan))
	total := 0
	for _, ch := range plan {
		total += len(ch.members)
	}
	offset := 0
	for i, ch := range plan {
		files, parts := chunkMembers(ch)
		entry := jq.NewObj(
			keyIndex, i+1,
			"name", ch.name,
			keyFiles, files,
			"estimated_bytes", ch.estSize,
			"bytes", chunkActualBytes(dir, ch.name),
			gitCmdDiff, dir+suffixChunks+ch.name+diffSuffix,
			"toc", dir+suffixChunks+ch.name+".toc.txt",
			"roles", dir+suffixChunks+ch.name+".roles.txt",
		)
		if len(parts) > 0 {
			entry.Set("slices", parts)
		}
		offset += len(files)
		chunkReceipt(len(plan) > 1, len(files), total, offset).Apply(entry)
		out = append(out, entry)
	}
	return out
}

func chunkActualBytes(dir, name string) int64 {
	fi, err := os.Stat(dir + suffixChunks + name + diffSuffix)
	if err != nil {
		return 0
	}
	return fi.Size()
}

func chunkReceipt(cut bool, returned, total, offset int) *core.Truncation {
	if !cut {
		return nil
	}
	var next *int
	if offset < total {
		next = new(offset)
	}
	return core.ResultCut("chunk_cap", returned, new(total), next)
}

func chunkForLine(line string, chunkOf map[string]int, current int) int {
	if strings.HasPrefix(line, "diff --git ") {
		_, file := hunks.HeaderPaths(strings.TrimSuffix(line, "\n"))
		if idx, ok := chunkOf[file]; ok {
			return idx
		}
	}
	return current
}
