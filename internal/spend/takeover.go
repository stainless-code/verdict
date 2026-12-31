package spend

import "slices"

// known is the entry that says a repository was looked through this month. It
// has no cost of its own.
const known = "repository:"

// TakeOver brings the month's file up to date with the receipts below the state
// folders, those of all worktrees of a repository. earlier is what the ones
// found by the month's first look cost, "" without any: they did not count
// toward this limit before. A receipt that cannot be read is in bad, and the
// others are taken over all the same. The caller holds the lock of the file.
func TakeOver(base, month, repository string, stateDirs []string) (earlier string, bad []error, err error) {
	kept, err := ReadMonth(base, month)
	if err != nil {
		return "", nil, err
	}
	found, bad := receiptsBelow(stateDirs, month, repository)
	if len(bad) > 0 {
		// The look is not over: what is read later is told of then.
		return "", bad, AddToMonth(base, month, found)
	}
	seen := Entry{ID: known + repository, Repository: repository, USD: "0"}
	if !slices.ContainsFunc(kept, func(have Entry) bool { return have.ID == seen.ID }) {
		if sum, _ := SumMonth(mergeMonth(nil, found), Asking{}); sum.USD != "0" {
			earlier = sum.USD
		}
		found = append(found, seen)
	}
	return earlier, nil, AddToMonth(base, month, found)
}

// MonthNow is the month as [TakeOver] would leave it, without writing it. What
// cannot be read is in bad, and the others are in entries all the same.
func MonthNow(base, month, repository string, stateDirs []string) (entries []Entry, bad []error) {
	found, bad := receiptsBelow(stateDirs, month, repository)
	kept, err := ReadMonth(base, month)
	if err != nil {
		bad = append(bad, err)
	}
	return mergeMonth(kept, found), bad
}

func receiptsBelow(stateDirs []string, month, repository string) (found []Entry, bad []error) {
	for _, dir := range stateDirs {
		bad = append(bad, eachBundle(dir, func(bundle string) []error {
			entries, unread := BundleReceipts(bundle, month, repository)
			found = append(found, entries...)
			return unread
		})...)
	}
	return found, bad
}
