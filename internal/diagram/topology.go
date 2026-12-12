package diagram

import (
	"cmp"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/stainless-code/verdict/internal/hunks"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/noblock"
	"github.com/stainless-code/verdict/internal/overrides"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/untrusted"
)

const (
	maxTopoNodes = 60
	maxTopoEdges = 60
	// maxTopoBytes is the hard ceiling one rendered block may occupy: well
	// under GitHub's 65,536-byte body limit, so a body split can never land
	// inside the <details> region or its mermaid fence.
	maxTopoBytes       = 12000
	maxTopoLabel       = 180
	labelEllipsis      = "..."
	countDigits        = 19
	topologySummary    = "Change topology (computed from the diff)"
	mermaidIndent      = "    "
	notePrefix         = "%% "
	noteSuffix         = " omitted (bundle order)"
	filesOmittedSuffix = " more files"
	edgesOmittedSuffix = " more edges"
	noteJoin           = " and "
	blockTail          = newline + "```" + newline + newline + "</details>"
	newline            = "\n"
)

const maxNoteBytes = len(newline+mermaidIndent+notePrefix) + 2*countDigits +
	len(filesOmittedSuffix) + len(noteJoin) + len(edgesOmittedSuffix) + len(noteSuffix)

const (
	prJSONFile   = "/PR.json"
	fullDiffFile = "/full.diff"
	hunksTSVFile = "/hunks.tsv"
	rolesTxtFile = "/roles.txt"
)

const (
	quoteMark      = "\""
	slashSep       = "/"
	tabSep         = "\t"
	hashSpace      = "## "
	dashSpace      = "- "
	newMarker      = "NEW"
	nullPath       = "null"
	usesLabel      = "uses "
	validatesLabel = "validates "
)

// File is one changed file: the row both surfaces render, carrying the stable
// id its node uses and, for a renamed file, the path it came from.
type File struct {
	ID, Path, Role string
	PreviousPath   string
	Adds, Dels     int
	Hunks          int
}

// Edge is one derived relation between two changed files. Only an added diff
// line that names another changed file yields one; nothing is invented.
type Edge struct {
	From, To, Label string
}

// Bundle is the deterministic input every topology surface renders.
type Bundle struct {
	Files     []File
	Added     [][2]string
	DiffBytes int
	FileCount int
}

// LoadBundle reads one bundle directory into the rows, added lines, and gate
// measurements every topology surface renders. The reader stays tolerant by
// design: PR.json may be absent, truncated, or carry counts as strings, and
// the diff headers are then the file list.
func LoadBundle(dir string) Bundle {
	diff := readDiff(dir)
	files := hunks.Files(diff)
	b := Bundle{Files: fileRows(dir, files), Added: addedLines(files), DiffBytes: len(diff)}
	b.FileCount = bundleFileCount(dir, files)
	return b
}

func readDiff(dir string) string {
	raw, err := noblock.ReadFile(dir + fullDiffFile)
	if err != nil {
		return ""
	}
	return string(raw)
}

func bundleFileCount(dir string, files []hunks.File) int {
	if regularFile(dir + prJSONFile) {
		if n, ok := prFilesLength(dir + prJSONFile); ok {
			return n
		}
	}
	return len(files)
}

func fileRows(dir string, files []hunks.File) []File {
	paths := bundlePaths(dir, files)
	backfillPrevious(paths, files)
	roles := bundleRoles(dir, paths)
	hunksByPath := bundleHunkCounts(dir, files)
	rows := make([]File, 0, len(paths))
	for i, p := range paths {
		role := roles[p.path]
		if role == "" {
			role = readcommon.PathRole(p.path)
		}
		rows = append(rows, File{
			ID:           "F" + strconv.Itoa(i+1),
			Path:         p.path,
			PreviousPath: p.prev,
			Role:         role,
			Adds:         p.adds,
			Dels:         p.dels,
			Hunks:        hunksByPath[p.path],
		})
	}
	return rows
}

func bundlePaths(dir string, files []hunks.File) []pathRow {
	if regularFile(dir + prJSONFile) {
		if rows, ok := prPathRows(dir + prJSONFile); ok {
			return rows
		}
	}
	return pathsFromFiles(files)
}

func backfillPrevious(rows []pathRow, files []hunks.File) {
	renames := diffRenames(files)
	for i := range rows {
		if rows[i].prev == "" {
			rows[i].prev = renames[rows[i].path]
		}
	}
}

func diffRenames(files []hunks.File) map[string]string {
	renames := make(map[string]string, len(files))
	for i := range files {
		source := files[i].PreviousPath
		if source != "" && files[i].Path != "" && source != files[i].Path {
			renames[files[i].Path] = source
		}
	}
	return renames
}

func bundleHunkCounts(dir string, files []hunks.File) map[string]int {
	if counts, ok := readHunkCounts(dir + hunksTSVFile); ok {
		return counts
	}
	counts := make(map[string]int, len(files))
	for i := range files {
		counts[files[i].Path] += files[i].HunkCount
	}
	return counts
}

func addedLines(files []hunks.File) [][2]string {
	var rows [][2]string
	for i := range files {
		f := &files[i]
		if f.Path == "" {
			continue
		}
		for _, ln := range f.AddedLines {
			rows = append(rows, [2]string{f.Path, ln})
		}
	}
	return rows
}

// Thresholds returns the walkthrough gate this override set names: the file
// count and diff bytes a bundle must exceed to read as large. A fragment this
// caller cannot read falls back to the built-in numbers, so a malformed or
// absent override never changes what "large" means.
func Thresholds(ref overrides.Set) (files, bytes int) {
	files, bytes = overrides.DefaultThresholds()
	if f, n, err := ref.Thresholds(); err == nil {
		files, bytes = f, n
	}
	return files, bytes
}

// Large reports whether the bundle crosses the walkthrough thresholds: more
// than the configured file count or more than the configured diff bytes. A
// fragment this caller cannot read falls back to the built-in numbers.
func Large(b Bundle, ref overrides.Set) bool {
	files, bytes := Thresholds(ref)
	return b.FileCount > files || b.DiffBytes > bytes
}

// Edges derives uses/validates relations from added diff lines that name
// another file in the same list, deduped per (source, target) pair.
func Edges(files []File, added [][2]string) []Edge {
	if len(added) == 0 {
		return nil
	}
	freq, index := edgeTargets(files)
	mentions := newMentionIndex(files, freq)
	seen := map[[2]int]bool{}
	cands := make([]int, 0, mentionCandidateCap)
	var edges []Edge
	for _, add := range added {
		cur, ok := index[add[0]]
		if !ok {
			continue
		}
		cands = mentions.candidates(add[1], cands[:0])
		edges = appendMentionEdges(edges, files, freq, seen, cur, cands)
	}
	return edges
}

// Block renders the collapsed topology block: the PR head node, one node per
// file in bundle order, then the derived edges, or "" when no file is left to
// draw. Nodes and edges are taken in bundle order until they no longer fit
// maxTopoBytes, and edges derive from the nodes actually kept, so a truncated
// block never points at a node it does not render and never loses its fences.
func Block(b Bundle, prSlug string) string {
	if len(b.Files) == 0 {
		return ""
	}
	lines := blockHead(b.Files, prSlug)
	budget := maxTopoBytes - len(blockTail) - maxNoteBytes
	used := len(strings.Join(lines, newline))
	nodes, used, filesOmitted := fitNodes(b.Files, budget, used)
	edges, _, edgesOmitted := fitEdges(Edges(nodes, b.Added), budget, used)
	for i := range nodes {
		lines = append(lines, nodeLine(&nodes[i]))
	}
	for _, edge := range edges {
		lines = append(lines, edgeLine(edge))
	}
	if note := omittedNote(filesOmitted, edgesOmitted); note != "" {
		lines = append(lines, mermaidIndent+note)
	}
	return strings.Join(append(lines, "```", "", "</details>"), newline)
}

func blockHead(rows []File, prSlug string) []string {
	return []string{
		"<details>", "<summary>" + topologySummary + "</summary>", "",
		"```mermaid", "flowchart TD", topologyHead(rows, prSlug),
	}
}

func fitNodes(files []File, budget, used int) ([]File, int, int) {
	kept := 0
	for kept < len(files) && kept < maxTopoNodes {
		cost := len(newline + nodeLine(&files[kept]))
		if used+cost > budget {
			break
		}
		used += cost
		kept++
	}
	return files[:kept], used, len(files) - kept
}

func fitEdges(edges []Edge, budget, used int) ([]Edge, int, int) {
	kept := 0
	for kept < len(edges) && kept < maxTopoEdges {
		cost := len(newline + edgeLine(edges[kept]))
		if used+cost > budget {
			break
		}
		used += cost
		kept++
	}
	return edges[:kept], used, len(edges) - kept
}

func nodeLine(node *File) string {
	return mermaidIndent + "PR --> " + node.ID + "[\"" + node.ID + " " +
		topoLabel(Sanitize(baseName(node.Path))) + "\"]"
}

func edgeLine(edge Edge) string {
	return mermaidIndent + edge.From + " -->|\"" + topoLabel(Sanitize(edge.Label)) + "\"| " + edge.To
}

func topoLabel(label string) string {
	if len(label) <= maxTopoLabel {
		return label
	}
	cut := maxTopoLabel - len(labelEllipsis)
	for cut > 0 && !utf8.RuneStart(label[cut]) {
		cut--
	}
	return label[:cut] + labelEllipsis
}

func topologyHead(rows []File, prSlug string) string {
	return mermaidIndent + "PR[\"" + Sanitize(prName(prSlug)) + " +" + strconv.Itoa(sumAdds(rows)) + "/-" +
		strconv.Itoa(sumDels(rows)) + "\"]"
}

func omittedNote(files, edges int) string {
	var parts []string
	if files > 0 {
		parts = append(parts, strconv.Itoa(files)+filesOmittedSuffix)
	}
	if edges > 0 {
		parts = append(parts, strconv.Itoa(edges)+edgesOmittedSuffix)
	}
	if len(parts) == 0 {
		return ""
	}
	return notePrefix + strings.Join(parts, noteJoin) + noteSuffix
}

// Sanitize neutralizes the characters that would break a mermaid label or a
// markdown table cell, a line break included.
func Sanitize(s string) string {
	s = strings.ReplaceAll(untrusted.Line(s), quoteMark, "'")
	s = strings.ReplaceAll(s, "|", ":")
	s = strings.ReplaceAll(s, "<", "‹")
	return strings.ReplaceAll(s, "`", "'")
}

func regularFile(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular()
}

func prFilesLength(path string) (int, bool) {
	m, ok := prFilesMap(path)
	if !ok {
		return 0, false
	}
	files, ok := m["files"]
	if !ok || files == nil {
		return 0, true
	}
	return filesLength(files)
}

func prFilesMap(path string) (map[string]any, bool) {
	raw, err := noblock.ReadFile(path)
	if err != nil {
		return nil, false
	}
	doc, err := jq.Decode(raw)
	if err != nil {
		return nil, false
	}
	m, ok := jq.AsMap(doc)
	if !ok {
		return nil, false
	}
	return m, true
}

func filesLength(files any) (int, bool) {
	switch t := files.(type) {
	case []any:
		return len(t), true
	case string:
		return len([]rune(t)), true
	case map[string]any:
		return len(t), true
	case bool:
		return 0, false
	default:
		return numericFilesLength(files)
	}
}

func numericFilesLength(files any) (int, bool) {
	f, ok := readcommon.NumVal(files)
	if !ok {
		return 0, false
	}
	return int(max(f, -f)), true
}

type pathRow struct {
	path       string
	prev       string
	adds, dels int
}

type filesDisposition int

const (
	filesMissing filesDisposition = iota
	filesPresent
	filesTruncate
)

func prPathRows(path string) ([]pathRow, bool) {
	list, disposition := prFilesList(path)
	switch disposition {
	case filesMissing:
		return nil, false
	case filesTruncate:
		return nil, true
	case filesPresent:
		if len(list) == 0 {
			return nil, false
		}
		return buildPathRows(list)
	}
	return nil, false
}

func prFilesList(path string) ([]any, filesDisposition) {
	m, ok := prFilesMap(path)
	if !ok {
		return nil, filesMissing
	}
	return filesDispositionOf(m)
}

func filesDispositionOf(m map[string]any) ([]any, filesDisposition) {
	files, ok := m["files"]
	if !ok || files == nil {
		return nil, filesMissing
	}
	list, ok := files.([]any)
	if !ok {
		return nil, nonArrayDisposition(files)
	}
	return list, filesPresent
}

func nonArrayDisposition(files any) filesDisposition {
	if emptyFilesValue(files) {
		return filesMissing
	}
	return filesTruncate
}

func buildPathRows(list []any) ([]pathRow, bool) {
	var rows []pathRow
	for _, f := range list {
		row, ok := prPathRow(f)
		if !ok {
			return nil, true
		}
		rows = append(rows, row)
	}
	return rows, true
}

func prPathRow(f any) (pathRow, bool) {
	fm, ok := f.(map[string]any)
	if !ok && f != nil {
		return pathRow{}, false
	}
	if fm == nil {
		return pathRow{path: nullPath}, true
	}
	row := pathRow{
		path: jq.Str(fm["path"]),
		adds: digitsOrZero(jq.Str(fm["additions"])),
		dels: digitsOrZero(jq.Str(fm["deletions"])),
	}
	row.prev = previousName(fm["previous_filename"], row.path)
	return row, true
}

func previousName(value any, path string) string {
	prev, ok := value.(string)
	if !ok || prev == "" || prev == path {
		return ""
	}
	return prev
}

func emptyFilesValue(files any) bool {
	switch t := files.(type) {
	case string:
		return len([]rune(t)) == 0
	case map[string]any:
		return len(t) == 0
	case bool:
		return false
	default:
		if f, ok := readcommon.NumVal(files); ok {
			return max(f, -f) == 0
		}
		return false
	}
}

func digitsOrZero(s string) int {
	if !readcommon.IsDigits(s) {
		return 0
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return n
	}
	return n
}

func bundleRoles(dir string, paths []pathRow) map[string]string {
	roles := map[string]string{}
	if regularFile(dir + rolesTxtFile) {
		raw, err := noblock.ReadFile(dir + rolesTxtFile)
		if err == nil {
			parseRolesMap(string(raw), roles)
		}
		return roles
	}
	for _, p := range paths {
		roles[p.path] = readcommon.PathRole(p.path)
	}
	return roles
}

func parseRolesMap(text string, roles map[string]string) {
	current := ""
	for ln := range strings.SplitSeq(text, newline) {
		current = parseRolesLine(ln, roles, current)
	}
}

func parseRolesLine(ln string, roles map[string]string, current string) string {
	if rest, ok := strings.CutPrefix(ln, hashSpace); ok {
		if fields := strings.Fields(rest); len(fields) > 0 {
			return fields[0]
		}
		return ""
	}
	if rest, ok := strings.CutPrefix(ln, dashSpace); ok {
		roles[rest] = current
	}
	return current
}

func readHunkCounts(path string) (map[string]int, bool) {
	if !regularFile(path) {
		return nil, false
	}
	raw, err := noblock.ReadFile(path)
	if err != nil {
		return map[string]int{}, true
	}
	counts := map[string]int{}
	for ln := range strings.SplitSeq(string(raw), newline) {
		fields := strings.Split(ln, tabSep)
		if len(fields) >= 2 && fields[1] == newMarker {
			counts[fields[0]]++
		}
	}
	return counts, true
}

func pathsFromFiles(files []hunks.File) []pathRow {
	var rows []pathRow
	index := map[string]int{}
	for i := range files {
		f := &files[i]
		if f.Path == "" {
			continue
		}
		i, ok := index[f.Path]
		if !ok {
			i = len(rows)
			index[f.Path] = i
			rows = append(rows, pathRow{path: f.Path, prev: f.PreviousPath})
		}
		if rows[i].prev == "" {
			rows[i].prev = f.PreviousPath
		}
		rows[i].adds += f.Additions
		rows[i].dels += f.Deletions
	}
	return rows
}

func appendMentionEdges(
	edges []Edge, rows []File, freq map[string]int,
	seen map[[2]int]bool, cur int, cands []int,
) []Edge {
	for _, dst := range cands {
		key := [2]int{cur, dst}
		if dst == cur || seen[key] {
			continue
		}
		seen[key] = true
		edges = append(edges, Edge{
			From:  rows[cur].ID,
			To:    rows[dst].ID,
			Label: edgeLabel(&rows[cur], &rows[dst], freq),
		})
	}
	return edges
}

func edgeTargets(rows []File) (map[string]int, map[string]int) {
	freq := map[string]int{}
	index := map[string]int{}
	for i, row := range rows {
		freq[baseName(row.Path)]++
		index[row.Path] = i
	}
	return freq, index
}

type mentionIndex struct {
	names   []string
	slots   []mentionEntry
	rows    []int
	starts  []int
	shifts  []uint64
	lengths []int
	always  []int
	mask    uint64
}

type mentionEntry struct {
	hash uint64
	id   int
}

type mentionMembership struct {
	name string
	row  int
}

const (
	mentionHashBase uint64 = 0x100000001b3

	mentionIndexMin = 12

	mentionCandidateCap = 8
)

func newMentionIndex(rows []File, freq map[string]int) *mentionIndex {
	m := &mentionIndex{}
	m.collect(rows, freq)
	if len(m.names) > mentionIndexMin {
		m.index()
	}
	return m
}

func (m *mentionIndex) collect(rows []File, freq map[string]int) {
	members := make([]mentionMembership, 0, len(rows))
	for i := range rows {
		if pattern, always := mentionPattern(rows[i].Path, freq); always {
			m.always = append(m.always, i)
		} else {
			members = append(members, mentionMembership{name: pattern, row: i})
		}
	}
	m.buildRuns(members)
}

func (m *mentionIndex) buildRuns(members []mentionMembership) {
	slices.SortFunc(members, func(a, b mentionMembership) int {
		if c := strings.Compare(a.name, b.name); c != 0 {
			return c
		}
		return cmp.Compare(a.row, b.row)
	})
	m.rows = make([]int, len(members))
	m.names = make([]string, 0, len(members))
	m.starts = make([]int, 0, len(members)+1)
	for i := range members {
		if i == 0 || members[i].name != members[i-1].name {
			m.names = append(m.names, members[i].name)
			m.starts = append(m.starts, i)
		}
		m.rows[i] = members[i].row
	}
	m.starts = append(m.starts, len(members))
}

func mentionPattern(path string, freq map[string]int) (pattern string, always bool) {
	if path == "" {
		return "", true
	}
	base := baseName(path)
	switch {
	case freq[base] > 1:
		return path, false
	case base == "":
		return "", true
	default:
		return base, false
	}
}

func (m *mentionIndex) index() {
	size := 1
	for size < len(m.names)*2 {
		size <<= 1
	}
	m.mask = uint64(size - 1) //nolint:gosec // G115: size is a positive power of two.
	m.slots = make([]mentionEntry, size)
	for i := range m.slots {
		m.slots[i].id = -1
	}
	m.lengths = make([]int, 0, len(m.names))
	for id := range m.names {
		name := m.names[id]
		hash := mentionHash(name)
		slot := hash & m.mask
		for m.slots[slot].id >= 0 {
			slot = (slot + 1) & m.mask
		}
		m.slots[slot] = mentionEntry{hash: hash, id: id}
		m.lengths = append(m.lengths, len(name))
	}
	slices.Sort(m.lengths)
	m.lengths = slices.Compact(m.lengths)
	m.shifts = make([]uint64, len(m.lengths))
	for i, size := range m.lengths {
		m.shifts[i] = mentionPow(size - 1)
	}
}

func mentionPow(exp int) uint64 {
	result := uint64(1)
	base := mentionHashBase
	for exp > 0 {
		if exp&1 == 1 {
			result *= base
		}
		base *= base
		exp >>= 1
	}
	return result
}

func mentionHash(s string) uint64 {
	h := uint64(0)
	for i := range len(s) {
		h = h*mentionHashBase + uint64(s[i])
	}
	return h
}

func (m *mentionIndex) candidates(line string, dst []int) []int {
	dst = append(dst, m.always...)
	if m.slots == nil {
		dst = m.linearCandidates(line, dst)
	} else {
		dst = m.windowCandidates(line, dst)
	}
	slices.Sort(dst)
	return slices.Compact(dst)
}

func (m *mentionIndex) linearCandidates(line string, dst []int) []int {
	for id, name := range m.names {
		if strings.Contains(line, name) {
			dst = append(dst, m.rows[m.starts[id]:m.starts[id+1]]...)
		}
	}
	return dst
}

func (m *mentionIndex) windowCandidates(line string, dst []int) []int {
	for i, size := range m.lengths {
		if size > len(line) {
			break
		}
		dst = m.scanLength(line, size, m.shifts[i], dst)
	}
	return dst
}

func (m *mentionIndex) scanLength(line string, size int, shift uint64, dst []int) []int {
	hash := mentionHash(line[:size])
	for pos := 0; ; pos++ {
		dst = m.appendWindow(hash, line[pos:pos+size], dst)
		if pos+size == len(line) {
			return dst
		}
		hash = (hash-uint64(line[pos])*shift)*mentionHashBase + uint64(line[pos+size])
	}
}

func (m *mentionIndex) appendWindow(hash uint64, window string, dst []int) []int {
	for slot := hash & m.mask; ; slot = (slot + 1) & m.mask {
		entry := &m.slots[slot]
		if entry.id < 0 {
			return dst
		}
		if entry.hash == hash && m.names[entry.id] == window {
			dst = append(dst, m.rows[m.starts[entry.id]:m.starts[entry.id+1]]...)
		}
	}
}

func edgeLabel(src, dst *File, freq map[string]int) string {
	target := dst.Path
	if freq[baseName(dst.Path)] == 1 {
		target = baseName(dst.Path)
	}
	relation := usesLabel
	if src.Role == "test" || src.Role == "config" {
		relation = validatesLabel
	}
	return relation + target
}

func baseName(path string) string {
	if _, after, ok := strings.CutLast(path, slashSep); ok {
		return after
	}
	return path
}

func prName(slug string) string {
	if slug == "" {
		return "review"
	}
	for i := range len(slug) {
		if slug[i] < '0' || slug[i] > '9' {
			return "review " + slug
		}
	}
	return "PR #" + slug
}

func sumAdds(rows []File) int {
	n := 0
	for _, row := range rows {
		n += row.Adds
	}
	return n
}

func sumDels(rows []File) int {
	n := 0
	for _, row := range rows {
		n += row.Dels
	}
	return n
}
