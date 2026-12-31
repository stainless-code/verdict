package spend

import (
	"math/big"
	"os"
	"path/filepath"
	"time"

	"github.com/stainless-code/verdict/internal/jq"
)

// costFile is what the agent, or a person, says a bundle's review cost.
const costFile = "cost.json"

// A run with one finder can be priced twice: by its receipt, and by a cost
// record its agent or a person wrote. selfReport is what such records say
// about one run; the run then counts once, at the larger amount.
type selfReport struct {
	usd   *big.Rat
	known bool
}

type recordKey struct{ exec, at string }

// selfReports joins the cost records of a bundle to the receipts of its runs
// with one finder.
type selfReports struct {
	byReceipt map[*jq.Obj]*selfReport
	receiptOf map[*jq.Obj]*jq.Obj
	byKey     map[recordKey]*jq.Obj
}

type recordFile struct {
	name    string
	written time.Time
	rows    []any
}

// oneFinder is true of the receipt of a run with one finder. Its execution has
// no other receipt, and no agent is told its name.
func oneFinder(obj *jq.Obj) bool {
	if stringFieldOf(obj, fieldScope) != ScopeInvocation {
		return false
	}
	raw, _ := obj.Get("topology")
	topology, ok := raw.(*jq.Obj)
	if !ok {
		return false
	}
	finders, _ := topology.Get("finders")
	return literalOf(finders) == "1"
}

// joinRecords gives each record to the run it was written in. The file's own
// time says when that was: an agent makes the time in the record up. A file
// holds one record as a rule; of several, only the last is as new as the file.
func joinRecords(ledger []any, files []recordFile) *selfReports {
	joined := &selfReports{
		byReceipt: map[*jq.Obj]*selfReport{}, receiptOf: map[*jq.Obj]*jq.Obj{}, byKey: map[recordKey]*jq.Obj{},
	}
	receipts := timedReceipts(ledger)
	for _, file := range files {
		for i, row := range file.rows {
			if record, ok := row.(*jq.Obj); ok {
				joined.join(receipts, record, file.timeOf(i, record))
			}
		}
	}
	return joined
}

func (f recordFile) timeOf(i int, record *jq.Obj) time.Time {
	if i == len(f.rows)-1 && !f.written.IsZero() {
		return f.written
	}
	when, _ := recordTime(record)
	return when
}

func (s *selfReports) join(receipts receiptTimes, record *jq.Obj, when time.Time) {
	if receipts.names(stringFieldOf(record, fieldExecutionID)) {
		return
	}
	receipt := receipts.latest(when)
	if receipt == nil || !oneFinder(receipt) {
		return
	}
	// A month shows what is dated in it, so a join across two would hide the
	// cost of the later one.
	if at, _ := recordTime(receipt); MonthFor(at) == MonthFor(when) {
		s.add(receipt, record)
	}
}

func recordTime(obj *jq.Obj) (time.Time, bool) {
	at, _ := obj.Get("at")
	return atTimeOf(at)
}

func (s *selfReports) add(receipt, record *jq.Obj) {
	said := s.byReceipt[receipt]
	if said == nil {
		said = &selfReport{usd: new(big.Rat), known: true}
		s.byReceipt[receipt] = said
	}
	est, _ := record.Get("est_usd")
	usd, ok := ratOfJSONNumber(est)
	if ok {
		said.usd.Add(said.usd, usd)
	}
	said.known = said.known && ok
	s.receiptOf[record] = receipt
	s.byKey[keyOf(record)] = receipt
}

func keyOf(record *jq.Obj) recordKey {
	at, _ := record.Get("at")
	return recordKey{exec: stringFieldOf(record, fieldExecutionID), at: atString(at)}
}

// cost is what the run of receipt cost by both accounts: the larger one, and
// whether that is all of it. It is nil when neither names an amount.
func (s *selfReport) cost(receipt *jq.Obj) (usd *big.Rat, whole bool) {
	usd, whole = settledAmount(receipt)
	if !whole {
		usd, _ = measuredAtLeast(receipt)
	}
	if s.known && (usd == nil || s.usd.Cmp(usd) >= 0) {
		return s.usd, true
	}
	return usd, whole
}

type receiptTimes struct {
	named map[string]bool
	rows  []timedReceipt
}

type timedReceipt struct {
	at  time.Time
	obj *jq.Obj
}

func timedReceipts(ledger []any) receiptTimes {
	out := receiptTimes{named: map[string]bool{}}
	for _, row := range ledger {
		obj, ok := row.(*jq.Obj)
		if !ok || stringFieldOf(obj, fieldScope) != ScopeInvocation {
			continue
		}
		out.named[stringFieldOf(obj, fieldExecutionID)] = true
		if at, timed := recordTime(obj); timed {
			out.rows = append(out.rows, timedReceipt{at: at, obj: obj})
		}
	}
	return out
}

func (r receiptTimes) names(exec string) bool { return exec != unidentifiedExecID && r.named[exec] }

func (r receiptTimes) latest(when time.Time) *jq.Obj {
	var found *timedReceipt
	for i := range r.rows {
		if row := &r.rows[i]; !row.at.After(when) && (found == nil || !row.at.Before(found.at)) {
			found = row
		}
	}
	if found == nil {
		return nil
	}
	return found.obj
}

func bundleSelfReports(bundleDir string, ledger []any) *selfReports {
	rows, err := readRows(bundleDir, costFile, true)
	if err != nil {
		rows = nil
	}
	return joinRecords(ledger, []recordFile{{name: costFile, rows: rows, written: writtenAt(bundleDir, costFile)}})
}

func writtenAt(bundleDir, name string) time.Time {
	info, err := os.Lstat(filepath.Join(bundleDir, name))
	if err != nil {
		return time.Time{}
	}
	return info.ModTime()
}
