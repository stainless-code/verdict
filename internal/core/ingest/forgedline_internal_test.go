package ingestcore

import (
	"io/fs"
	"testing"

	"github.com/stainless-code/verdict/internal/forgedline"
)

func TestSARIFPathCannotForgeErrorLine(t *testing.T) {
	t.Parallel()
	forgedline.AssertOneErrorLine(t, classifySARIFReadErr(forgedline.Value, fs.ErrNotExist),
		"missing SARIF file "+forgedline.Named)
}
