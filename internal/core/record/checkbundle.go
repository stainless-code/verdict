package recordcore

import (
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/noblock"
	"github.com/stainless-code/verdict/internal/readcommon"
)

// CheckBundle normalizes the review bytes, then runs the bundle-level shape
// check record applies on every path. A missing or unreadable full.diff
// refuses missing-diff instead of checking an empty diff.
func CheckBundle(dir string, review []byte) (CheckResult, *core.RefusalError) {
	normalized, repairs := NormalizeReview(review)
	return checkNormalized(dir, normalized, repairs)
}

func checkNormalized(dir string, normalized []byte, repairs []Problem) (CheckResult, *core.RefusalError) {
	return checkPhase(dir, normalized, repairs, false)
}

// CheckDiscovery checks S4 evidence before cross-checking is complete.
func CheckDiscovery(dir string, review []byte) (CheckResult, *core.RefusalError) {
	normalized, repairs := NormalizeReview(review)
	return checkPhase(dir, normalized, repairs, true)
}

func checkPhase(dir string, normalized []byte, repairs []Problem, discovery bool) (CheckResult, *core.RefusalError) {
	st := &state{dir: dir}
	if invalidJSON(normalized) == nil {
		if ref := st.validateSuppressionBytes(normalized); ref != nil {
			return CheckResult{}, ref
		}
	}
	diff, err := noblock.ReadFile(dir + diffSuffix)
	if err != nil {
		return CheckResult{}, &core.RefusalError{Code: codeMissingDiff, Message: core.Msgf(msgMissingDiff, dir)}
	}
	in := CheckInput{
		Diff:          string(diff),
		ExcludedPaths: st.excludedPaths(),
		HeadSHA:       bundleCheckHead(dir),
		NoSpec:        !readcommon.HasSpec(dir),
	}
	in.ChunkNames, in.ChunkManifest = chunkCheckNames(dir)
	if verification, ok := ReadOptional(dir + "/verification.json"); ok {
		in.Verification, in.HasVerification = verification, true
	}
	return withPhaseEvidence(dir, normalized, MergeRepairs(CheckReviewInput(normalized, in), repairs, normalized), discovery), nil
}

func withPhaseEvidence(dir string, normalized []byte, res CheckResult, discovery bool) CheckResult {
	out := phaseEvidenceOf(dir, normalized, discovery)
	if out.receipt == nil {
		return res
	}
	check := newEvidenceCheck(out.receipt, out.problems)
	res.Evidence = check
	res.Errors += check.Errors
	return res
}

func bundleCheckHead(dir string) string {
	store := readcommon.OpenBundle(dir)
	if head := store.Head(); head != "" {
		return head
	}
	return readcommon.JSONStr(dir+sourceSuffix, "head_sha")
}
