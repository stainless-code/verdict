package postcore

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/noblock"
)

type storedRecord struct {
	Approval     *core.ApprovalReceipt
	Head         string
	DiffSHA256   string
	ReviewSHA256 string
}

const recordFile = "/record.json"

func loadStoredRecord(dir string) (storedRecord, bool) {
	raw, err := noblock.ReadFile(dir + recordFile)
	if err != nil {
		return storedRecord{}, false
	}
	var receipt struct {
		Head         string          `json:"head"`
		DiffSHA256   string          `json:"diff_sha256"`
		ReviewSHA256 string          `json:"review_sha256"`
		Approval     json.RawMessage `json:"approval"`
	}
	if json.Unmarshal(raw, &receipt) != nil || len(receipt.Approval) == 0 {
		return storedRecord{}, false
	}
	out := storedRecord{
		Head:         receipt.Head,
		DiffSHA256:   receipt.DiffSHA256,
		ReviewSHA256: receipt.ReviewSHA256,
	}
	if json.Unmarshal(receipt.Approval, &out.Approval) != nil || out.Approval == nil {
		return storedRecord{}, false
	}
	return out, true
}

func (st *state) checkRecordFresh() *core.RefusalError {
	record, ok := loadStoredRecord(st.dir)
	if !ok {
		return nil
	}
	if record.Head != st.commitID || record.DiffSHA256 != fileSHA256(st.dir+"/full.diff") ||
		record.ReviewSHA256 != bytesSHA256(st.reviewRaw) {
		return &core.RefusalError{Code: "record-stale", Message: msgRecordStale}
	}
	st.recorded = record.Approval
	return nil
}

func (st *state) adoptStoredApproval() {
	if st.recorded != nil {
		st.merged.Approval = st.recorded
	}
}

func fileSHA256(path string) string {
	raw, err := noblock.ReadFile(path)
	if err != nil {
		return ""
	}
	return bytesSHA256(raw)
}

func bytesSHA256(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
