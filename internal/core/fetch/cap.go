package fetchcore

import (
	"cmp"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/exclude"
	"github.com/stainless-code/verdict/internal/hunks"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/noblock"
	"github.com/stainless-code/verdict/internal/shellquote"
)

// DefaultDiffCap is the fetched-diff byte cap (512000 bytes, overridable
// for deliberate exceptions only).
const DefaultDiffCap = 512000

// fetchCap carries the resolved diff cap and its provenance.
type fetchCap struct {
	// json renders the envelope's cap summary (nil when default).
	json     any
	source   string
	maxBytes int64
}

// resolveFetchCap resolves the byte cap from the effective resolution:
// flags beat environment, which beats repository scopes and shared
// defaults, which beat personal review, which beats the 512000 built-in.
// A non-built-in cap prints the » cap line and arms the envelope
// summary; malformed values refuse at parse time, never here.
func resolveFetchCap(r *session, res *config.Resolved) fetchCap {
	fc := fetchCap{maxBytes: DefaultDiffCap}
	if res == nil {
		return fc
	}
	values, origins := res.Defaults.Values, res.Defaults.Origins
	fc.maxBytes = values.MaxBytes
	origin := origins["max_bytes"]
	if origin.Layer == "" || origin.Layer == config.LayerBuiltIn {
		return fc
	}
	fc.source = origin.Source
	fmt.Fprint(r.Human, core.Msgf("» cap: %d bytes (from %s, default 512000)\n", fc.maxBytes, fc.source))
	fc.json = jq.NewObj("bytes", fc.maxBytes, keySource, fc.source)
	return fc
}

// chunkOptIn carries the resolved chunking opt-in and its source.
type chunkOptIn struct {
	source string
	active bool
}

// resolveChunkOptIn reads the chunking opt-in: an overridden cap wins
// outright (chunking disabled), else explicit --chunk wins, else the
// resolved chunk default (repository, personal review, built-in off).
// Malformed values refuse at parse time, never here.
func resolveChunkOptIn(res *config.Resolved, chunkFlag bool, capSource string) chunkOptIn {
	if capSource != "" {
		return chunkOptIn{}
	}
	if chunkFlag {
		return chunkOptIn{active: true, source: flagChunk}
	}
	if res != nil && res.Defaults.Values.Chunk {
		return chunkOptIn{active: true, source: res.Defaults.Origins["chunk"].Source}
	}
	return chunkOptIn{}
}

// checkDiffSize applies the byte cap: empty diffs warn-and-proceed; diffs
// over the cap arm chunking on the opted-in path (refusing only when a file
// over the cap cannot be sliced), else refuse diff-too-large with the
// advisory split candidates riding the envelope.
func checkDiffSize(r *session, res *config.Resolved, fullDiff string, lim fetchCap, chunkFlag bool) (chunkActive bool, err error) {
	if limits := groupLimits(res, chunkFlag); len(limits) > 0 {
		active, ref := checkGroupDiffSize(r, res, fullDiff, chunkFlag)
		if ref != nil {
			return false, ref
		}
		if allFilesGrouped(fullDiff, limits) {
			return active, nil
		}
		fallback, err := checkTotalDiffSize(r, res, fullDiff, lim, chunkFlag)
		return active || fallback, err
	}
	return checkTotalDiffSize(r, res, fullDiff, lim, chunkFlag)
}

// checkTotalDiffSize bounds a diff without complete group attribution.
func checkTotalDiffSize(r *session, res *config.Resolved, fullDiff string, lim fetchCap, chunkFlag bool) (chunkActive bool, err error) {
	fi, statErr := os.Stat(fullDiff)
	var total int64
	if statErr == nil {
		total = fi.Size()
	}
	if total > lim.maxBytes {
		active, ref := overCap(r, res, fullDiff, total, lim, chunkFlag)
		if ref != nil {
			return false, ref
		}
		return active, nil
	}
	if total == 0 {
		r.Warn("empty diff (0 bytes) — bundle kept, review proceeds on empty diff")
	}
	return false, nil
}

// overCap handles the over-cap fork: opted-in chunking slices on file
// boundaries, and inside a file over the cap by line ranges (a file that
// cannot be sliced keeps the advisory refusal with no chunks written);
// otherwise the refusal carries split candidates, led by slicing when that
// would carry the review.
func overCap(r *session, res *config.Resolved, fullDiff string, total int64, lim fetchCap, chunkFlag bool) (bool, error) {
	optIn := resolveChunkOptIn(res, chunkFlag, lim.source)
	files := readCapTable(fullDiff, r.privacy.Exclusions)
	if optIn.active && chunkPlanOK(files, lim.maxBytes) {
		// The opt-in notices own stderr in both modes (`>&2`).
		fmt.Fprint(r.Diag, core.Msgf("» chunking opted in (from %s) — slicing over-cap diff (%d bytes, cap %d) into cap-sized chunks\n",
			optIn.source, total, lim.maxBytes))
		return true, nil
	}
	paths, blocked := oversized(files.planned, nil, lim.maxBytes)
	if optIn.active {
		fmt.Fprint(r.Diag, core.Msgf("» chunking opted in (from %s) — single file over cap%s, keeping the advisory refusal "+
			"(split the range or narrow, or override the cap deliberately)\n",
			optIn.source, blockedTail(blocked)))
	}
	if withheldExcess(files, nil, lim.maxBytes) {
		refusal := &core.RefusalError{
			Code: codeDiffTooLarge, Message: core.Msgf(msgWithheldExcess, total, lim.maxBytes),
			Candidates: []any{},
		}
		return false, refusal
	}
	refusal := &core.RefusalError{Code: codeDiffTooLarge, Message: core.Msgf(
		"diff %d bytes exceeds cap %d bytes — split the range (fetch-local --range/--base, fetch --base-sha) "+
			"or exclude files with --ignore <glob>, then re-fetch (override deliberate exceptions only: "+
			"REVIEW_MAX_BYTES=<n> or the typed max_bytes default)\n"+diffFitNext, total, lim.maxBytes)}
	refusal.Candidates = suggestSplits(files.planned)
	// An overridden cap turns chunking off, so only the built-in one can offer.
	if !optIn.active && lim.source == "" {
		offerSlices(refusal, files.planned, paths)
	}
	printSplitCandidates(r, refusal.Candidates)
	return false, refusal
}

// codeDiffTooLarge is the refusal code of every over-cap refusal.
const codeDiffTooLarge = "diff-too-large"

// withheldExcess reports a diff that is over its cap only by files the privacy
// exclusions withhold: the files of members (all of them when nil) that remain
// fit, so ignoring or narrowing to any of them cannot bring the diff under.
func withheldExcess(files capTable, members map[string]bool, maxBytes int64) bool {
	all, _ := memberSizes(files.all, members)
	kept, keptBytes := memberSizes(files.planned, members)
	return all > kept && keptBytes <= maxBytes
}

// memberSizes counts the sections of members (all when nil) and their bytes.
func memberSizes(table []fileSlice, members map[string]bool) (n int, bytes int64) {
	for i := range table {
		if members == nil || members[table[i].path] {
			n++
			bytes += table[i].size
		}
	}
	return n, bytes
}

// withheldFitStep is what remains when no file left in the diff can be dropped.
const withheldFitStep = "split the range (fetch-local --range/--base, fetch --base-sha/--since) so each fetch carries less"

// msgWithheldExcess and msgWithheldGroupExcess are the refusals whose excess is
// all in withheld files: they offer no --ignore, because every file the diff
// still holds fits the cap.
const (
	msgWithheldExcess = "diff %d bytes exceeds cap %d bytes, but only because of files your privacy exclusions withhold — " +
		"the files left in the diff fit the cap, so --ignore cannot bring it under; split the range " +
		"(fetch-local --range/--base, fetch --base-sha) or override the cap deliberately " +
		"(REVIEW_MAX_BYTES=<n> or the typed max_bytes default)\nnext: " + withheldFitStep
	msgWithheldGroupExcess = "group %s diff %d bytes exceeds its cap %d bytes (from %s), but only because of files your " +
		"privacy exclusions withhold — the files left in the group fit the cap, so --ignore cannot bring it under; " +
		"split the range (fetch-local --range/--base, fetch --base-sha) or override the cap deliberately " +
		"(REVIEW_MAX_BYTES=<n> or the typed max_bytes default)\nnext: " + withheldFitStep
)

// blockedTail says why chunking could not slice the file, when it tried.
func blockedTail(blocked string) string {
	if blocked == "" {
		return ""
	}
	return " that cannot be sliced into line ranges (" + blocked + ")"
}

// diffFitNext is the `next:` tail every over-cap refusal carries: the only two
// exclusions that exist, and the narrowing that is not one. The ignore file is
// read from the base revision (controls snapshots it there), so a rule added on
// the reviewed head never applies.
const diffFitNext = "next: " + diffFitStep

// sliceFitNext replaces diffFitNext when chunking would carry the oversized
// files it names.
const sliceFitNext = "next: re-run fetch or fetch-local with --chunk to review %s as line-range slices, or " + diffFitStep

const diffFitStep = "fit the diff under the cap with --ignore <glob> (repeatable on fetch and fetch-local) " +
	"or a .verdict/ignore pattern committed on the base revision — the cap is measured after those exclusions. " +
	"Paths after -- on fetch-local narrow the review to the matching files — they select, they never exclude"

func printSplitCandidates(r *session, cands []any) {
	if len(cands) == 0 {
		return
	}
	fmt.Fprintln(r.Diag, "candidates (suggested scopes — re-run narrowed, nothing auto-narrowed):")
	for _, c := range cands {
		if o, ok := c.(*jq.Obj); ok {
			kind, _ := o.Get(keyKind)
			sugg, _ := o.Get(keySuggestion)
			fmt.Fprint(r.Diag, core.Msgf("- [%v] %v\n", kind, sugg))
		}
	}
}

// fileSlice is one plan unit in diff order: a file section, or one line-range
// part of a section over its cap. oldPath carries the pre-rename path when the
// section renamed it, so privacy matching sees both endpoints.
type fileSlice struct {
	part    *linePart
	path    string
	oldPath string
	text    string
	size    int64
}

// chunkFileTable reads one diff file into its slice table.
func chunkFileTable(fullDiff string) []fileSlice {
	raw, err := noblock.ReadFile(fullDiff)
	if err != nil {
		return nil
	}
	return chunkFileTableText(string(raw))
}

// chunkFileTableText derives the slice table from diff bytes already in hand,
// so a caller that filtered the diff reads it once instead of twice.
func chunkFileTableText(diffText string) []fileSlice {
	sections := hunks.Files(diffText)
	_, texts := hunks.Sections(diffText)
	out := make([]fileSlice, 0, len(sections))
	for i := range sections {
		// The section's own bytes, not File.Size, which counts a newline an
		// unterminated last line never had: the slicer and record compare these.
		out = append(out, fileSlice{path: sections[i].Path, oldPath: sections[i].OldPath, size: int64(len(texts[i])), text: texts[i]})
	}
	return out
}

// capTable is one diff read two ways: all measures the bundle, planned is what
// the chunk writer will carry.
type capTable struct {
	all     []fileSlice
	planned []fileSlice
}

// readCapTable filters through the writer's own source, so a withheld file can
// neither veto chunking nor be offered for slicing. A diff that cannot be read
// plans nothing.
func readCapTable(fullDiff string, exclusions []string) capTable {
	kept, err := chunkSourceDiff(fullDiff, exclusions)
	if err != nil {
		return capTable{}
	}
	return capTable{all: chunkFileTable(fullDiff), planned: chunkFileTableText(kept)}
}

// chunkPlanOK reports whether every planned file fits the cap or can be sliced
// to fit. A diff withheld whole still passes: its chunk list is empty.
func chunkPlanOK(files capTable, maxBytes int64) bool {
	_, blocked := oversized(files.planned, nil, maxBytes)
	return len(files.all) > 0 && blocked == ""
}

// suggestSplits offers the largest file alone, everything-but-largest (up to
// 10 files named), and a range half-split, with byte estimates. It reads the
// table the chunk writer plans from, so a withheld file is neither named nor
// counted, in the estimates or in the half. Empty when the diff holds no
// parseable slices.
func suggestSplits(planned []fileSlice) []any {
	if len(planned) == 0 {
		return []any{}
	}
	sorted := append([]fileSlice{}, planned...)
	// Largest first: numeric reverse on the size, whole-line comparison
	// breaking ties — equal sizes order by path bytes ascending.
	slices.SortFunc(sorted, compareFileSlices)
	top := sorted[0]
	var rest []string
	var restBytes int64
	for _, s := range sorted[1:] {
		rest = append(rest, s.path)
		restBytes += s.size
	}
	half := (top.size + restBytes + 1) / 2
	out := []any{
		jq.NewObj(
			keyKind, "paths", keyFiles, []any{top.path}, keyEstimated, top.size,
			keySuggestion, fmt.Sprintf("re-fetch narrowed to -- %s (~%d bytes)", narrowArg(top.path), top.size)),
	}
	if len(rest) > 0 {
		out = append(out, restSplit(top, rest, restBytes))
	}
	out = append(out, jq.NewObj(
		keyKind, modeRange, keyFiles, []any{}, keyEstimated, half,
		keySuggestion, fmt.Sprintf("split the range in half (~%d bytes each): fetch-local --range/--base, fetch --base-sha/--since", half)))
	return out
}

// narrowArg renders one diff path as the git pathspec that selects exactly
// it: git reads * ? [ and backslash as globs and a leading colon as magic, so
// such a path carries :(literal). The word is shell-quoted for the `--` that
// ends fetch-local's flags, so a space or a quote survives the paste.
func narrowArg(path string) string {
	if strings.ContainsAny(path, `*?[\`) || strings.HasPrefix(path, ":") {
		path = ":(literal)" + path
	}
	return shellquote.Arg(path)
}

func compareFileSlices(a, b fileSlice) int {
	if a.size != b.size {
		return cmp.Compare(b.size, a.size)
	}
	return strings.Compare(a.path, b.path)
}

func restSplit(top fileSlice, rest []string, restBytes int64) any {
	shown := rest
	if len(shown) > numShownPaths {
		shown = shown[:numShownPaths]
	}
	files := make([]any, len(shown))
	for i, p := range shown {
		files[i] = p
	}
	suggestion := fmt.Sprintf("re-fetch with --ignore %s (~%d bytes across %d file(s))",
		shellquote.Arg(exclude.LiteralPath(top.path)), restBytes, len(rest))
	if len(rest) > numShownPaths {
		suggestion = fmt.Sprintf("re-fetch with --ignore %s (%d files, first 10 named, ~%d bytes total)",
			shellquote.Arg(exclude.LiteralPath(top.path)), len(rest), restBytes)
	}
	return jq.NewObj(
		keyKind, "paths", keyFiles, files, keyEstimated, restBytes,
		keySuggestion, suggestion)
}
