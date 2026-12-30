package agentcatalog

import (
	"slices"
	"strings"
	"testing"
)

// rowsPastTheWeb are the CLIs whose web tools nobody could read about.
// Each has to refuse a review for another reason.
var rowsPastTheWeb = []string{"bob"}

// A new row fails here until somebody has looked up whether its model
// can search or fetch, and what stops that.
func TestEveryLaunchRowAnswersForTheWeb(t *testing.T) {
	t.Parallel()
	for _, row := range All() {
		if row.Launch == nil {
			continue
		}
		reach := row.Launch.Reach()
		switch refuses := row.Launch.Shell.Refusal() != "" || row.Launch.Tooling.Refusal() != ""; {
		case slices.Contains(rowsPastTheWeb, row.Name) != (reach != "" && row.Launch.Shell.Posture == ShellNone):
			t.Errorf("%s %s: read its docs or source and fill in Web", row.Name, reach)
		case reach != "" && !refuses:
			t.Errorf("%s reviews without an opt-in, and its model %s", row.Name, reach)
		}
		assertDenialIsLaunched(t, row.Name, row.Launch)
	}
}

func assertDenialIsLaunched(t *testing.T, name string, launch *Launch) {
	t.Helper()
	web := &launch.Web
	if web.Citation != "" && !strings.HasPrefix(web.Citation, "https://") {
		t.Errorf("%s cites %q for its web tools", name, web.Citation)
	}
	carried := strings.Join(slices.Concat(launch.DiscoveryArgs, launch.ReviewArgs, []string{launch.Shell.Config}), " ")
	if !strings.Contains(carried, web.Denial) {
		t.Errorf("%s says that %q denies its web tools, and its review launch does not carry it: %s", name, web.Denial, carried)
	}
}

func TestAnUndeclaredWebToolIsNoAnswer(t *testing.T) {
	t.Parallel()
	for want, launch := range map[string]*Launch{
		"says nothing about its web tools":                                 {Shell: noShell("x")},
		"reaches it through its shell":                                     {Shell: openShell("x")},
		"has web tools, and nothing verdict sets is verified to deny them": {Shell: noShell("x"), Web: webUnknown("x")},
		"": {Shell: noShell("x"), Web: webNone("x")},
	} {
		if got := launch.Reach(); got != want {
			t.Errorf("Reach() = %q, want %q", got, want)
		}
	}
}

// Everything else is denied, whatever a later version calls it. `*` has to come
// first, because the last match wins.
func TestSettingsAllowReadingAndEditingAlone(t *testing.T) {
	t.Parallel()
	const want = `{"*":"deny","edit":{"*":"deny","{answer}/*":"allow"},"glob":"allow","grep":"allow","list":"allow",` +
		`"read":{"*":"allow","*.env":"deny","*.env.*":"deny","*.env.example":"allow"},"skill":"allow"}`
	for _, name := range []string{"kilo", "opencode"} {
		row, _ := Lookup(name)
		if !strings.Contains(row.Launch.Shell.Config, `"permission":`+want+`}`) {
			t.Errorf("%s runs with %s, want the permissions %s", name, row.Launch.Shell.Config, want)
		}
	}
}
