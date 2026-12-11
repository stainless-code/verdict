package fetchcore

import (
	"fmt"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
)

type groupLimit struct {
	Files    map[string]bool
	ID       string
	Source   string
	MaxBytes int64
	chunk    bool
}

func groupLimits(res *config.Resolved, chunkFlag bool) []groupLimit {
	if res == nil {
		return nil
	}
	out := make([]groupLimit, 0, len(res.Plan.Groups))
	for i := range res.Plan.Groups {
		out = append(out, limitForGroup(res, &res.Plan.Groups[i], chunkFlag))
	}
	return out
}

func limitForGroup(res *config.Resolved, group *config.PlanGroup, chunkFlag bool) groupLimit {
	limit := groupLimit{ID: group.ID, MaxBytes: DefaultDiffCap, Files: map[string]bool{}}
	for _, path := range group.Files {
		limit.Files[path] = true
	}
	for j := range res.Files {
		if file := memberFile(&res.Files[j], limit.Files); file != nil {
			applyDefaults(&limit, file, chunkFlag)
			break
		}
	}
	return limit
}

func memberFile(file *config.FileResolution, files map[string]bool) *config.FileResolution {
	if files[file.Path] || (file.OldPath != "" && files[file.OldPath]) {
		return file
	}
	return nil
}

func applyDefaults(limit *groupLimit, file *config.FileResolution, chunkFlag bool) {
	limit.MaxBytes = file.Defaults.Values.MaxBytes
	limit.Source = file.Defaults.Origins["max_bytes"].Source
	explicit := limit.Source != "" && limit.Source != config.LayerBuiltIn
	limit.chunk = !explicit && (chunkFlag || file.Defaults.Values.Chunk)
}

func limitForPath(limits []groupLimit, path string) (groupLimit, bool) {
	for i := range limits {
		if limits[i].Files[path] {
			return limits[i], true
		}
	}
	return groupLimit{}, false
}

func groupBytes(limits []groupLimit, table []fileSlice) []int64 {
	out := make([]int64, len(limits))
	for i := range table {
		for g := range limits {
			if limits[g].Files[table[i].path] {
				out[g] += table[i].size
				break
			}
		}
	}
	return out
}

func allFilesGrouped(fullDiff string, limits []groupLimit) bool {
	for _, slice := range chunkFileTable(fullDiff) {
		if _, ok := limitForPath(limits, slice.path); !ok {
			return false
		}
	}
	return true
}

func checkGroupDiffSize(
	r *session, res *config.Resolved, fullDiff string, chunkFlag bool,
) (bool, *core.RefusalError) {
	limits := groupLimits(res, chunkFlag)
	if len(limits) == 0 {
		return false, nil
	}
	files := readCapTable(fullDiff, r.privacy.Exclusions)
	bytes := groupBytes(limits, files.all)
	chunkActive := false
	retryClears := func() bool { return chunkRetryClears(limits, bytes, files) }
	for i := range limits {
		active, ref := applyGroupCap(r, &limits[i], bytes[i], files, retryClears)
		if ref != nil {
			return false, ref
		}
		chunkActive = chunkActive || active
	}
	return chunkActive, nil
}

func applyGroupCap(
	r *session, limit *groupLimit, groupBytes int64, files capTable, retryClears func() bool,
) (bool, *core.RefusalError) {
	if limit.Source != "" && limit.Source != config.LayerBuiltIn {
		fmt.Fprint(r.Human, core.Msgf("» cap: group %s %d bytes (from %s, default 512000)\n",
			limit.ID, limit.MaxBytes, limit.Source))
	}
	if groupBytes <= limit.MaxBytes {
		return false, nil
	}
	return overGroupCap(r, limit, files, groupBytes, retryClears)
}

func overGroupCap(
	r *session, limit *groupLimit, files capTable, total int64, retryClears func() bool,
) (bool, *core.RefusalError) {
	paths, blocked := oversized(files.planned, limit.Files, limit.MaxBytes)
	eligible := limit.chunk && blocked == "" && hasMember(files.all, limit.Files)
	if !eligible {
		if limit.chunk {
			fmt.Fprint(r.Diag, core.Msgf("» chunking opted in for group %s — single file over cap%s, keeping the advisory "+
				"refusal (split the range or narrow, or override the cap deliberately)\n", limit.ID, blockedTail(blocked)))
		}
		ref := groupCapRefusal(limit, total, files)
		if offersSlices(limit) && retryClears() {
			offerSlices(ref, files.planned, paths)
		}
		printSplitCandidates(r, ref.Candidates)
		return false, ref
	}
	fmt.Fprint(r.Diag, core.Msgf("» chunking opted in for group %s — slicing that group's over-cap diff (%d bytes, cap %d)\n",
		limit.ID, total, limit.MaxBytes))
	return true, nil
}

func offersSlices(limit *groupLimit) bool {
	return !limit.chunk && builtInCap(limit.Source)
}

func builtInCap(source string) bool {
	return source == "" || source == config.LayerBuiltIn
}

func chunkRetryClears(limits []groupLimit, bytes []int64, files capTable) bool {
	for i := range limits {
		if bytes[i] <= limits[i].MaxBytes {
			continue
		}
		_, blocked := oversized(files.planned, limits[i].Files, limits[i].MaxBytes)
		if blocked != "" || !builtInCap(limits[i].Source) {
			return false
		}
	}
	return true
}

func hasMember(table []fileSlice, files map[string]bool) bool {
	return slices.ContainsFunc(table, func(s fileSlice) bool { return files[s.path] })
}

func groupCapRefusal(limit *groupLimit, total int64, files capTable) *core.RefusalError {
	if withheldExcess(files, limit.Files, limit.MaxBytes) {
		return &core.RefusalError{Code: codeDiffTooLarge, Candidates: []any{}, Message: core.Msgf(
			msgWithheldGroupExcess, limit.ID, total, limit.MaxBytes, orEmptyCapSource(limit.Source))}
	}
	cands := splitCandidatesFor(files.planned, limit.Files)
	refusal := &core.RefusalError{Code: codeDiffTooLarge, Message: core.Msgf(
		"group %s diff %d bytes exceeds its cap %d bytes (from %s) — split the range "+
			"(fetch-local --range/--base, fetch --base-sha) or exclude files with --ignore <glob>, then re-fetch "+
			"(override deliberate exceptions only: REVIEW_MAX_BYTES=<n> or the typed max_bytes default)\n"+diffFitNext,
		limit.ID, total, limit.MaxBytes, orEmptyCapSource(limit.Source))}
	refusal.Candidates = cands
	return refusal
}

func orEmptyCapSource(source string) string {
	if source == "" {
		return config.LayerBuiltIn
	}
	return source
}

func splitCandidatesFor(planned []fileSlice, files map[string]bool) []any {
	members := make([]fileSlice, 0, len(planned))
	for i := range planned {
		if files[planned[i].path] {
			members = append(members, planned[i])
		}
	}
	return suggestSplits(members)
}

func capSummarySource(limits []groupLimit) string {
	sources := make([]string, 0, len(limits))
	for i := range limits {
		source := limits[i].Source
		if source == "" || source == config.LayerBuiltIn {
			continue
		}
		if !slices.Contains(sources, source) {
			sources = append(sources, source)
		}
	}
	if len(sources) == 0 {
		return "per-group: built-in defaults"
	}
	return "per-group: " + strings.Join(sources, ", ")
}
