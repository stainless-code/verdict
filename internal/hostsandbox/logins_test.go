package hostsandbox

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/agentcatalog"
)

// locationsUnder is the table reviewer's launch hides for the variables in
// env, whose values are given below a temporary base as the wanted paths are.
func locationsUnder(t *testing.T, reviewer string, env ...string) func(string) bool {
	t.Helper()
	base := resolvedTempDir(t)
	childEnv := []string{"HOME=" + filepath.Join(base, "h")}
	for _, entry := range env {
		name, value, _ := strings.Cut(entry, "=")
		childEnv = append(childEnv, name+"="+filepath.Join(base, filepath.FromSlash(value)))
	}
	got, err := Inputs{ChildEnv: childEnv}.ReviewLocations(reviewer, filepath.Join(base, "r"), false)
	if err != nil {
		t.Fatal(err)
	}
	return func(want string) bool {
		return slices.Contains(got, filepath.Join(base, filepath.FromSlash(want)))
	}
}

func wantHidden(t *testing.T, hidden func(string) bool, want bool, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if hidden(path) != want {
			t.Errorf("%s hidden = %t, want %t", path, !want, want)
		}
	}
}

// declaredLogin is one login file a row declares.
type declaredLogin struct{ row, file string }

// declaredLogins is every login file the catalog declares.
func declaredLogins() []declaredLogin {
	var out []declaredLogin
	rows := agentcatalog.All()
	for i := range rows {
		out = append(out, loginsOf(rows[i].Name, rows[i].Logins)...)
	}
	return out
}

func loginsOf(row string, logins *agentcatalog.Logins) []declaredLogin {
	if logins == nil {
		return nil
	}
	out := make([]declaredLogin, 0, len(logins.Files))
	for _, file := range logins.Files {
		out = append(out, declaredLogin{row: row, file: file})
	}
	return out
}

// TestCredentialTableHidesEveryDeclaredLogin proves a row's declaration is
// all it takes to hide a file from a launch that is not the row's own.
func TestCredentialTableHidesEveryDeclaredLogin(t *testing.T) {
	hidden := locationsUnder(t, "")
	for _, login := range declaredLogins() {
		if !hidden("h/" + login.file) {
			t.Errorf("%s declares %s, which the table does not hide", login.row, login.file)
		}
	}
}

// TestCredentialPathsAgentEntriesAreDeclared keeps the agent logins listed in
// CredentialPaths declared by a row too, so the row's relocation variables
// cover them.
func TestCredentialPathsAgentEntriesAreDeclared(t *testing.T) {
	declared := map[string]bool{}
	for _, login := range declaredLogins() {
		declared[login.file] = true
	}
	for _, path := range []string{
		".codex/auth.json", ".local/share/opencode/auth.json", ".local/share/opencode/mcp-auth.json",
		".local/share/opencode", ".pi/agent/auth.json", ".claude/.credentials.json", ".config/github-copilot",
		".gemini/oauth_creds.json",
	} {
		if !declared[path] || !slices.Contains(CredentialPaths, filepath.FromSlash(path)) {
			t.Errorf("%s is not both listed and declared by a catalog row", path)
		}
	}
}

// TestCredentialTableFollowsRelocationVariables checks one variable of each
// shape: HOME replaced, a directory, a subdirectory below the value, a file
// renamed, a file named whole, and a database whose directory is hidden.
func TestCredentialTableFollowsRelocationVariables(t *testing.T) {
	hidden := locationsUnder(t, "",
		"FACTORY_HOME_OVERRIDE=x/factory", "CLAUDE_CONFIG_DIR=x/claude", "GOOSE_PATH_ROOT=x/goose",
		"KODE_CONFIG_DIR=x/kode", "ZCODE_CREDENTIALS_FILE=x/zcode.json", "KILO_DB=x/kilo/k.db")
	wantHidden(t, hidden, true,
		"x/factory/.factory/auth.v2.keyring", "x/factory/.factory/prem-auth", "x/factory/.factory/config.json",
		"x/claude/.credentials.json", "x/claude/.claude.json", "x/goose/config/secrets.yaml",
		"x/kode/config.json", "x/zcode.json", "x/kilo")
}

// TestCredentialTableLeavesTheReviewerItsOwnLogins proves a review launch
// reads its own row's logins and no other row's, relocated or not.
func TestCredentialTableLeavesTheReviewerItsOwnLogins(t *testing.T) {
	hidden := locationsUnder(t, "droid", "FACTORY_HOME_OVERRIDE=x/factory", "CLAUDE_CONFIG_DIR=x/claude")
	wantHidden(t, hidden, false, "h/.factory/auth.v2.file", "h/.factory/prem-auth",
		"x/factory/.factory/auth.v2.file")
	wantHidden(t, hidden, true, "h/.claude.json", "x/claude/.claude.json", "h/.cline/data/secrets.json",
		"h/.codex/auth.json", "h/.ssh")
}

// TestCredentialTableKeepsListedLoginsFromTheReviewer proves the exception
// never opens what CredentialPaths lists, nor anything of a row that signs in
// from a copy.
func TestCredentialTableKeepsListedLoginsFromTheReviewer(t *testing.T) {
	for reviewer, files := range map[string][]string{
		"gemini":   {"h/.gemini/oauth_creds.json"},
		"claude":   {"h/.claude/.credentials.json"},
		"codex":    {"h/.codex/auth.json", "h/.codex/.credentials.json", "h/.codex/secrets", "h/.codex/.env"},
		"opencode": {"h/.local/share/opencode", "h/.local/share/opencode/auth.json"},
		"pi":       {"h/.pi/agent/auth.json"},
	} {
		hidden := locationsUnder(t, reviewer)
		wantHidden(t, hidden, true, files...)
	}
}

// TestCredentialTableSharedLoginStaysTheReviewers proves a file two rows
// declare stays readable to either of them, and to no third.
func TestCredentialTableSharedLoginStaysTheReviewers(t *testing.T) {
	for reviewer, want := range map[string]bool{"gemini": false, "qwen": false, "droid": true} {
		hidden := locationsUnder(t, reviewer)
		wantHidden(t, hidden, want, "h/.env")
	}
}
