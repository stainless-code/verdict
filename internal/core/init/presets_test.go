package initcore

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	panelcore "github.com/stainless-code/verdict/internal/core/panel"
	"github.com/stainless-code/verdict/internal/jq"
)

var pinned = map[string]bool{"chill": false, "standard": true, "strict": true}

func writtenPanel(t *testing.T, name string) []string {
	t.Helper()
	var cfg struct {
		Defaults struct {
			Panel []string `json:"panel"`
		} `json:"defaults"`
	}
	if err := json.Unmarshal([]byte(presetFiles(presets[name])[configName]), &cfg); err != nil {
		t.Fatalf("%s: init wrote invalid config.json: %v", name, err)
	}
	return cfg.Defaults.Panel
}

func TestEveryPresetIsClassified(t *testing.T) {
	t.Parallel()
	names := PresetValues()
	got := make([]string, 0, len(pinned))
	for name := range pinned {
		got = append(got, name)
	}
	slices.Sort(got)
	if !slices.Equal(names, got) {
		t.Fatalf("presets %v and the pinned table %v differ; classify the new preset", names, got)
	}
}

func TestPresetRostersPassPanelValidation(t *testing.T) {
	t.Parallel()
	for _, name := range PresetValues() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			checkPresetRoster(t, name)
		})
	}
}

func checkPresetRoster(t *testing.T, name string) {
	t.Helper()
	roster := writtenPanel(t, name)
	if got := len(roster) > 0; got != pinned[name] {
		t.Fatalf("%s wrote roster %v; documented as pinned=%v", name, roster, pinned[name])
	}
	if len(roster) > 0 {
		requirePanelAccepts(t, name, roster)
	}
}

func requirePanelAccepts(t *testing.T, name string, roster []string) {
	t.Helper()
	_, _, _, err := panelcore.Plan("bundle", "head", "now", strings.Join(roster, "\n")+"\n", "prompt", jq.NewObj())
	if err != nil {
		t.Fatalf("panel refuses the %s roster %v: %v", name, roster, err)
	}
}
