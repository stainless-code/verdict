package triagecore

import (
	"testing"

	"github.com/stainless-code/verdict/internal/forgedline"
)

func TestStatusCannotForgeErrorLine(t *testing.T) {
	t.Parallel()
	forgedline.AssertOneErrorLine(t, checkStatus(forgedline.Value), "unknown status '"+forgedline.Named+"'")
}
