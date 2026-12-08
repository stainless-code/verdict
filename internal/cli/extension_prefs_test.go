package cli_test

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/cli"
)

// TestPrefsExtensionEntries proves the settings every verb reads accept an
// allowlist entry, whose `path` field holds the substring "pat", and still
// refuse a credential key inside one.
func TestPrefsExtensionEntries(t *testing.T) {
	pin := `"sha256":"` + strings.Repeat("a", 64) + `"`
	dir := t.TempDir()
	// Absolute as this system spells it, escaped as JSON.
	path := func(name string) string {
		quoted, err := json.Marshal(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return `"path":` + string(quoted) + `,`
	}
	program, engine := path("verdict-evidence-token"), path("engine")
	entry := func(extra, tool string) string {
		return `{"extensions":{"token":{"kind":"evidence",` + program + pin + extra +
			`,"tools":{"patchbot":{` + engine + pin + tool + `}}}}}`
	}
	for _, tc := range []struct{ name, body, code string }{
		{name: "names and paths", body: entry("", "")},
		{name: "credential in an entry", body: entry(`,"api_key":"x"`, ""), code: "bad-settings-credentials"},
		{name: "credential in a tool", body: entry("", `,"token":"x"`), code: "bad-settings-credentials"},
		{name: "a path-like credential", body: entry(`,"pat":"x"`, ""), code: "bad-settings-credentials"},
		{name: "path outside the allowlist", body: `{"output":{"path":"x"}}`, code: "bad-settings-credentials"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertPrefsCode(t, tc.body, tc.code)
		})
	}
}

// assertPrefsCode reads body as the settings file: code "" must be accepted.
func assertPrefsCode(t *testing.T, body, code string) {
	t.Helper()
	_, err := cli.ResolvePrefs(&cli.Runner{}, map[string]string{"HOME": t.TempDir()},
		func(string) ([]byte, error) { return []byte(body), nil })
	got := ""
	if ref, ok := errors.AsType[*cli.RefusalError](err); ok {
		got = ref.Code
	}
	if got != code || (code == "" && err != nil) {
		t.Fatalf("err = %v; want code %q", err, code)
	}
}
