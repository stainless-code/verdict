package reportcore

import (
	"testing"

	"github.com/stainless-code/verdict/internal/forgedline"
)

func TestCompareTargetCannotForgeErrorLine(t *testing.T) {
	t.Parallel()
	forgedline.AssertOneErrorLine(t, missingCompare(forgedline.Value), "--compare "+forgedline.Named+" names no bundle")
}
