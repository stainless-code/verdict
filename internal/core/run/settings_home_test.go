package run

import "testing"

// Dispatch takes operator-defined agents, which are commands, and pricing its
// table from the settings file.
func TestARelativeHomeNamesNoAgentsOrPrices(t *testing.T) {
	base := t.TempDir()
	t.Chdir(base)
	planted := `{"agents":{"planted":{"binary":"planted"}},` +
		`"spend":{"budget_usd":1,"prices":{"m":{"input":1,"cached_input":1,"output":1}}}}`
	writeUnder(t, base, ".config/verdict/settings.json", planted)
	writeUnder(t, base, "rel/.config/verdict/settings.json", planted)
	for _, home := range []string{".", "rel"} {
		env := map[string]string{"HOME": home}
		agents, policy, ref := Personal(env)
		if ref != nil || len(agents) != 0 || policy != nil {
			t.Errorf("HOME=%q: Personal = %+v, %+v, %v; want nothing", home, agents, policy, ref)
		}
		if Prices(env).Priced() {
			t.Errorf("HOME=%q: Prices read a table, want none", home)
		}
	}
}
