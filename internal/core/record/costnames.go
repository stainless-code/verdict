package recordcore

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
)

const (
	codeCostModelsNotArray   = "cost-models-not-array"
	codeCostPanelUnresolved  = "cost-panel-unresolved"
	codeCostEntryContradict  = "cost-entry-contradicts-panel"
	codeCostEntryUnnamed     = "cost-entry-unnamed"
	codeCostRecordUnreadable = "cost-unreadable"
)

const detailSep = ": "

// CostNamePlan is one planned rewrite: the decoded document it came from,
// the file it belongs to, and how many entries gain a name.
type CostNamePlan struct {
	path     string
	rendered []byte
	gains    int
	entries  int
	seen     fileStamp
}

type fileStamp struct {
	modUnixNano int64
	size        int64
}

// NameCostModels names the models[] entries of every cost record under dir
// from panel, rewriting each file in place. Panel order is synthesizer
// first, then lenses, so an entry takes the panel name of its seat. Each
// record is named on its own: a document holding several records gives every
// record the same panel, never a slice of it.
//
// An entry that already names its seat keeps that name; a name that sits on
// the wrong seat, repeats, or comes from outside the panel is a
// contradiction and refuses. An object-shaped models field, a non-object
// entry, and an undecodable record all refuse with nothing written.
//
// dryRun plans and validates the same pass without touching a byte. found
// reports whether the bundle carried any cost record at all and entries how
// many models[] entries those records hold.
//
// The pass is idempotent: a second run changes no byte and reports zero
// names gained.
func NameCostModels(dir string, panel []string, dryRun bool) (named, entries int, found bool, ref *core.RefusalError) {
	plans, entries, found, ref := PlanCostNames(dir, panel)
	if ref != nil {
		return 0, 0, false, ref
	}
	named, ref = ApplyCostNames(plans, dryRun)
	return named, entries, found, ref
}

// PlanCostNames decodes every cost record and returns the rewrites the pass
// would make, writing nothing.
func PlanCostNames(dir string, panel []string) ([]CostNamePlan, int, bool, *core.RefusalError) {
	plans, entries, found, ref := planCostNames(dir, panel)
	return plans, entries, found, oneLine(ref)
}

// ApplyCostNames performs planned rewrites, or counts them on a dry run. It is
// the only half that writes.
func ApplyCostNames(plans []CostNamePlan, dryRun bool) (int, *core.RefusalError) {
	named, ref := writePlans(plans, dryRun)
	return named, oneLine(ref)
}

func oneLine(ref *core.RefusalError) *core.RefusalError {
	if ref != nil {
		ref.Message = core.Msgf("%s", ref.Message)
	}
	return ref
}

func writtenFiles(written []string) string {
	if len(written) == 0 {
		return ""
	}
	if len(written) == 1 {
		return " (" + written[0] + " was rewritten before the failure and is kept)"
	}
	return " (" + strings.Join(written, ", ") + " were rewritten before the failure and are kept)"
}

func writePlans(plans []CostNamePlan, dryRun bool) (int, *core.RefusalError) {
	renamed := 0
	written := make([]string, 0, len(plans))
	for i := range plans {
		plan := &plans[i]
		n, ref := applyPlan(plan, dryRun)
		if ref != nil {
			return renamed, &core.RefusalError{Code: ref.Code, Message: core.Msgf("%s%s", ref.Message, writtenFiles(written))}
		}
		if n > 0 && !dryRun {
			written = append(written, filepath.Base(plan.path))
		}
		renamed += n
	}
	return renamed, nil
}

func applyPlan(plan *CostNamePlan, dryRun bool) (int, *core.RefusalError) {
	if plan.gains == 0 || dryRun {
		return plan.gains, nil
	}
	if ref := writePlan(plan); ref != nil {
		return 0, ref
	}
	return plan.gains, nil
}

func stampOf(path string) (fileStamp, *core.RefusalError) {
	info, err := fs.Stat(os.DirFS(filepath.Dir(path)), filepath.Base(path))
	if err != nil {
		return fileStamp{}, &core.RefusalError{
			Code:    codeCostRecordUnreadable,
			Message: core.Msgf("could not stat %s: %s", path, err.Error()),
		}
	}
	return fileStamp{modUnixNano: info.ModTime().UnixNano(), size: info.Size()}, nil
}

func renderPlan(path string, doc any) ([]byte, *core.RefusalError) {
	rendered := []byte(jq.PrettyOrdered(doc))
	if int64(len(rendered)) > jq.MaxCostBytes {
		return nil, &core.RefusalError{
			Code: codeCostRecordUnreadable,
			Message: core.Msgf("%s%sadding names would grow the record to %d bytes, "+
				"past the %d-byte cap the reader enforces — nothing was written",
				path, detailSep, len(rendered), jq.MaxCostBytes),
		}
	}
	return rendered, nil
}

func writePlan(plan *CostNamePlan) *core.RefusalError {
	now, ref := stampOf(plan.path)
	if ref != nil {
		return ref
	}
	if now != plan.seen {
		return &core.RefusalError{
			Code: codeCostRecordUnreadable,
			Message: core.Msgf("refusing to rewrite %s"+detailSep+
				"the record changed after it was planned, so naming it would drop the "+
				"update — re-run to plan against the current record", plan.path),
		}
	}
	if err := atomic.WriteFileKeepingModTime(plan.path, plan.rendered); err != nil {
		return &core.RefusalError{
			Code: codeCostRecordUnreadable,
			Message: core.Msgf("could not write %s: %s"+
				" — re-run once the file is writable to finish the repair", plan.path, err.Error()),
		}
	}
	return nil
}

func planCostNames(dir string, panel []string) ([]CostNamePlan, int, bool, *core.RefusalError) {
	files := readcommon.CostFiles(dir)
	plans := make([]CostNamePlan, 0, len(files))
	entries := 0
	found := false
	for _, path := range files {
		plan, planned, ref := planCostFile(path, panel)
		if ref != nil {
			return nil, 0, false, ref
		}
		if !planned {
			continue
		}
		found = true
		entries += plan.entries
		plans = append(plans, plan)
	}
	return plans, entries, found, nil
}

func planCostFile(path string, panel []string) (CostNamePlan, bool, *core.RefusalError) {
	doc, ref := decodeCostFile(path)
	if ref != nil || doc == nil {
		return CostNamePlan{}, false, ref
	}
	gains, entries, ref := nameCostDocument(path, doc, panel)
	if ref != nil {
		return CostNamePlan{}, false, ref
	}
	seen, ref := stampOf(path)
	if ref != nil {
		return CostNamePlan{}, false, ref
	}
	plan := CostNamePlan{path: path, gains: gains, entries: entries, seen: seen}
	if gains > 0 {
		rendered, ref := renderPlan(path, doc)
		if ref != nil {
			return CostNamePlan{}, false, ref
		}
		plan.rendered = rendered
	}
	return plan, true, nil
}

func decodeCostFile(path string) (any, *core.RefusalError) {
	raw, err := jq.CappedFile(path, jq.MaxCostBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		reason := err.Error()
		if errors.Is(err, jq.ErrTooLarge) {
			reason = fmt.Sprintf("the record is larger than the %d-byte cap the spend "+
				"reader enforces; adding names cannot make it readable again",
				jq.MaxCostBytes)
		}
		return nil, &core.RefusalError{
			Code:    codeCostRecordUnreadable,
			Message: core.Msgf("could not read %s: %s", path, reason),
		}
	}
	doc, derr := jq.DecodeOrdered(raw)
	if derr != nil {
		return nil, &core.RefusalError{
			Code:    codeCostRecordUnreadable,
			Message: core.Msgf("could not decode %s: %s", path, derr.Error()),
		}
	}
	return doc, nil
}

func nameCostDocument(path string, doc any, panel []string) (gained, entries int, ref *core.RefusalError) {
	records, ok := readcommon.CostRecordObjects(doc)
	if !ok {
		return 0, 0, shapeRefusal(path, doc)
	}
	if len(records) == 0 {
		return 0, 0, nil
	}
	if ref := checkPanel(path, panel); ref != nil {
		return 0, 0, ref
	}
	positions, total := recordPositions(doc, len(records))
	for i, rec := range records {
		n, seen, ref := nameRecord(path, positions[i], total, rec, panel)
		if ref != nil {
			return 0, 0, ref
		}
		gained += n
		entries += seen
	}
	return gained, entries, nil
}

func recordPositions(doc any, records int) (positions []int, total int) {
	arr, isArr := doc.([]any)
	if !isArr {
		return []int{0}, 1
	}
	positions = make([]int, 0, records)
	for i, item := range arr {
		if _, isObj := item.(*jq.Obj); isObj {
			positions = append(positions, i)
		}
	}
	return positions, len(arr)
}

func checkPanel(path string, panel []string) *core.RefusalError {
	if len(panel) == 0 {
		return &core.RefusalError{
			Code:    codeCostPanelUnresolved,
			Message: core.Msgf("%s: no panel to name the cost entries from", filepath.Base(path)),
		}
	}
	if slices.Contains(panel, "") {
		return &core.RefusalError{
			Code:    codeCostPanelUnresolved,
			Message: core.Msgf("%s: a panel seat has no name — every seat needs one", filepath.Base(path)),
		}
	}
	if name, ok := repeatedName(panel); !ok {
		return &core.RefusalError{
			Code: codeCostPanelUnresolved,
			Message: core.Msgf("%s: the panel names %q twice — each seat needs one distinct name",
				filepath.Base(path), name),
		}
	}
	return nil
}

func repeatedName(panel []string) (string, bool) {
	seen := make(map[string]bool, len(panel))
	for _, name := range panel {
		if seen[name] {
			return name, false
		}
		seen[name] = true
	}
	return "", true
}

func nameRecord(path string, index, total int, rec *jq.Obj, panel []string) (gained, found int, ref *core.RefusalError) {
	entries, ref := recordEntries(path, rec)
	if ref != nil {
		return 0, 0, ref
	}
	if len(entries) == 0 {
		return 0, 0, nil
	}
	who := recordName(path, index, total)
	found = len(entries)
	if len(entries) != len(panel) {
		return 0, 0, &core.RefusalError{
			Code: codeCostEntryUnnamed,
			Message: core.Msgf("%s: %d models[] entries but %d panel names — "+
				"pass the panel that ran for this record, in order, so every entry has exactly one name",
				who, len(entries), len(panel)),
		}
	}
	for i, entry := range entries {
		switch name := costName(entry); name {
		case panel[i]:
			continue
		case "":
			entry.Set("name", panel[i])
			gained++
		default:
			return 0, 0, seatRefusal(who, i, name, panel[i])
		}
	}
	return gained, found, nil
}

func recordEntries(path string, rec *jq.Obj) ([]*jq.Obj, *core.RefusalError) {
	raw, ok := rec.Get("models")
	if !ok || raw == nil {
		return nil, nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, notArrayRefusal(path, "models is a JSON "+jsonKind(raw))
	}
	entries := make([]*jq.Obj, 0, len(list))
	for i, item := range list {
		obj, ok := item.(*jq.Obj)
		if !ok {
			return nil, notArrayRefusal(path, "entry "+strconv.Itoa(i+1)+" is a JSON "+jsonKind(item))
		}
		entries = append(entries, obj)
	}
	return entries, nil
}

func notArrayRefusal(path, what string) *core.RefusalError {
	return &core.RefusalError{
		Code: codeCostModelsNotArray,
		Message: core.Msgf("%s: models must be an array of entry objects (%s) — "+
			`write it as {"models": [{"name": "<panel slug>", "model": "<model>", ...}]}`, filepath.Base(path), what),
	}
}

func recordName(path string, index, total int) string {
	if total <= 1 {
		return filepath.Base(path)
	}
	return fmt.Sprintf("%s record %d", filepath.Base(path), index+1)
}

func shapeRefusal(path string, doc any) *core.RefusalError {
	what := "the document is a JSON " + jsonKind(doc) + ", not a record object or an array of them"
	if arr, isArr := doc.([]any); isArr {
		for i, item := range arr {
			if _, isObj := item.(*jq.Obj); !isObj && item != nil {
				what = fmt.Sprintf("entry %d is a JSON %s, not a record object", i+1, jsonKind(item))
				break
			}
		}
	}
	return &core.RefusalError{
		Code: codeCostRecordUnreadable,
		Message: core.Msgf("%s: %s"+
			" — the spend rollup cannot price this file, so naming part of it would report a repair nothing reads",
			filepath.Base(path), what),
	}
}

func jsonKind(value any) string {
	switch value.(type) {
	case *jq.Obj:
		return "object"
	case []any:
		return "array"
	case string:
		return "string"
	case bool:
		return "boolean"
	case nil:
		return "null"
	}
	return "number"
}

func costName(entry *jq.Obj) string {
	if raw, ok := entry.Get("name"); ok {
		if name, ok := raw.(string); ok {
			return name
		}
	}
	return ""
}

func seatRefusal(who string, index int, got, want string) *core.RefusalError {
	return &core.RefusalError{
		Code: codeCostEntryContradict,
		Message: core.Msgf("%s: entry %d is named %q but the panel puts %q there",
			who, index+1, got, want),
	}
}

type costNamePass struct {
	plans   []CostNamePlan
	entries int
	found   bool
}

func (st *svc) planCostNames(dir string) (*costNamePass, *core.RefusalError) {
	if !st.req.Flags.CostNames {
		return nil, nil
	}
	panel := st.req.Flags.CostPanel
	if len(panel) == 0 {
		pinned, conflict := pinnedPanel(dir)
		if conflict != "" {
			return nil, &core.RefusalError{
				Code: codeCostPanelUnresolved,
				Message: core.Msgf("no single panel to name the cost entries from: %s"+
					" — pass --cost-names with the panel that ran, one list for every record", conflict),
			}
		}
		panel = pinned
	}
	if len(panel) == 0 {
		return nil, &core.RefusalError{
			Code:    codeCostPanelUnresolved,
			Message: "no panel to name the cost entries from: no list was passed and the bundle pins none",
		}
	}
	plans, entries, found, ref := PlanCostNames(dir, panel)
	if ref != nil {
		return nil, ref
	}
	return &costNamePass{plans: plans, entries: entries, found: found}, nil
}

func (st *svc) applyCostNames(pass *costNamePass) *core.RefusalError {
	if pass == nil {
		return nil
	}
	named, ref := ApplyCostNames(pass.plans, st.req.DryRun)
	if ref != nil {
		return ref
	}
	st.addWarning(costNameWarning(named, pass.entries, pass.found, st.req.DryRun))
	return nil
}

func costNameWarning(named, entries int, found, dryRun bool) string {
	switch {
	case !found:
		return "cost names: this bundle carries no cost record to name"
	case entries == 0:
		return "cost names: the cost record holds no models[] entry to name"
	case named == 0:
		return "cost names: every models[] entry already names its panel seat"
	case dryRun:
		return fmt.Sprintf("cost names: would name %d models[] entries from the panel "+
			"(dry run — nothing written)", named)
	}
	return fmt.Sprintf("cost names: named %d models[] entries from the panel; no token count changed", named)
}

func pinnedPanel(dir string) (panel []string, conflict string) {
	rs, ok, err := config.ReadRunState(dir)
	if err != nil || !ok || rs.Resolved == nil {
		return nil, ""
	}
	pin := panelPin{panel: rs.Resolved.Defaults.Values.Panel, by: "the defaults", verb: " pin"}
	if len(pin.panel) == 0 {
		pin.by = ""
	}
	return pin.panel, pin.addScopes(rs.Resolved.Files)
}

type panelPin struct {
	verb  string
	by    string
	panel []string
}

func (p *panelPin) addScopes(files []config.FileResolution) string {
	for i := range files {
		if conflict := p.addScope(&files[i]); conflict != "" {
			return conflict
		}
	}
	return ""
}

func (p *panelPin) addScope(file *config.FileResolution) string {
	scoped := file.Defaults.Values.Panel
	if len(scoped) == 0 || samePanel(scoped, p.panel) {
		return ""
	}
	if p.by == "" {
		p.panel, p.by, p.verb = scoped, "scope "+scopeName(file), " pins"
		return ""
	}
	return "scope " + scopeName(file) + " pins " + panelList(scoped) +
		" while " + p.by + p.verb + " " + panelList(p.panel)
}

func scopeName(file *config.FileResolution) string {
	if len(file.Scopes) > 0 {
		return strings.Join(file.Scopes, ",")
	}
	return file.Path
}

func panelList(panel []string) string {
	return "[" + strings.Join(panel, ", ") + "]"
}

func samePanel(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
