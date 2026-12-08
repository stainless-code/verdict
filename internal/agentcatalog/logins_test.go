package agentcatalog

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// TestEveryRowDeclaresItsLogins fails a row that says nothing about where it
// keeps credentials: the sandbox hides only what a row declares.
func TestEveryRowDeclaresItsLogins(t *testing.T) {
	t.Parallel()
	var none, unverified []string
	rows := All()
	for i := range rows {
		name, logins := rows[i].Name, declaration(&rows[i])
		if said := ways(logins); said != 1 {
			t.Errorf("%s declares %d of Files, None, and Unverified; want exactly one", name, said)
		}
		switch {
		case logins.None != "":
			none = append(none, name)
		case logins.Unverified != "":
			unverified = append(unverified, name)
		default:
			checkLoginPaths(t, name, logins)
		}
	}
	// Pinned, so a new row cannot take the way out unnoticed.
	slices.Sort(unverified)
	if want := []string{"rovodev", "windsurf"}; !slices.Equal(unverified, want) {
		t.Errorf("rows with unverified logins = %v, want %v", unverified, want)
	}
	if want := []string{"agents"}; !slices.Equal(none, want) {
		t.Errorf("rows with no login file = %v, want %v", none, want)
	}
}

// declaration is the row's, empty for a row with none.
func declaration(row *Agent) *Logins {
	if row.Logins == nil {
		return new(Logins)
	}
	return row.Logins
}

// ways counts what a declaration says.
func ways(logins *Logins) int {
	said := 0
	for _, set := range []bool{len(logins.Files) > 0, logins.None != "", logins.Unverified != ""} {
		if set {
			said++
		}
	}
	return said
}

func checkLoginPaths(t *testing.T, name string, logins *Logins) {
	t.Helper()
	if !strings.HasPrefix(logins.Citation, "https://") {
		t.Errorf("%s cites nothing for its logins", name)
	}
	for _, file := range logins.Files {
		if why := StatePathShape(file); why != "" {
			t.Errorf("%s's login %q %s", name, file, why)
		}
	}
	for _, moved := range logins.Moved {
		if !movesSomething(moved, logins.Files) {
			t.Errorf("%s's variable %q moves nothing below %q", name, moved.Name, moved.Root)
		}
	}
}

// movesSomething reports a named variable with a login at or below its root,
// or one naming a database.
func movesSomething(moved LoginVar, files []string) bool {
	below := func(file string) bool {
		return moved.Root == "" || file == moved.Root || strings.HasPrefix(file, moved.Root+"/")
	}
	return moved.Name != "" && (moved.Database || slices.ContainsFunc(files, below))
}

// TestManualListsEveryLoginFile keeps the manual's table of hidden agent
// logins equal to what the rows declare.
func TestManualListsEveryLoginFile(t *testing.T) {
	t.Parallel()
	listed, want := manualLogins(t), declaredLoginCells()
	for name, cells := range want {
		if listed[name] != cells {
			t.Errorf("the manual's row for %s is %q, want %q", name, listed[name], cells)
		}
	}
	if len(listed) != len(want) {
		t.Errorf("the table has %d rows, want %d", len(listed), len(want))
	}
}

// manualLogins is each row of the manual's table, by agent.
func manualLogins(t *testing.T) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "manual.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, section, found := strings.Cut(string(raw), "\n#### Agent login files\n")
	if !found {
		t.Fatal("the manual lacks the Agent login files section")
	}
	section, _, _ = strings.Cut(section, "\n#### ")
	listed := map[string]string{}
	row := regexp.MustCompile("(?m)^\\| `([a-z]+)` +\\|([^|]*)\\|([^|]*)\\|$")
	for _, m := range row.FindAllStringSubmatch(section, -1) {
		listed[m[1]] = loginCells(quoted(m[2]), quoted(m[3]))
	}
	return listed
}

// declaredLoginCells is the table the catalog declares, by agent.
func declaredLoginCells() map[string]string {
	want := map[string]string{}
	rows := All()
	for i := range rows {
		logins := declaration(&rows[i])
		if len(logins.Files) == 0 {
			continue
		}
		var vars []string
		for _, moved := range logins.Moved {
			vars = append(vars, moved.Name)
		}
		// A row lists a variable once for each root it moves, side by side.
		want[rows[i].Name] = loginCells(logins.Files, slices.Compact(vars))
	}
	return want
}

func loginCells(files, vars []string) string {
	return strings.Join(files, ", ") + " / " + strings.Join(vars, ", ")
}

// quoted is the code spans of one table cell.
func quoted(cell string) []string {
	var out []string
	for _, m := range regexp.MustCompile("`([^`]+)`").FindAllStringSubmatch(cell, -1) {
		out = append(out, m[1])
	}
	return out
}
