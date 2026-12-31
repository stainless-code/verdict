package mcp

import (
	"testing"

	"github.com/stainless-code/verdict/internal/jq"
)

func TestAFetchAnswerCarriesItsWarnings(t *testing.T) {
	t.Parallel()
	if got := string(rawMarshal(withWarnings(jq.NewObj("dir", "x"), []string{"kept in y"}))); got != `{"dir":"x","warnings":["kept in y"]}` {
		t.Errorf("answer = %s, want the warning in it", got)
	}
	if got := string(rawMarshal(withWarnings(jq.NewObj("dir", "x"), nil))); got != `{"dir":"x"}` {
		t.Errorf("answer = %s, want no empty list", got)
	}
}
