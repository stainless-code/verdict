package spend

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"path/filepath"

	"github.com/stainless-code/verdict/internal/jq"
)

// BundleReceipts are the receipts of one bundle for the month's file, by the
// rules [AggregateMTD] counts them with. Those that do not count, since another
// one speaks for the same run, are marked as superseded: one that was taken
// over before must not stay beside it.
func BundleReceipts(bundleDir, month, repository string) ([]Entry, []error) {
	var entries []Entry
	counts := map[string]bool{}
	t := newTally()
	t.seen = func(row *jq.Obj, usd *big.Rat, how counted) {
		entry := entryOf(bundleDir, repository, row, usd, how)
		counts[entry.ID] = counts[entry.ID] || how != countedNot
		entries = append(entries, entry)
	}
	bad := aggregateBundle(bundleDir, month, t)
	kept := entries[:0]
	for _, entry := range entries {
		if !entry.Superseded || !counts[entry.ID] {
			kept = append(kept, entry)
		}
	}
	return kept, bad
}

func entryOf(bundleDir, repository string, row *jq.Obj, usd *big.Rat, how counted) Entry {
	at := stringFieldOf(row, "at")
	entry := Entry{ID: receiptID(bundleDir, row, at), At: at, Repository: repository, Superseded: how == countedNot}
	switch {
	case usd == nil:
	case how == countedWhole:
		entry.USD = json.Number(FormatRat(usd))
	default:
		entry.AtLeast = json.Number(FormatRat(usd))
	}
	return entry
}

const rowIDBytes = 16

// receiptID is the id that verdict gave the run. What an agent wrote into
// cost.json has none and is known by its place and time; one that is written
// again with another time counts twice, which stops too early and never too
// late.
func receiptID(bundleDir string, row *jq.Obj, at string) string {
	exec := stringFieldOf(row, fieldExecutionID)
	switch inv := stringFieldOf(row, "invocation_id"); {
	case inv != "":
		return "invocation:" + inv
	case exec != "" && stringFieldOf(row, "scope") != "":
		return "execution:" + exec
	}
	if resolved, err := filepath.EvalSymlinks(bundleDir); err == nil {
		bundleDir = resolved
	}
	sum := sha256.Sum256([]byte(bundleDir + "\x00" + exec + "\x00" + stringFieldOf(row, "projection_sha256") + "\x00" + at))
	return "row:" + hex.EncodeToString(sum[:rowIDBytes])
}
