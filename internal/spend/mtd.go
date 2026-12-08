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
	Month    string
	KnownUSD string // exact decimal, "" when no receipt contributed a known amount
	// Unreadable names every receipt, bundle or state directory that is there
	// but could not be counted. KnownUSD then misses an unknown amount, so no
	// ceiling may be enforced over it. Absence is not listed.
	Unreadable   []error
	KnownCount   int
	UnknownCount int
}

// allMonths is the month filter that keeps every dated receipt.
const allMonths = "*"

const (
	mtdDecimalBase = 10
	mtdFallbackDP  = 6
	mtdBigTwo      = 2
	mtdBigFive     = 5
	// chunksDirName is the per-chunk cost directory inside one bundle.
	chunksDirName = "chunks"
	// maxNumberLiteralLen bounds a JSON number literal before it reaches
	// [big.Rat.SetString], so a receipt cannot allocate an unbounded
	// rational; maxNumberExpAbs bounds the exponent likewise.
	maxNumberLiteralLen = 64
	maxNumberExpAbs     = 12
)

// MonthFor returns the UTC calendar month YYYY-MM for t.
func MonthFor(t time.Time) string {
	return t.UTC().Format("2006-01")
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
	entries, err := stateEntries(stateDir)
	if err != nil {
		m.Unreadable = []error{err}
		return m
	}
	sum := new(big.Rat)
	known := 0
	unknown := 0
	for _, e := range entries {
		dir := filepath.Join(stateDir, e.Name())
		switch {
		case e.IsDir() && IsCheckout(dir):
		case e.IsDir():
			m.Unreadable = append(m.Unreadable, aggregateBundle(dir, month, sum, &known, &unknown)...)
		case e.Type() != 0:
			m.Unreadable = append(m.Unreadable, linkedBundle(dir)...)
		}
	}
	m.settle(sum, known, unknown)
	return m
}

// stateEntries lists the state directory: nothing when there is none, an error
// when what is there cannot be listed or sits behind a link.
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

// linkedBundle reports a link where a bundle would be: verdict creates no such
// thing, and its receipts are not counted. A link to a file is not a bundle.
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
	sum := new(big.Rat)
	known := 0
	unknown := 0
	m.Unreadable = aggregateBundle(bundleDir, allMonths, sum, &known, &unknown)
	m.settle(sum, known, unknown)
	return m
}

// settle fills the aggregate's totals. A partially priced receipt contributes
// to the sum without being priced, so the exact amount is reported whenever
// any row contributed one, not only when a fully priced row did.
func (m *MTD) settle(sum *big.Rat, known, unknown int) {
	if known > 0 || sum.Sign() != 0 {
		m.KnownUSD = FormatRat(sum)
		m.KnownCount = known
	}
	m.UnknownCount = unknown
}

// aggregateBundle counts one bundle's spend for month from two sources with
// execution-level single-source within that month: recorded cost files are
// always counted for their own month, and the budget.json ledger is counted
// only for rows that are not the pre-run projection of already-counted
// recorded cost in the same month. A recorded file from another month never
// suppresses the requested month's ledger rows. It returns what it could not
// read.
func aggregateBundle(bundleDir, month string, sum *big.Rat, known, unknown *int) []error {
	// Said once for the bundle, not once for each receipt behind the link.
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
	// Every cost record is read whatever the bundle's shape, so a broken one is
	// always reported. A bundle whose spawns are receipted one by one (the
	// self-review loop's) is counted from those receipts alone: each carries its
	// own source, and the agent's record would count the same spend again.
	records, unread := readRecorded(bundleDir)
	bad = append(bad, unread...)
	if !perSpawn {
		countRecorded(records, month, sum, known, unknown, meta)
	}
	aggregateLedger(ledger, month, sum, known, unknown, meta)
	return bad
}

// ledgerOwner is one ledger row as a recorded cost file is matched to it:
// its execution, its time, and whether the agent CLI's own output priced it.
type ledgerOwner struct {
	at       time.Time
	exec     string
	measured bool
}

// ledgerOwners picks the ledger rows that can own a recorded cost file, and
// reports whether any row receipts a single spawn.
func ledgerOwners(ledger []any) ([]ledgerOwner, bool) {
	var owners []ledgerOwner
	perSpawn := false
	for _, row := range ledger {
		obj, ok := row.(*jq.Obj)
		if !ok {
			continue
		}
		perSpawn = perSpawn || stringFieldOf(obj, "scope") == ScopeSpawn
		if owner, ok := ledgerOwnerOf(obj); ok {
			owners = append(owners, owner)
		}
	}
	return owners, perSpawn
}

// readLedger is [ReadLedger] for the readers that only describe or estimate —
// the publish footer, the fetch estimate, a projected price — where a ledger
// that cannot be read contributes nothing. Nothing that enforces a ceiling or
// rewrites the ledger uses it.
func readLedger(bundleDir string) []any {
	rows, err := ReadLedger(bundleDir)
	if err != nil {
		return nil
	}
	return rows
}

// ledgerOwnerOf is one row as an owner; false when its time is unreadable.
func ledgerOwnerOf(obj *jq.Obj) (ledgerOwner, bool) {
	at, _ := obj.Get("at")
	when, ok := atTimeOf(at)
	return ledgerOwner{at: when, exec: stringFieldOf(obj, fieldExecutionID), measured: settledMeasured(obj)}, ok
}

// fieldExecutionID is the ledger and cost-record field naming an execution.
const fieldExecutionID = "execution_id"

// settledMeasured reports a ledger row the agent CLI's own output priced:
// measured spend that no self-report outranks or suppresses.
func settledMeasured(obj *jq.Obj) bool {
	by := stringFieldOf(obj, "priced_by")
	return by == PricedMeasured || by == PricedTokens
}

// unidentifiedExecID is the execution identity of a receipt that named no
// execution. cost.json is agent-written and may omit the execution_id its
// budget.json row carries, so an unidentified receipt and an identified row
// can still be two halves of one authorization.
const unidentifiedExecID = ""

// recordedMeta carries the in-month recorded-cost identity that decides
// which ledger rows are pre-run projections of already-counted spend. The map
// is keyed by execution identity and holds the latest in-month recorded
// timestamp that identity carries: presence is the execution-level match,
// and the timestamp is how far that identity's recorded cost already covers
// the ledger. Records from other months are excluded from meta, so they
// cannot suppress the requested month's ledger.
type recordedMeta struct {
	maxAt  map[string]time.Time
	owners []ledgerOwner
}

// measuredOwner reports a recorded receipt whose spend a measured ledger row
// already counts: the latest row at or before it, of its execution (any
// execution when it names none), was priced from the agent's own output.
func (m *recordedMeta) measuredOwner(exec string, at time.Time) bool {
	var owner *ledgerOwner
	for i := range m.owners {
		if row := &m.owners[i]; row.owns(exec, at) && (owner == nil || row.at.After(owner.at)) {
			owner = row
		}
	}
	return owner != nil && owner.measured
}

// owns reports a row a receipt of exec could belong to: the receipt's
// execution (any, when it names none), written at or before the receipt.
func (r *ledgerOwner) owns(exec string, at time.Time) bool {
	return (exec == unidentifiedExecID || r.exec == exec) && !r.at.After(at)
}

// note records one in-month receipt's identity and timestamp, keeping the
// latest timestamp each identity carries.
func (m *recordedMeta) note(exec string, at time.Time) {
	if prev, ok := m.maxAt[exec]; ok && !at.After(prev) {
		return
	}
	m.maxAt[exec] = at
}

// readRecorded reads the bundle's recorded cost files — cost.json plus the
// chunk cost files — mirroring the report rollup's selection: manifest chunk
// names plus the chunk-*.cost.json glob, deduplicated so a chunk named by both
// is read once. bad names what could not be read.
func readRecorded(bundleDir string) (records []any, bad []error) {
	names, err := recordedCostNames(bundleDir)
	if err != nil {
		bad = []error{err}
	}
	for _, name := range names {
		rows, err := readRows(bundleDir, name, true)
		if err != nil {
			bad = append(bad, err)
		}
		records = append(records, rows...)
	}
	return records, bad
}

// countRecorded counts the recorded receipts whose timestamp falls in month and
// notes them in meta. Records outside month, and records without a parseable
// timestamp, name no month's spend and never suppress the ledger.
func countRecorded(records []any, month string, sum *big.Rat, known, unknown *int, meta *recordedMeta) {
	for _, rec := range records {
		processCostRecord(rec, month, sum, known, unknown, meta)
	}
}

// recordedCostNames lists the bundle record and every chunk record. The error
// is a chunk directory that is there but cannot be listed.
func recordedCostNames(bundleDir string) ([]string, error) {
	chunks, err := globChunkNames(bundleDir)
	if err != nil {
		return []string{"cost.json"}, err
	}
	names := append([]string{"cost.json"}, manifestChunkNames(bundleDir)...)
	names = append(names, chunks...)
	slices.Sort(names)
	return slices.Compact(names), nil
}

// manifestChunkNames adds the chunk records the manifest names. An unreadable
// manifest hides none: verdict names every chunk `chunk-NN`, which the
// directory listing finds on its own.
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

// manifestChunkList reads the chunks manifest's chunk entries. A manifest
// that decodes to any other shape invalidates the whole manifest: a chunk
// named by a half-readable manifest would be counted by nobody.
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

// chunkEntries lists the chunk directory: none when there is no directory,
// an error when what is there cannot be listed.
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

// processCostRecord counts one cost record when its timestamp falls in
// month and updates meta for that in-month record. Legacy records without
// "at" name no month and are excluded.
func processCostRecord(rec any, month string, sum *big.Rat, known, unknown *int, meta *recordedMeta) {
	obj, ok := rec.(*jq.Obj)
	if !ok {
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
		return
	}
	meta.note(exec, atTime)
	est, _ := obj.Get("est_usd")
	if rat, ok := ratOfJSONNumber(est); ok {
		sum.Add(sum, rat)
		*known++
		return
	}
	*unknown++
}

// aggregateLedger counts a bundle's budget.json receipt ledger for month.
// Each invocation's receipt counts once; rows without an invocation_id that
// share an execution_id — or a projection_sha256 when no execution_id was
// recorded — count once, so the ledger cannot double-count a retried
// authorization. Rows already represented by in-month recorded cost are
// suppressed via meta.
func aggregateLedger(ledger []any, month string, sum *big.Rat, known, unknown *int, meta *recordedMeta) {
	seen := map[string]bool{}
	for _, receipt := range ledger {
		countLedgerReceipt(receipt, month, seen, sum, known, unknown, meta)
	}
}

func countLedgerReceipt(receipt any, month string, seen map[string]bool, sum *big.Rat, known, unknown *int, meta *recordedMeta) {
	obj, ok := receipt.(*jq.Obj)
	if !ok {
		return
	}
	at, _ := obj.Get("at")
	if !isInMonth(at, month) {
		return
	}
	if isLedgerSuppressed(obj, at, meta) {
		return
	}
	if isDuplicate(obj, seen) {
		return
	}
	countLedgerValue(obj, sum, known, unknown)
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

// isLedgerSuppressed reports whether one in-month ledger row is the pre-run
// projection of already-counted in-month recorded cost: a row at or before
// the latest recorded timestamp its own execution identity carries is
// covered. A strictly later row is not, so a resumed run's new projection
// after its earlier recorded cost stays visible to every concurrent scan.
// Unidentified recorded cost covers any row, whichever identity the row
// carries, because legacy cost.json omits the id its budget.json row holds.
// A ledger timestamp that cannot be ordered against the recorded cost is
// suppressed: never double-count what cannot be compared. A row priced from
// the agent CLI's own output is never suppressed: no self-report outranks
// measured spend.
func isLedgerSuppressed(obj *jq.Obj, at any, meta *recordedMeta) bool {
	ledgerAt, ok := atTimeOf(at)
	if !ok {
		return true
	}
	if settledMeasured(obj) {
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

// countLedgerValue counts one in-month ledger row. A fully priced projection
// writes projected_usd. A partially priced one writes projected_usd null and
// keeps its known lower bound in projection.known_subtotal_usd — the priced
// phases are committed spend, so that subtotal is summed, while the row still
// counts as unknown because its unpriced phases leave the true cost unknown.
// Dropping the subtotal would hide committed spend from the monthly ceiling:
// a row carrying $2 known plus an unpriced phase let a second bundle
// authorize against the same month-to-date. A row with neither adds nothing
// and stays unknown.
func countLedgerValue(obj *jq.Obj, sum *big.Rat, known, unknown *int) {
	projected, _ := obj.Get("projected_usd")
	if rat, ok := ratOfJSONNumber(projected); ok {
		sum.Add(sum, rat)
		*known++
		return
	}
	if rat, ok := knownSubtotalOf(obj); ok {
		sum.Add(sum, rat)
	}
	*unknown++
}

// knownSubtotalOf reads the known lower bound a partially priced ledger row
// keeps in its projection object. The projection is written by the run layer,
// so a non-object or malformed subtotal reads as absent: unknown, never a
// guessed amount.
func knownSubtotalOf(obj *jq.Obj) (*big.Rat, bool) {
	projection, _ := obj.Get("projection")
	projObj, ok := projection.(*jq.Obj)
	if !ok {
		return nil, false
	}
	subtotal, _ := projObj.Get("known_subtotal_usd")
	return ratOfJSONNumber(subtotal)
}

// budgetDedupeKey is the authorization identity one ledger row carries:
// its invocation_id, else its execution_id, falling back to its
// projection_sha256 when the row recorded neither. Rows with none of them
// have no identity and every one of them counts.
func budgetDedupeKey(obj *jq.Obj) string {
	// Each invocation of an execution authorized, and spent, on its own: a
	// resumed execution's receipts each count, settled or not. One
	// invocation's receipt is one row, settled in place.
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

// openBundleFile is readReceipt for a caller that treats every failure as
// "no record": the chunk manifest, and the loop's attempt prices, where a
// missing record leaves the spend unknown, never free.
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
	// jq may have decoded "at" as a string already; non-string means no timestamp.
	return ""
}

// monthOf parses a timestamp and returns its UTC calendar month. The
// parse comes first — never a string-prefix match — so a timezone-offset
// timestamp is bucketed by its UTC instant: 2026-06-01T02:00:00+05:00
// is May in UTC, not June. Unparseable timestamps read false: unknown,
// never mis-bucketed.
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

// atTimeOf parses a timestamp to its UTC instant. It reports false for
// unparseable timestamps, so suppression comparisons never guess.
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

// sameMonth reports whether the timestamp's UTC calendar month is month.
func sameMonth(at any, month string) bool {
	recordMonth, ok := monthOf(at)
	return ok && month != "" && (month == allMonths || recordMonth == month)
}

// ratOfJSONNumber reads an exact nonnegative JSON number. String-encoded
// numbers ("7") are unknown — strict JSON numbers only — and any
// magnitude or exponent beyond the budget is unknown rather than
// allocating an unbounded rational.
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
