package readcommon

import (
	"errors"
	"io/fs"
	"os"

	"github.com/stainless-code/verdict/internal/jq"
)

// StoredReceipt is one of the two files a review leaves: post.json or
// record.json.
type StoredReceipt struct {
	Doc      map[string]any
	Suffix   string
	Identity string
	at       string
}

// StoredReceipts are what a bundle holds of its reviews. Every reader judges
// one review and never puts two together: a review that leaves something out
// does not borrow it from an older one.
type StoredReceipts struct {
	// Current is the newest review of exactly the state at hand, nil when no
	// review covers it.
	Current *StoredReceipt
	// Newest is the newest review of any state.
	Newest *StoredReceipt
	// Broken names a file nobody can read. Its review may be the newest one, so
	// no other file stands in for it.
	Broken string
}

var receiptFiles = []struct{ suffix, stamp string }{{PostSuffix, "posted_at"}, {RecordSuffix, "recorded_at"}}

// ReadStoredReceipts reads both files of dir. identity is the commit, or the
// digest of the diff, a review has to cover.
func ReadStoredReceipts(dir, identity string) StoredReceipts {
	var out StoredReceipts
	for _, file := range receiptFiles {
		receipt, broken := readStoredReceipt(dir, file.suffix, file.stamp)
		switch {
		case broken:
			out.Broken = file.suffix[1:]
			continue
		case receipt == nil:
			continue
		}
		out.Newest = newerReceipt(out.Newest, receipt)
		if identity != "" && receipt.Identity == identity {
			out.Current = newerReceipt(out.Current, receipt)
		}
	}
	return out
}

func newerReceipt(kept, next *StoredReceipt) *StoredReceipt {
	if kept == nil || next.at > kept.at {
		return next
	}
	return kept
}

func readStoredReceipt(dir, suffix, stamp string) (receipt *StoredReceipt, broken bool) {
	if _, err := os.Lstat(dir + suffix); errors.Is(err, fs.ErrNotExist) {
		return nil, false
	}
	doc, ok := decodeStore(dir+suffix, jq.MaxPRBytes)
	if !ok {
		return nil, true
	}
	fields, ok := jq.AsMap(doc)
	if !ok {
		return nil, true
	}
	return &StoredReceipt{Doc: fields, Suffix: suffix, Identity: ReceiptIdentity(fields), at: jq.StrOf(fields[stamp])}, false
}

// Judged is the review the readers judge: the newest of the state at hand, or
// the newest at all, whose identity then says what it covers.
func (r *StoredReceipts) Judged() *StoredReceipt {
	switch {
	case r.Broken != "":
		return nil
	case r.Current != nil:
		return r.Current
	}
	return r.Newest
}
