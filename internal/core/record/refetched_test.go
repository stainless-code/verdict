package recordcore_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	recordcore "github.com/stainless-code/verdict/internal/core/record"
	"github.com/stainless-code/verdict/internal/testkit"
)

// refetching is a fetch that ends while record reads: record's first warning
// comes after it read the review and before it reads the diff.
type refetching struct {
	*testkit.Collector
	diff string
}

func (r *refetching) Warn(msg string) {
	r.Collector.Warn(msg)
	raw, err := os.ReadFile(r.diff)
	if err := errors.Join(err, os.WriteFile(r.diff, append(raw, '\n'), 0o600)); err != nil {
		panic(err)
	}
}

func TestRecordRefusesAStateThatMovedWhileItRead(t *testing.T) {
	bundle(t, "local-moved", reviewJSON(""))
	diff, err := filepath.Abs(".verdict/state/local-moved/full.diff")
	if err != nil {
		t.Fatal(err)
	}
	c := &testkit.Collector{}
	req := recordRequest(t, c, "local-moved")
	req.Progress = &refetching{Collector: c, diff: diff}
	_, ref := recordcore.Run(context.Background(), req)
	if ref == nil || ref.Code != "stale-review-artifact" || !strings.Contains(ref.Message, "was fetched again while record read it") {
		t.Fatalf("record = %v, want stale-review-artifact", ref)
	}
	if _, err := os.Stat(filepath.Dir(diff) + "/findings.json"); err == nil {
		t.Error("record wrote findings of a mixed state")
	}
}
