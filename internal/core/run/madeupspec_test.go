package run

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
)

// Two reviewers who call a point not met end the run without a yes, but only
// when there is a spec that has points.
func TestTwoReviewersGradeNoPointsWithoutASpec(t *testing.T) {
	t.Parallel()
	const point = "The value stays"
	if points, ref := pointsOfTwo(t, point, false); ref != nil || points != 0 {
		t.Errorf("without a spec: %d points, refusal %v", points, ref)
	}
	if points, ref := pointsOfTwo(t, point, true); ref == nil || !strings.Contains(ref.Message, point) || points == 0 {
		t.Errorf("with a spec: %d points, refusal %v", points, ref)
	}
}

func pointsOfTwo(t *testing.T, point string, spec bool) (int, *core.RefusalError) {
	t.Helper()
	req, commander := coordinatorFixture(t)
	commander.finderDoc = strings.TrimSuffix(coordinatorReview, "}") + `,"spec_checks":[{"item":"` + point + `","status":"violated",` +
		`"evidence":{"path":"a.go","line":1,"quote":"new line 1"}}]}`
	if spec {
		writeUnder(t, commander.dir, "context.json", `[{"source":"issue-1","role":"spec"}]`)
		writeUnder(t, commander.dir, "context.txt",
			"<<<UNTRUSTED nonce=abc123 source=context>>>\nissue-1\n- "+point+"\n<<<END UNTRUSTED nonce=abc123>>>\n")
	}
	_, ref := TwoFinders(t.Context(), req)
	review := readPhaseObject(t, filepath.Join(commander.dir, "review.json"))
	return len(jq.Elements(readcommon.FieldOf(review, "spec_checks"))), ref
}
