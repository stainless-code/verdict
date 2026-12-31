package spend

import (
	"encoding/json"
	"errors"
	"io/fs"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/stainless-code/verdict/internal/jq"
)

// MTD is a month-to-date spend aggregate computed only from local cost
// receipts under the verdict state directory. Unknown cost stays unknown,
// never 0.
type MTD struct {
	Month        string
	KnownUSD     string
	Unreadable   []error
	KnownCount   int
	UnknownCount int
}

const allMonths = "*"

const (
	mtdDecimalBase      = 10
	mtdFallbackDP       = 6
	mtdBigTwo           = 2
	mtdBigFive          = 5
	chunksDirName       = "chunks"
	maxNumberLiteralLen = 64
	maxNumberExpAbs     = 12
)

// MonthFor returns the UTC calendar month YYYY-MM for t.
func MonthFor(t time.Time) string {
	return t.UTC().Format(monthLayout)
}

// AggregateMTD scans every bundle under stateDir (the per-repo state
// directory, e.g. readcommon.StateDir(repoRoot)) for cost receipts and
// sums those whose timestamp falls in the month of now. Receipts are the
// recorded cost files (cost.json plus chunk cost files) and, when a
// bundle carries none, its budget.json projected_usd ledger — one
// authoritative source per bundle. The scan never fails: prior-month receipts
// are excluded, and everything that cannot be read lands in MTD.Unreadable.
func AggregateMTD(stateDir string, now time.Time) MTD {
	month := MonthFor(now)
	m := MTD{Month: month}
	t := newTally()
	m.Unreadable = eachBundle(stateDir, func(dir string) []error { return aggregateBundle(dir, month, t) })
	m.settle(t)
	return m
}

// eachBundle visits the bundles below a state folder, and returns what it could
// not read there.
func eachBundle(stateDir string, visit func(dir string) []error) []error {
	entries, err := stateEntries(stateDir)
	if err != nil {
		return []error{err}
	}
	var bad []error
	for _, e := range entries {
		dir := filepath.Join(stateDir, e.Name())
		switch {
		case e.IsDir() && IsCheckout(dir):
		case e.IsDir():
			bad = append(bad, visit(dir)...)
		case e.Type() != 0:
			bad = append(bad, linkedBundle(dir)...)
		}
	}
	return bad
}

func stateEntries(stateDir string) ([]os.DirEntry, error) {
	if err := linkedStore(stateDir); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(stateDir)
	if err == nil {
		return entries, nil
	}
	// Windows answers "path not found" for a file in the directory's place,
	// so a second look decides what is absent.
	if _, lerr := os.Lstat(stateDir); errors.Is(lerr, fs.ErrNotExist) {
		return nil, nil
	}
	return nil, accessError(stateDir, err)
}

func linkedBundle(path string) []error {
	if info, err := os.Stat(path); err == nil && !info.IsDir() {
		return nil
	}
	return []error{unreadable(path, "is a symlink", fixLink)}
}

// BundleTotal sums every cost receipt one bundle holds, whatever its month,
// under the same single-source rule [AggregateMTD] applies. The monthly
// ceiling stays month-scoped; a caller budgeting one bundle — the
// self-review loop's per-round cost — needs all of it, so a round that
// crosses a UTC month boundary is not understated. Month is left empty.
func BundleTotal(bundleDir string) MTD {
	m := MTD{}
	t := newTally()
	m.Unreadable = aggregateBundle(bundleDir, allMonths, t)
	m.settle(t)
	return m
}

func (m *MTD) settle(t *tally) {
	if t.known > 0 || t.sum.Sign() != 0 {
		m.KnownUSD = FormatRat(t.sum)
		m.KnownCount = t.known
	}
	m.UnknownCount = t.unknown
}

// tally adds up the receipts that count. Each of them comes to count once,
// whatever else in its bundle speaks of the same run.
type tally struct {
	sum *big.Rat
	// seen is told of every receipt, nil where nobody asks.
	seen func(row *jq.Obj, usd *big.Rat, how counted)
	// place is where the receipt at hand stands: its file and its row there.
	place   string
	known   int
	unknown int
}

func (t *tally) at(file string, row int) { t.place = file + "#" + strconv.Itoa(row) }

// counted says how a receipt went into the sum.
type counted int

const (
	countedNot counted = iota
	countedPart
	countedWhole
)

func newTally() *tally { return &tally{sum: new(big.Rat)} }

// count takes one receipt. usd is nil where nobody can say what it cost, and
// not whole where it is only the known part.
func (t *tally) count(row *jq.Obj, usd *big.Rat, whole bool) {
	if usd != nil {
		t.sum.Add(t.sum, usd)
	}
	how := countedPart
	if whole {
		how = countedWhole
		t.known++
	} else {
		t.unknown++
	}
	if t.seen != nil {
		t.seen(row, usd, how)
	}
}

// pass is for a receipt that does not count, since another one speaks for the
// same run.
func (t *tally) pass(row *jq.Obj) {
	if t.seen != nil {
		t.seen(row, nil, countedNot)
	}
}

func aggregateBundle(bundleDir, month string, t *tally) []error {
	if err := linkedStore(bundleDir); err != nil {
		return []error{err}
	}
	var bad []error
	ledger, err := ReadLedger(bundleDir)
	if err != nil {
		bad = []error{err}
	}
	owners, perSpawn := ledgerOwners(ledger)
	meta := &recordedMeta{maxAt: map[string]time.Time{}, owners: owners}
	files, unread := readRecorded(bundleDir)
	bad = append(bad, unread...)
	if !perSpawn {
		meta.said = joinRecords(ledger, files)
		countRecorded(files, month, t, meta)
	} else {
		passRecorded(files, t)
	}
	aggregateLedger(ledger, month, t, meta)
	return bad
}

type ledgerOwner struct {
	at       time.Time
	exec     string
	measured bool
}

func ledgerOwners(ledger []any) ([]ledgerOwner, bool) {
	var owners []ledgerOwner
	perSpawn := false
	for _, row := range ledger {
		obj, ok := row.(*jq.Obj)
		if !ok {
			continue
		}
		perSpawn = perSpawn || stringFieldOf(obj, "scope") == ScopeSpawn
		if owner, ok := ledgerOwnerOf(obj); ok && !oneFinder(obj) {
			owners = append(owners, owner)
		}
	}
	return owners, perSpawn
}

func readLedger(bundleDir string) []any {
	rows, err := ReadLedger(bundleDir)
	if err != nil {
		return nil
	}
	return rows
}

func ledgerOwnerOf(obj *jq.Obj) (ledgerOwner, bool) {
	at, _ := obj.Get("at")
	when, ok := atTimeOf(at)
	return ledgerOwner{at: when, exec: stringFieldOf(obj, fieldExecutionID), measured: measuredSome(obj)}, ok
}

const fieldExecutionID = "execution_id"

// FieldMeasuredAtLeast is on the receipt of a run some of whose launches did
// not say what they cost: the sum of those that did. The run counts as unknown,
// and this part of it as spent.
const FieldMeasuredAtLeast = "measured_at_least_usd"

func measuredAtLeast(obj *jq.Obj) (*big.Rat, bool) {
	least, _ := obj.Get(FieldMeasuredAtLeast)
	return ratOfJSONNumber(least)
}

func settledMeasured(obj *jq.Obj) bool {
	by := stringFieldOf(obj, "priced_by")
	return by == PricedMeasured || by == PricedTokens
}

// measuredSome is true of a receipt that outranks what the agent wrote into
// cost.json: at least a part of the run was measured.
func measuredSome(obj *jq.Obj) bool {
	_, partly := measuredAtLeast(obj)
	return partly || settledMeasured(obj)
}

const unidentifiedExecID = ""

type recordedMeta struct {
	maxAt  map[string]time.Time
	said   *selfReports
	owners []ledgerOwner
}

func (m *recordedMeta) measuredOwner(exec string, at time.Time) bool {
	var owner *ledgerOwner
	for i := range m.owners {
		if row := &m.owners[i]; row.owns(exec, at) && (owner == nil || row.at.After(owner.at)) {
			owner = row
		}
	}
	return owner != nil && owner.measured
}

func (r *ledgerOwner) owns(exec string, at time.Time) bool {
	return (exec == unidentifiedExecID || r.exec == exec) && !r.at.After(at)
}

func (m *recordedMeta) note(exec string, at time.Time) {
	if prev, ok := m.maxAt[exec]; ok && !at.After(prev) {
		return
	}
	m.maxAt[exec] = at
}

func readRecorded(bundleDir string) (files []recordFile, bad []error) {
	names, err := recordedCostNames(bundleDir)
	if err != nil {
		bad = []error{err}
	}
	for _, name := range names {
		rows, err := readRows(bundleDir, name, true)
		if err != nil {
			bad = append(bad, err)
		}
		files = append(files, recordFile{name: name, rows: rows, written: writtenAt(bundleDir, name)})
	}
	return files, bad
}

func countRecorded(files []recordFile, month string, t *tally, meta *recordedMeta) {
	for _, file := range files {
		for i, rec := range file.rows {
			t.at(file.name, i)
			processCostRecord(rec, month, t, meta)
		}
	}
}

func passRecorded(files []recordFile, t *tally) {
	for _, file := range files {
		for i, rec := range file.rows {
			t.at(file.name, i)
			if row, ok := rec.(*jq.Obj); ok {
				t.pass(row)
			}
		}
	}
}

func recordedCostNames(bundleDir string) ([]string, error) {
	chunks, err := globChunkNames(bundleDir)
	if err != nil {
		return []string{costFile}, err
	}
	names := append([]string{costFile}, manifestChunkNames(bundleDir)...)
	names = append(names, chunks...)
	slices.Sort(names)
	return slices.Compact(names), nil
}

func manifestChunkNames(bundleDir string) []string {
	raw := openBundleFile(bundleDir, filepath.Join(chunksDirName, "manifest.json"))
	if raw == nil {
		return nil
	}
	list, ok := manifestChunkList(raw)
	if !ok {
		return nil
	}
	var names []string
	for _, c := range list {
		name, ok := manifestChunkName(c)
		if !ok {
			return nil
		}
		names = append(names, filepath.Join(chunksDirName, name+".cost.json"))
	}
	return names
}

func manifestChunkList(raw []byte) ([]any, bool) {
	doc, err := jq.DecodeOrdered(raw)
	if err != nil {
		return nil, false
	}
	obj, ok := doc.(*jq.Obj)
	if !ok {
		return nil, false
	}
	chunks, _ := obj.Get("chunks")
	list, ok := chunks.([]any)
	if !ok {
		return nil, false
	}
	return list, true
}

func manifestChunkName(c any) (string, bool) {
	chunkObj, ok := c.(*jq.Obj)
	if !ok {
		return "", false
	}
	name, _ := chunkObj.Get("name")
	chunkName, ok := chunkNameOf(name)
	if !ok || chunkName == "" || strings.Contains(chunkName, "/") {
		return "", false
	}
	return chunkName, true
}

func chunkNameOf(v any) (string, bool) {
	switch t := v.(type) {
	case string:
		return t, true
	case jq.Number:
		return t.String(), true
	default:
		return "", false
	}
}

func chunkEntries(dir string) ([]os.DirEntry, error) {
	info, err := os.Lstat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil
	case err != nil:
		return nil, accessError(dir, err)
	case info.Mode()&fs.ModeSymlink != 0:
		return nil, unreadable(dir, "is a symlink", fixLink)
	case !info.IsDir():
		return nil, unreadable(dir, "is not a directory", fixKind)
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, accessError(dir, err)
	}
	return ents, nil
}

func globChunkNames(bundleDir string) ([]string, error) {
	ents, err := chunkEntries(filepath.Join(bundleDir, chunksDirName))
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range ents {
		name := e.Name()
		if strings.HasPrefix(name, "chunk-") && strings.HasSuffix(name, ".cost.json") {
			names = append(names, filepath.Join(chunksDirName, name))
		}
	}
	return names, nil
}

func processCostRecord(rec any, month string, t *tally, meta *recordedMeta) {
	obj, ok := rec.(*jq.Obj)
	if !ok {
		return
	}
	if meta.said.receiptOf[obj] != nil {
		t.pass(obj)
		return
	}
	at, _ := obj.Get("at")
	recordMonth, ok := monthOf(at)
	if !ok {
		return
	}
	if month != allMonths && recordMonth != month {
		return
	}
	atTime, _ := atTimeOf(at)
	exec := stringFieldOf(obj, fieldExecutionID)
	if meta.measuredOwner(exec, atTime) {
		t.pass(obj)
		return
	}
	meta.note(exec, atTime)
	est, _ := obj.Get("est_usd")
	usd, ok := ratOfJSONNumber(est)
	t.count(obj, usd, ok)
}

func aggregateLedger(ledger []any, month string, t *tally, meta *recordedMeta) {
	seen := map[string]bool{}
	for i, receipt := range ledger {
		t.at(LedgerFile, i)
		countLedgerReceipt(receipt, month, seen, t, meta)
	}
}

func countLedgerReceipt(receipt any, month string, seen map[string]bool, t *tally, meta *recordedMeta) {
	obj, ok := receipt.(*jq.Obj)
	if !ok {
		return
	}
	at, _ := obj.Get("at")
	if !isInMonth(at, month) {
		return
	}
	if isLedgerSuppressed(obj, at, meta) || isDuplicate(obj, seen) {
		t.pass(obj)
		return
	}
	if said := meta.saidOf(obj); said != nil {
		countRun(said, obj, t)
		return
	}
	countLedgerValue(obj, t)
}

func (m *recordedMeta) saidOf(receipt *jq.Obj) *selfReport {
	if m.said == nil {
		return nil
	}
	return m.said.byReceipt[receipt]
}

func countRun(said *selfReport, receipt *jq.Obj, t *tally) {
	usd, whole := said.cost(receipt)
	t.count(receipt, usd, whole)
}

func isInMonth(at any, month string) bool { return sameMonth(at, month) }

func isDuplicate(obj *jq.Obj, seen map[string]bool) bool {
	key := budgetDedupeKey(obj)
	if key == "" {
		return false
	}
	if seen[key] {
		return true
	}
	seen[key] = true
	return false
}

func isLedgerSuppressed(obj *jq.Obj, at any, meta *recordedMeta) bool {
	ledgerAt, ok := atTimeOf(at)
	if !ok {
		return true
	}
	if measuredSome(obj) {
		return false
	}
	if recMaxAt, ok := meta.maxAt[stringFieldOf(obj, fieldExecutionID)]; ok {
		if !ledgerAt.After(recMaxAt) {
			return true
		}
	}
	unidentified, ok := meta.maxAt[unidentifiedExecID]
	return ok && !ledgerAt.After(unidentified)
}

// ScopeSpawn marks a ledger row that receipts one agent launch the
// self-review loop admitted.
const ScopeSpawn = "spawn"

// ReadBundleFile reads one bundle file the way the cost scan does: a
// non-blocking open confined to the bundle, a regular file only and no link,
// bounded by the cost-record cap. Anything else reads nil, so an agent-written
// path can neither hang the reader nor point it outside the bundle.
func ReadBundleFile(bundleDir, name string) []byte {
	return openBundleFile(bundleDir, name)
}

func countLedgerValue(obj *jq.Obj, t *tally) {
	projected, _ := obj.Get("projected_usd")
	if rat, ok := ratOfJSONNumber(projected); ok {
		t.count(obj, rat, true)
		return
	}
	rat, ok := measuredAtLeast(obj)
	if !ok {
		rat, ok = knownSubtotalOf(obj)
	}
	if !ok {
		rat = nil
	}
	t.count(obj, rat, false)
}

func knownSubtotalOf(obj *jq.Obj) (*big.Rat, bool) {
	projection, _ := obj.Get("projection")
	projObj, ok := projection.(*jq.Obj)
	if !ok {
		return nil, false
	}
	subtotal, _ := projObj.Get("known_subtotal_usd")
	return ratOfJSONNumber(subtotal)
}

func budgetDedupeKey(obj *jq.Obj) string {
	if inv := stringFieldOf(obj, "invocation_id"); inv != "" {
		return "invocation:" + inv
	}
	if exec := stringFieldOf(obj, fieldExecutionID); exec != "" {
		return exec
	}
	return stringFieldOf(obj, "projection_sha256")
}

func stringFieldOf(obj *jq.Obj, key string) string {
	value, _ := obj.Get(key)
	if s, ok := value.(string); ok {
		return s
	}
	return ""
}

func openBundleFile(bundleDir, name string) []byte {
	raw, _, err := readReceipt(bundleDir, name)
	if err != nil {
		return nil
	}
	return raw
}

func atString(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func monthOf(at any) (string, bool) {
	atStr := atString(at)
	if atStr == "" {
		return "", false
	}
	if t, err := time.Parse(time.RFC3339Nano, atStr); err == nil {
		return MonthFor(t), true
	}
	if t, err := time.Parse("2006-01-02", atStr); err == nil {
		return MonthFor(t), true
	}
	return "", false
}

func atTimeOf(at any) (time.Time, bool) {
	atStr := atString(at)
	if atStr == "" {
		return time.Time{}, false
	}
	if t, err := time.Parse(time.RFC3339Nano, atStr); err == nil {
		return t.UTC(), true
	}
	if t, err := time.Parse("2006-01-02", atStr); err == nil {
		return t.UTC(), true
	}
	return time.Time{}, false
}

func sameMonth(at any, month string) bool {
	recordMonth, ok := monthOf(at)
	return ok && month != "" && (month == allMonths || recordMonth == month)
}

func ratOfJSONNumber(v any) (*big.Rat, bool) {
	lit := literalOf(v)
	if !validNumberLiteral(lit) {
		return nil, false
	}
	rat, ok := new(big.Rat).SetString(lit)
	if !ok || rat.Sign() < 0 {
		return nil, false
	}
	return rat, true
}

func validNumberLiteral(lit string) bool {
	if lit == "" || lit == "null" || len(lit) > maxNumberLiteralLen {
		return false
	}
	for i := range len(lit) {
		if lit[i] != 'e' && lit[i] != 'E' {
			continue
		}
		exp, err := strconv.Atoi(lit[i+1:])
		return err == nil && exp >= -maxNumberExpAbs && exp <= maxNumberExpAbs
	}
	return true
}

func literalOf(v any) string {
	if v == nil {
		return ""
	}
	switch t := v.(type) {
	case json.Number:
		return t.String()
	case jq.Number:
		return t.String()
	case float64:
		return strconv.FormatFloat(t, 'f', -1, numberBits)
	case float32:
		return strconv.FormatFloat(float64(t), 'f', -1, numberBits)
	case int:
		return strconv.Itoa(t)
	case int64:
		return strconv.FormatInt(t, mtdDecimalBase)
	default:
		return ""
	}
}

// FormatRat renders an exact decimal: the full integer when whole,
// otherwise the shortest scale the denominator admits (falling back to
// six places). Zero renders "0".
func FormatRat(rat *big.Rat) string {
	if rat.Sign() == 0 {
		return "0"
	}
	if rat.IsInt() {
		return rat.Num().String()
	}
	if scale, ok := decimalScale(rat.Denom()); ok {
		return rat.FloatString(scale)
	}
	return rat.FloatString(mtdFallbackDP)
}

func decimalScale(den *big.Int) (int, bool) {
	rest := new(big.Int).Set(den)
	twos, fives := 0, 0
	two, five := big.NewInt(mtdBigTwo), big.NewInt(mtdBigFive)
	zero := big.NewInt(0)
	one := big.NewInt(1)
	for new(big.Int).Rem(rest, two).Cmp(zero) == 0 {
		rest.Div(rest, two)
		twos++
	}
	for new(big.Int).Rem(rest, five).Cmp(zero) == 0 {
		rest.Div(rest, five)
		fives++
	}
	if rest.Cmp(one) != 0 {
		return 0, false
	}
	if twos > fives {
		return twos, true
	}
	return fives, true
}

// ParseAmount reads one USD literal under the cost scan's own bounds: a
// finite, nonnegative decimal of at most 64 characters with an exponent of
// at most 12 in magnitude. Anything else is no amount.
func ParseAmount(lit string) (*big.Rat, bool) {
	if !validNumberLiteral(lit) {
		return nil, false
	}
	rat, ok := new(big.Rat).SetString(lit)
	if !ok || rat.Sign() < 0 {
		return nil, false
	}
	return rat, true
}
