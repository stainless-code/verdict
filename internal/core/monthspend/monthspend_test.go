package monthspend

import (
	"context"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/spend"
)

type noGit struct{}

func (noGit) Run(context.Context, *core.Command) (core.Result, error) {
	return core.Result{ExitCode: 128}, nil
}

func TestTheSumsTellTheRepositoryAtHandFromTheOthers(t *testing.T) {
	t.Parallel()
	root, home := t.TempDir(), t.TempDir()
	rt := &core.Runtime{Env: map[string]string{"HOME": home}, Commander: noGit{}}
	place := At(t.Context(), rt, nil, root, time.Date(2026, 5, 15, 0, 0, 0, 0, time.UTC))
	if place.Base == "" || place.Month != "2026-05" || place.Repository != root || len(place.StateDirs) != 1 {
		t.Fatalf("place = %+v", place)
	}
	sums := place.Sum([]spend.Entry{{ID: "a", Repository: root, USD: "1"}, {ID: "b", Repository: "other", USD: "2"}}, spend.Asking{})
	if sums.All.KnownUSD != "3" || sums.Here.KnownUSD != "1" || sums.Most[0].Repository != "other" {
		t.Errorf("sums = %+v", sums)
	}
	if none := place.Sum([]spend.Entry{{ID: "b", Repository: "other", USD: "2"}}, spend.Asking{}); none.Here.KnownUSD != "0" {
		t.Errorf("a repository without a review this month cost %q, want 0", none.Here.KnownUSD)
	}
	if Base(nil) != "" || Base(&core.Runtime{}) != "" {
		t.Error("a user without a home has a place for the month")
	}
}
