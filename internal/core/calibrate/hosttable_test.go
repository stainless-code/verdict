package calibratecore

import (
	"maps"
	"slices"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
)

func TestHostImplementationsMatchTable(t *testing.T) {
	t.Parallel()
	if got := slices.Sorted(maps.Keys(liveHosts)); !slices.Equal(got, core.CalibrateProviders()) {
		t.Errorf("calibrate implementations %v != table %v", got, core.CalibrateProviders())
	}
}
