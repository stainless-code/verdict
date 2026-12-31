package spend

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"math/big"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/storepath"
)

const (
	monthDirMode  = 0o700
	monthFileMode = 0o600
	// The lock of a user without a home lies in the checkout, among its bundles.
	monthLockDirMode = 0o755

	monthLayout = "2006-01"
)

// Entry is one receipt in the file that a user has for each month on a
// computer. It stays there when the bundle it comes from is deleted.
type Entry struct {
	// ID is the receipt's own, so that taking it over again counts it once.
	ID         string `json:"id"`
	At         string `json:"at"`
	Repository string `json:"repository"`
	// USD is what the run cost, "" while nobody can say.
	USD json.Number `json:"usd,omitempty"`
	// AtLeast is the known part of a cost that is not known as a whole.
	AtLeast json.Number `json:"at_least_usd,omitempty"`
	// Reserved is what a run that is not settled will likely cost. It counts for
	// other runs until Until, when this one cannot be running any more.
	Reserved json.Number `json:"reserved_usd,omitempty"`
	Until    string      `json:"reserved_until,omitempty"`
	// Superseded takes the receipt out of the month: another one of its bundle
	// speaks for the same run now. It is never written.
	Superseded bool `json:"-"`
}

// RepositorySum is what one repository, or all of them, cost in a month.
type RepositorySum struct {
	Repository string
	USD        string
	// Held are the entries of which the sum has what they reserved, not what
	// they cost.
	Held    []Entry
	Known   int
	Unknown int
}

// MTD is the sum as the checks of a limit read it.
func (s *RepositorySum) MTD(month string) MTD {
	return MTD{Month: month, KnownUSD: s.USD, KnownCount: s.Known, UnknownCount: s.Unknown}
}

// MonthFile is where the receipts of a month lie, below the user's state
// folder base: one line for each.
func MonthFile(base, month string) string {
	return filepath.Join(base, "verdict", "spend", month+".jsonl")
}

// ReadMonth returns the receipts of a month, nil where none was kept yet. A
// file that cannot be read is an error that names it, never a month without
// spend.
func ReadMonth(base, month string) ([]Entry, error) {
	path := MonthFile(base, month)
	raw, err := jq.CappedFile(path, jq.MaxCostBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, accessError(path, err)
	}
	var entries []Entry
	number := 0
	for line := range bytes.Lines(raw) {
		number++
		var entry Entry
		if err := json.Unmarshal(line, &entry); err != nil || !entry.valid() {
			return nil, unreadable(path, "is not a record of what your reviews cost in line "+strconv.Itoa(number), fixLine)
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

func (e *Entry) valid() bool {
	for _, amount := range []json.Number{e.USD, e.AtLeast, e.Reserved} {
		if _, ok := ParseAmount(amount.String()); amount != "" && !ok {
			return false
		}
	}
	return e.ID != ""
}

// AddToMonth takes receipts over into the month's file, each one once. One that
// was open there is settled by a later copy, and never the other way round. The
// caller holds the lock of the file.
func AddToMonth(base, month string, entries []Entry) error {
	kept, err := ReadMonth(base, month)
	if err != nil {
		return err
	}
	merged := mergeMonth(kept, entries)
	if slices.Equal(kept, merged) {
		return nil
	}
	return writeMonth(MonthFile(base, month), merged)
}

// EndHold is for a run that is over: what it reserved counts no longer, and
// what it cost is all there is. The caller holds the lock of the file.
func EndHold(base, month, id string) error {
	kept, err := ReadMonth(base, month)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(kept, func(e Entry) bool { return e.ID == id && e.Reserved != "" })
	if i < 0 {
		return nil
	}
	kept[i].Reserved, kept[i].Until = "", ""
	return writeMonth(MonthFile(base, month), kept)
}

func mergeMonth(kept, entries []Entry) []Entry {
	merged := slices.Clone(kept)
	for i := range entries {
		merged = mergeEntry(merged, &entries[i])
	}
	return merged
}

func mergeEntry(merged []Entry, entry *Entry) []Entry {
	i := slices.IndexFunc(merged, func(have Entry) bool { return have.ID == entry.ID })
	switch {
	case i < 0 && entry.Superseded:
	case i < 0:
		merged = append(merged, *entry)
	case entry.Superseded:
		merged = slices.Delete(merged, i, i+1)
	case merged[i].USD == "" || entry.USD != "":
		merged[i] = entry.after(&merged[i])
	}
	return merged
}

// after is the entry in the place of the one before it. The bundle it was read
// from knows of no reservation, so that stays until the run is settled.
func (e *Entry) after(before *Entry) Entry {
	next := *e
	if e.USD == "" && e.Reserved == "" {
		next.Reserved, next.Until = before.Reserved, before.Until
	}
	if e.USD == "" && lessThan(e.AtLeast, before.AtLeast) {
		next.AtLeast = before.AtLeast
	}
	return next
}

func lessThan(a, b json.Number) bool {
	known, ok := ParseAmount(b.String())
	if !ok {
		return false
	}
	other, ok := ParseAmount(a.String())
	return !ok || other.Cmp(known) < 0
}

func writeMonth(path string, entries []Entry) error {
	var out bytes.Buffer
	for i := range entries {
		line, err := jq.Marshal(entries[i])
		if err != nil {
			return jq.Sealed("write "+path, err)
		}
		out.Write(append(bytes.TrimSpace(line), '\n'))
	}
	if err := storepath.MkdirAll(filepath.Dir(path), monthDirMode); err != nil {
		return writeError(path, err)
	}
	if err := atomic.WriteFileMode(path, out.Bytes(), monthFileMode); err != nil {
		return writeError(path, err)
	}
	return nil
}

// Asking is the run that wants to know the sum: its own reservation is not for
// itself.
type Asking struct {
	At  time.Time
	Own string
}

// SumMonth adds the receipts up, for all repositories together and for each,
// the most expensive first.
func SumMonth(entries []Entry, who Asking) (total RepositorySum, repositories []RepositorySum) {
	amounts, all := map[string]*big.Rat{}, new(big.Rat)
	sums := map[string]*RepositorySum{}
	entries = slices.DeleteFunc(slices.Clone(entries), func(e Entry) bool { return strings.HasPrefix(e.ID, known) })
	for i := range entries {
		name := entries[i].Repository
		if sums[name] == nil {
			sums[name], amounts[name] = &RepositorySum{Repository: name}, new(big.Rat)
		}
		usd := entries[i].count(sums[name], who)
		amounts[name].Add(amounts[name], usd)
		all.Add(all, usd)
	}
	for name, sum := range sums {
		sum.USD = FormatRat(amounts[name])
		total.Known += sum.Known
		total.Unknown += sum.Unknown
		total.Held = append(total.Held, sum.Held...)
		repositories = append(repositories, *sum)
	}
	slices.SortFunc(repositories, func(a, b RepositorySum) int {
		if order := amounts[b.Repository].Cmp(amounts[a.Repository]); order != 0 {
			return order
		}
		return strings.Compare(a.Repository, b.Repository)
	})
	slices.SortFunc(total.Held, func(a, b Entry) int { return strings.Compare(a.Until+a.ID, b.Until+b.ID) })
	total.USD = FormatRat(all)
	return total, repositories
}

func (e *Entry) count(sum *RepositorySum, who Asking) *big.Rat {
	if usd, ok := ParseAmount(e.USD.String()); ok {
		sum.Known++
		return usd
	}
	sum.Unknown++
	part, ok := ParseAmount(e.AtLeast.String())
	if !ok {
		part = new(big.Rat)
	}
	until, err := time.Parse(time.RFC3339, e.Until)
	if held, ok := ParseAmount(e.Reserved.String()); ok && err == nil && e.ID != who.Own && who.At.Before(until) && held.Cmp(part) > 0 {
		sum.Held = append(sum.Held, *e)
		return held
	}
	return part
}

// Open is the part of what is reserved that the run is not known to have spent.
func (e *Entry) Open() string {
	open, ok := ParseAmount(e.Reserved.String())
	if !ok {
		return "0"
	}
	if spent, ok := ParseAmount(e.AtLeast.String()); ok {
		open = new(big.Rat).Sub(open, spent)
	}
	return FormatRat(open)
}

// OpenSum is what the entries hold together.
func OpenSum(held []Entry) *big.Rat {
	sum := new(big.Rat)
	for i := range held {
		if open, ok := ParseAmount(held[i].Open()); ok {
			sum.Add(sum, open)
		}
	}
	return sum
}

const earlierMonths = 3

// UsualCost is the median of what the settled runs of a repository cost in the
// latest of the last months that has any, "" without one. What cannot be read
// there is passed over: nothing is held against an earlier month.
func UsualCost(base, month, repository string, stateDirs []string) string {
	first, err := time.Parse(monthLayout, month)
	if err != nil {
		return ""
	}
	for back := range earlierMonths + 1 {
		at := first.AddDate(0, -back, 0).Format(monthLayout)
		kept, err := ReadMonth(base, at)
		if err != nil {
			kept = nil
		}
		// The file of an earlier month lacks what ran before verdict kept one.
		found, _ := receiptsBelow(stateDirs, at, repository)
		if usual := median(mergeMonth(kept, found), repository); usual != "" {
			return usual
		}
	}
	return ""
}

// median leaves out the runs that cost nothing: none of their agents started.
func median(entries []Entry, repository string) string {
	var amounts []*big.Rat
	for i := range entries {
		usd, ok := ParseAmount(entries[i].USD.String())
		if ok && usd.Sign() > 0 && entries[i].Repository == repository {
			amounts = append(amounts, usd)
		}
	}
	if len(amounts) == 0 {
		return ""
	}
	slices.SortFunc(amounts, func(a, b *big.Rat) int { return a.Cmp(b) })
	return FormatRat(amounts[len(amounts)/mtdBigTwo])
}
