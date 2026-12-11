package config

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/spend"
)

// LensUsage is the evaluated, group-attributed lens evidence from one run
// bundle. Every field is agent self-report: the CLI never observed the
// dispatches, so a clean verdict is attestation, not tool proof.
type LensUsage struct {
	State     string           `json:"state"`
	Problem   string           `json:"problem,omitempty"`
	Groups    []LensGroupUsage `json:"groups"`
	Unknown   []string         `json:"unknown,omitempty"`
	Ambiguous []string         `json:"ambiguous,omitempty"`
}

// LensUsageState distinguishes absence, unreadable bytes, and a recorded
// attestation: absence and unreadable usage are unknown, never zero.
const (
	// LensUsageAbsent means cost.json or its lenses key was not recorded.
	LensUsageAbsent = "absent"
	// LensUsageMalformed means the record exists but cannot be read as
	// structured group entries; entries are reported, never guessed.
	LensUsageMalformed = "malformed"
	// LensUsageRecorded means the record carried structured entries.
	LensUsageRecorded = "recorded"
	// LensUsageUnbound means cost.json holds no schema-v2 record bound to
	// this capture: another run's history never certifies this run's work.
	LensUsageUnbound = "unbound"
	// LensUsageVersion means a record binds this capture by run and inputs
	// hash but declares a cost-schema version this build does not certify:
	// evidence from another version is never re-read as the current one.
	LensUsageVersion = "version-unsupported"
)

// LensGroupUsage is one plan group's counted usage. Known reports whether
// the record addressed the group at all: a capped group with Known false
// cannot be certified from silence.
type LensGroupUsage struct {
	Cap     *int     `json:"cap,omitempty"`
	GroupID string   `json:"group"`
	Label   string   `json:"label"`
	Lenses  []string `json:"lenses"`
	Count   int      `json:"count"`
	Known   bool     `json:"known"`
}

// LensViolation is one reason a profile's lens evidence is incomplete or
// over its configured cap. Reason is a stable token, Detail the human
// sentence the consumers print.
type LensViolation struct {
	GroupID string `json:"group,omitempty"`
	Label   string `json:"label,omitempty"`
	Reason  string `json:"reason"`
	Detail  string `json:"detail"`
}

// Reasons a group's lens evidence fails.
const (
	// LensOverCap means the group recorded more unique labels than its
	// configured max_lenses.
	LensOverCap = "over-cap"
	// LensUsageUnknown means a capped group has no usable recorded
	// usage: absent or unreadable is unknown, never zero.
	LensUsageUnknown = "usage-unknown"
	// LensUnbound means an entry names no plan group, so it cannot
	// attribute work to the group whose cap constrains it.
	LensUnbound = "unbound-group"
	// LensAmbiguous means the same group appears in more than one entry,
	// so its dispatch list is not a single readable attestation.
	LensAmbiguous = "ambiguous-group"
)

// EvaluateLensUsage counts unique labels for each group entry against the
// captured plan. One group entry with an empty labels list is an explicit
// zero attestation for that group, so a review can record work in one group
// and known zero in another. A group the record omits stays unknown, and an
// empty or unknown group entry satisfies no group.
func EvaluateLensUsage(plan *Plan, state string, entries []core.LensUsage) LensUsage {
	usage, groupAt := usageGroups(plan, state)
	seen := map[string]int{}
	ambiguous := map[string]bool{}
	for _, entry := range entries {
		applyLensEntry(&usage, groupAt, entry, seen, ambiguous)
	}
	usage.Ambiguous = ambiguousGroups(ambiguous)
	finaliseUsage(&usage, state, len(entries), seen, ambiguous)
	return usage
}

func usageGroups(plan *Plan, state string) (LensUsage, map[string]int) {
	usage := LensUsage{State: state}
	groupAt := map[string]int{}
	if plan == nil {
		return usage, groupAt
	}
	for i := range plan.Groups {
		group := &plan.Groups[i]
		groupAt[group.ID] = len(usage.Groups)
		usage.Groups = append(usage.Groups, LensGroupUsage{
			GroupID: group.ID,
			Label:   group.Label,
			Cap:     group.MaxLenses,
		})
	}
	return usage, groupAt
}

func applyLensEntry(usage *LensUsage, groupAt map[string]int, entry core.LensUsage,
	seen map[string]int, ambiguous map[string]bool,
) {
	at, ok := groupAt[entry.Group]
	if !ok || entry.Group == "" {
		if !slices.Contains(usage.Unknown, entry.Group) {
			usage.Unknown = append(usage.Unknown, entry.Group)
		}
		return
	}
	seen[entry.Group]++
	if seen[entry.Group] > 1 {
		ambiguous[entry.Group] = true
		return
	}
	usage.Groups[at].Lenses = uniqueLabels(entry.Labels)
}

func uniqueLabels(labels []string) []string {
	out := make([]string, 0, len(labels))
	for _, label := range labels {
		if label == "" || slices.Contains(out, label) {
			continue
		}
		out = append(out, label)
	}
	slices.Sort(out)
	return out
}

func ambiguousGroups(set map[string]bool) []string {
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for key := range set {
		out = append(out, key)
	}
	slices.Sort(out)
	return out
}

func finaliseUsage(usage *LensUsage, state string, entries int, seen map[string]int, ambiguous map[string]bool) {
	explicitZero := state == LensUsageRecorded && entries == 0
	for i := range usage.Groups {
		group := &usage.Groups[i]
		group.Count = len(group.Lenses)
		group.Known = state == LensUsageRecorded && !ambiguous[group.GroupID] &&
			(explicitZero || seen[group.GroupID] > 0)
	}
}

// Violations reports every way the recorded usage fails the plan: an
// over-cap group, a capped group whose usage is unknown, a dispatch entry
// that names no group, and a group attested twice. Unset caps never violate
// — unconfigured is uncapped.
func (u *LensUsage) Violations() []LensViolation {
	var out []LensViolation
	for i := range u.Groups {
		if violation, bad := u.groupViolation(&u.Groups[i]); bad {
			out = append(out, violation)
		}
	}
	for _, group := range u.Unknown {
		out = append(out, LensViolation{
			GroupID: group, Reason: LensUnbound,
			Detail: "lens usage names group " + strconv.Quote(group) + ", which is not in the plan — it satisfies no group",
		})
	}
	return out
}

func (u *LensUsage) groupViolation(group *LensGroupUsage) (LensViolation, bool) {
	if group.Cap == nil {
		return LensViolation{}, false
	}
	if !group.Known {
		return u.unknownViolation(group), true
	}
	if group.Count > *group.Cap {
		return LensViolation{
			GroupID: group.GroupID, Label: group.Label,
			Reason: LensOverCap, Detail: overCapDetail(group),
		}, true
	}
	return LensViolation{}, false
}

func (u *LensUsage) unknownViolation(group *LensGroupUsage) LensViolation {
	if slices.Contains(u.Ambiguous, group.GroupID) {
		return LensViolation{
			GroupID: group.GroupID, Label: group.Label,
			Reason: LensAmbiguous, Detail: ambiguousDetail(group),
		}
	}
	return LensViolation{
		GroupID: group.GroupID, Label: group.Label,
		Reason: LensUsageUnknown, Detail: u.unknownDetail(group),
	}
}

const (
	profilePrefix = "profile "
	capSentence   = " caps lenses at "
)

func (u *LensUsage) unknownDetail(group *LensGroupUsage) string {
	limit := strconv.Itoa(*group.Cap)
	switch u.State {
	case LensUsageAbsent:
		return profilePrefix + group.Label + capSentence + limit + " but cost.json recorded no lens usage — unknown, not zero"
	case LensUsageMalformed, LensUsageVersion:
		if u.Problem != "" {
			return profilePrefix + group.Label + capSentence + limit + " but " + u.Problem + " — unknown, not zero"
		}
		return profilePrefix + group.Label + capSentence + limit +
			" but cost.json lens usage is unreadable — unknown, not zero"
	case LensUsageUnbound:
		return profilePrefix + group.Label + capSentence + limit + " but cost.json holds no record bound to this run — unknown, not zero"
	default:
		return profilePrefix + group.Label + capSentence + limit + " but no recorded entry named its group — unknown, not zero"
	}
}

func ambiguousDetail(group *LensGroupUsage) string {
	return profilePrefix + group.Label + " appears in more than one lens entry — its dispatch list is ambiguous, not a readable attestation"
}

func overCapDetail(group *LensGroupUsage) string {
	return profilePrefix + group.Label + capSentence + strconv.Itoa(*group.Cap) +
		" but recorded " + strconv.Itoa(group.Count) + " unique labels"
}

// ReadLensUsage loads a bundle's lens attestation and evaluates it against
// the verified plan. A missing cost.json is absent; bytes that do not decode
// strictly are malformed; a record not bound to this capture is unbound; a
// record bound by run and inputs but declaring an unknown version is
// version-unsupported; and a bound record without a lenses list recorded
// nothing for this run. Every one of those is unknown, never zero. The
// entries are agent attestation, not observed dispatch proof.
func ReadLensUsage(rs *RunState, dir string) LensUsage {
	var plan *Plan
	if rs != nil && rs.Resolved != nil {
		plan = &rs.Resolved.Plan
	}
	entries, state, problem := readLensEntries(rs, filepath.Join(dir, "cost.json"))
	usage := EvaluateLensUsage(plan, state, entries)
	usage.Problem = problem
	return usage
}

const lensSchemaVersion = "2"

var lensRecordKeysByVersion = map[string]map[string]bool{
	lensSchemaVersion: {
		"schema_version": true, "effort": true, "models": true, "est_usd": true,
		"wall_seconds": true, "diff_bytes": true, "lenses": true,
		"run": true, "inputs_sha256": true, "group_costs": true, "execution_id": true, "phases": true,
	},
}

var groupCostKeys = map[string]bool{"group": true, "effort": true, "est_usd": true}

var lensEntryKeys = map[string]bool{"group": true, "labels": true}

func readLensEntries(rs *RunState, path string) ([]core.LensUsage, string, string) {
	raw, missing := readCostFile(path)
	if missing != "" {
		return nil, missing, ""
	}
	bound, version, state, problem := certificateRecord(rs, raw)
	if state != "" {
		return nil, state, problem
	}
	return certifiedEntries(bound, version)
}

func certificateRecord(rs *RunState, raw []byte) (record map[string]any, version, state, problem string) {
	doc, ref := decodeStrict(raw)
	if ref != nil {
		return nil, "", LensUsageMalformed, ""
	}
	records, ok := lensRecords(doc)
	if !ok {
		return nil, "", LensUsageMalformed, ""
	}
	bound, declared, boundOK := newestBinding(records, rs)
	if !boundOK {
		return nil, "", LensUsageUnbound, ""
	}
	if declared == "" {
		return nil, "", LensUsageMalformed, unreadableVersionProblem()
	}
	if !certifies(declared) {
		return nil, "", LensUsageVersion, foreignVersionProblem(declared)
	}
	return bound, declared, "", ""
}

func certifiedEntries(bound map[string]any, version string) ([]core.LensUsage, string, string) {
	entries, present, ok, problem := lensRecordEntries(bound, version)
	if !ok {
		return nil, LensUsageMalformed, problem
	}
	if !present {
		return nil, LensUsageAbsent, ""
	}
	return entries, LensUsageRecorded, ""
}

func lensRecords(doc any) ([]map[string]any, bool) {
	switch value := doc.(type) {
	case map[string]any:
		return []map[string]any{value}, true
	case []any:
		records := make([]map[string]any, 0, len(value))
		for _, item := range value {
			record, ok := item.(map[string]any)
			if !ok {
				return nil, false
			}
			records = append(records, record)
		}
		return records, true
	default:
		return nil, false
	}
}

func newestBinding(records []map[string]any, rs *RunState) (map[string]any, string, bool) {
	if !bindable(rs) {
		return nil, "", false
	}
	for _, record := range slices.Backward(records) {
		if !bindsCapture(record, rs) {
			continue
		}
		if version, declared := recordVersion(record); declared {
			return record, version, true
		}
	}
	return nil, "", false
}

func boundTo(record map[string]any, rs *RunState) bool {
	return schemaV2(record) && bindsCapture(record, rs)
}

func schemaV2(record map[string]any) bool {
	version, _ := recordVersion(record)
	return version == lensSchemaVersion
}

func recordVersion(record map[string]any) (version string, declared bool) {
	raw, ok := record["schema_version"]
	if !ok {
		return "", false
	}
	switch value := raw.(type) {
	case string:
		return value, true
	case json.Number:
		return value.String(), true
	default:
		return "", true
	}
}

func certifies(version string) bool {
	_, ok := lensRecordKeysByVersion[version]
	return ok
}

func bindable(rs *RunState) bool {
	return rs != nil && rs.Name != "" && rs.InputsSHA256 != ""
}

func bindsCapture(record map[string]any, rs *RunState) bool {
	return phaseCaptureMatches(record, rs) && recordString(record, "run") == rs.Name &&
		recordString(record, "inputs_sha256") == rs.InputsSHA256
}

func unregisteredFieldProblem(version, field string) string {
	return "cost.json declares schema_version " + version + " but carries top-level field " +
		strconv.Quote(field) + ", which that version does not define — remove the field; " +
		"no version this build certifies defines it"
}

func foreignVersionProblem(version string) string {
	return "cost.json binds this run at schema_version " + strconv.Quote(version) +
		", but this build certifies schema_version " + lensSchemaVersion + " — upgrade verdict"
}

func unreadableVersionProblem() string {
	return "cost.json declares a schema_version this build cannot read — it must be a string or number, " +
		"and this build certifies schema_version " + lensSchemaVersion
}

func unregisteredField(obj map[string]any, allowed map[string]bool) (string, bool) {
	extra := make([]string, 0, len(obj))
	for key := range obj {
		if !allowed[key] {
			extra = append(extra, key)
		}
	}
	if len(extra) == 0 {
		return "", false
	}
	slices.Sort(extra)
	return extra[0], true
}

func recordString(record map[string]any, key string) string {
	value, ok := record[key].(string)
	if !ok {
		return ""
	}
	return value
}

func lensRecordEntries(record map[string]any, version string) (entries []core.LensUsage, present, ok bool, problem string) {
	keys := lensRecordKeysByVersion[version]
	if field, found := unregisteredField(record, keys); found {
		return nil, false, false, unregisteredFieldProblem(version, field)
	}
	if _, present, valid := spend.RecordProjection(record); present && !valid {
		return nil, true, false, "invalid phase usage"
	}

	return lensListEntries(record)
}

func lensListEntries(record map[string]any) (entries []core.LensUsage, present, ok bool, problem string) {
	raw, present := record["lenses"]
	if !present || raw == nil {
		return nil, false, true, ""
	}
	list, listOK := raw.([]any)
	if !listOK {
		return nil, false, false, ""
	}
	entries = make([]core.LensUsage, 0, len(list))
	for _, item := range list {
		parsed, itemOK := lensListItem(item)
		if !itemOK {
			return nil, true, false, ""
		}
		entries = append(entries, parsed)
	}
	return entries, true, true, ""
}

func lensListItem(item any) (core.LensUsage, bool) {
	entry, ok := item.(map[string]any)
	if !ok || !knownKeys(entry, lensEntryKeys) {
		return core.LensUsage{}, false
	}
	return lensEntry(entry)
}

func lensEntry(entry map[string]any) (core.LensUsage, bool) {
	group, ok := entry["group"].(string)
	if !ok {
		return core.LensUsage{}, false
	}
	raw, present := entry["labels"]
	if !present || raw == nil {
		return core.LensUsage{}, false
	}
	list, ok := raw.([]any)
	if !ok {
		return core.LensUsage{}, false
	}
	labels := make([]string, 0, len(list))
	for _, item := range list {
		label, ok := item.(string)
		if !ok {
			return core.LensUsage{}, false
		}
		labels = append(labels, label)
	}
	return core.LensUsage{Group: group, Labels: labels}, true
}

func knownKeys(obj map[string]any, allowed map[string]bool) bool {
	for key := range obj {
		if !allowed[key] {
			return false
		}
	}
	return true
}

func closeRecord(file *os.File) {
	if err := file.Close(); err != nil {
		return
	}
}

const maxCostRecordBytes = 1 << 20

func readCostFile(path string) ([]byte, string) {
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, LensUsageAbsent
	}
	if err != nil {
		return nil, LensUsageMalformed
	}
	defer closeRecord(file)
	raw, err := io.ReadAll(io.LimitReader(file, maxCostRecordBytes+1))
	if err != nil || len(raw) > maxCostRecordBytes {
		return nil, LensUsageMalformed
	}
	return raw, ""
}

func phaseCaptureMatches(record map[string]any, rs *RunState) bool {
	id := recordString(record, "execution_id")
	return id == "" || (rs.Execution != nil && id == rs.Execution.ID)
}
