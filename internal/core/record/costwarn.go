package recordcore

import (
	"fmt"
	"path/filepath"

	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
)

func (st *svc) warnCostModels(dir string, pass *costNamePass) {
	var skip map[string]bool
	if pass != nil {
		skip = make(map[string]bool, len(pass.plans))
		for _, plan := range pass.plans {
			skip[plan.path] = true
		}
	}
	for _, msg := range namelessCostEntries(dir, skip) {
		st.addWarning(msg)
	}
}

func namelessCostEntries(dir string, skip map[string]bool) []string {
	var out []string
	for _, path := range readcommon.CostFiles(dir) {
		if skip[path] {
			continue
		}
		out = append(out, namelessCostFile(path)...)
	}
	return out
}

func namelessCostFile(path string) []string {
	records, ok := readCostRecords(path)
	if !ok {
		return nil
	}
	base := filepath.Base(path)
	var out []string
	for n, rec := range records {
		out = append(out, namelessRecordEntries(path, base, n, len(records), rec)...)
	}
	return out
}

func readCostRecords(path string) ([]*jq.Obj, bool) {
	raw, err := jq.CappedFile(path, jq.MaxCostBytes)
	if err != nil {
		return nil, false
	}
	doc, derr := jq.DecodeOrdered(raw)
	if derr != nil {
		return nil, false
	}
	records, ok := readcommon.CostRecordObjects(doc)
	if !ok {
		return nil, false
	}
	return records, true
}

func namelessRecordEntries(path, base string, n, total int, rec *jq.Obj) []string {
	models, ref := recordEntries(path, rec)
	if ref != nil {
		return nil
	}
	who := base
	if total > 1 {
		who = fmt.Sprintf("%s record %d", base, n+1)
	}
	var out []string
	for i, entry := range models {
		if !hasCostName(entry) {
			out = append(out, fmt.Sprintf("%s: models[%d] has no name — the name is what attribution reads; add \"name\"", who, i))
		}
	}
	return out
}

func hasCostName(entry *jq.Obj) bool {
	raw, ok := entry.Get("name")
	if !ok {
		return false
	}
	_, ok = raw.(string)
	return ok
}
