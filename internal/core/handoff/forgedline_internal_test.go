package handoff

import (
	"errors"
	"testing"

	"github.com/stainless-code/verdict/internal/forgedline"
)

func TestStoreErrorCannotForgeErrorLine(t *testing.T) {
	t.Parallel()
	forgedline.AssertOneErrorLine(t, refusalOf(errors.New(forgedline.Value)), forgedline.Named)
}
