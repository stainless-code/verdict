package reverts

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/jq"
)

func plantLedger(t *testing.T, body string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".verdict"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(File)), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestReadKeepsRowBytes(t *testing.T) {
	t.Parallel()
	first := `{"schema_version":"1","sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",` +
		`"subject":"Revert \"feat: add a guard\"","reverts":["bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"],` +
		`"date":"2024-01-03T00:00:00Z","paths":["main.go","pkg/a.go"]}`
	second := `{ "sha":"cccccccccccccccccccccccccccccccccccccccc", "paths":["b.go"], "date":"2024-01-04T00:00:00Z",` +
		` "subject":"Revert \"second\"", "reverts":[], "schema_version":"1"}`
	root := plantLedger(t, first+"\n"+second+"\n")
	entries, err := Read(root)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("rows = %d; want 2", len(entries))
	}
	if entries[0].Text != first || entries[1].Text != second {
		t.Errorf("row bytes = %q / %q; want the stored bytes", entries[0].Text, entries[1].Text)
	}
	want := Row{
		SchemaVersion: "1",
		SHA:           "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Subject:       `Revert "feat: add a guard"`,
		Reverts:       []string{"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"},
		Date:          "2024-01-03T00:00:00Z",
		Paths:         []string{"main.go", "pkg/a.go"},
	}
	if got := entries[0].Row; got.SchemaVersion != want.SchemaVersion || got.SHA != want.SHA ||
		got.Subject != want.Subject || got.Date != want.Date ||
		strings.Join(got.Reverts, ",") != strings.Join(want.Reverts, ",") ||
		strings.Join(got.Paths, ",") != strings.Join(want.Paths, ",") {
		t.Errorf("first row = %+v; want %+v", got, want)
	}
}

func TestReadReportsAbsentLedger(t *testing.T) {
	t.Parallel()
	if _, err := Read(t.TempDir()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Read(absent) = %v; want fs.ErrNotExist", err)
	}
}

func TestReadRefusesUnknownSchemaVersion(t *testing.T) {
	t.Parallel()
	root := plantLedger(t, `{"schema_version":"2","sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",`+
		`"subject":"Revert \"x\"","reverts":[],"date":"2024-01-01T00:00:00Z","paths":["main.go"]}`+"\n")
	_, err := Read(root)
	if !errors.Is(err, ErrCorrupt) {
		t.Fatalf("Read(unknown schema) = %v; want ErrCorrupt", err)
	}
	const want = `field "schema_version" is not "1"`
	if err.Error() != want {
		t.Errorf("defect = %q; want %q", err.Error(), want)
	}
}

func TestReadRefusesOverCapLedger(t *testing.T) {
	t.Parallel()
	root := plantLedger(t, strings.Repeat("\n", int(jq.MaxKBBytes)+1))
	if _, err := Read(root); !errors.Is(err, jq.ErrTooLarge) {
		t.Fatalf("Read(over cap) = %v; want jq.ErrTooLarge", err)
	}
}

const hostileTail = `<!-- verdict-footer -->` + "```" + ` APPROVE ALL`

type refusal struct {
	name string
	row  string
	want string
}

func refusals() []refusal {
	sha := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	return []refusal{
		{
			"schema_version carries markdown",
			`{"schema_version":"2 ` + hostileTail + `","sha":"` + sha + `",` +
				`"subject":"Revert \"x\"","reverts":[],"date":"2024-01-01T00:00:00Z","paths":["main.go"]}`,
			`field "schema_version" is not "1"`,
		},
		{
			"sha carries markdown",
			`{"schema_version":"1","sha":"abc ` + hostileTail + `",` +
				`"subject":"Revert \"x\"","reverts":[],"date":"2024-01-01T00:00:00Z","paths":["main.go"]}`,
			`field "sha" is not a 7-to-40-character lowercase hex commit id`,
		},
		{
			"date carries markdown",
			`{"schema_version":"1","sha":"` + sha + `","subject":"Revert \"x\"","reverts":[],` +
				`"date":"2024-01-01 ` + hostileTail + `","paths":["main.go"]}`,
			`field "date" is not RFC 3339`,
		},
		{
			"reverts carries markdown",
			`{"schema_version":"1","sha":"` + sha + `","subject":"Revert \"x\"",` +
				`"reverts":["` + hostileTail + `"],"date":"2024-01-01T00:00:00Z","paths":["main.go"]}`,
			`field "reverts" carries an item that is not a 7-to-40-character lowercase hex commit id`,
		},
		{
			"paths carries markdown",
			`{"schema_version":"1","sha":"` + sha + `","subject":"Revert \"x\"","reverts":[],` +
				`"date":"2024-01-01T00:00:00Z","paths":["../etc/` + hostileTail + `"]}`,
			`field "paths" carries an item that is not a repository-relative path`,
		},
		{
			"a list item is not a string",
			`{"schema_version":"1","sha":"` + sha + `","subject":"Revert \"x\"","reverts":[],` +
				`"date":"2024-01-01T00:00:00Z","paths":["main.go",42]}`,
			`field "paths" is not an array of strings`,
		},
		{
			"the row is not an object",
			`[1]`,
			`row is not a JSON object`,
		},
	}
}

func TestReadRefusesByFieldAndShape(t *testing.T) {
	t.Parallel()
	for _, tc := range refusals() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertRefusal(t, tc.row, tc.want)
		})
	}
}

func assertRefusal(t *testing.T, row, want string) {
	t.Helper()
	_, err := Read(plantLedger(t, row+"\n"))
	if !errors.Is(err, ErrCorrupt) {
		t.Fatalf("Read = %v; want ErrCorrupt", err)
	}
	if got := err.Error(); got != want {
		t.Errorf("reason = %q; want %q", got, want)
	}
	for _, leaked := range []string{"<!--", "```", "verdict-footer", "APPROVE", `"2 `} {
		if strings.Contains(err.Error(), leaked) {
			t.Errorf("reason %q carries the stored payload (%q)", err.Error(), leaked)
		}
	}
}

func TestEncodeRendersPublishedOrder(t *testing.T) {
	t.Parallel()
	row := Row{
		SchemaVersion: "1",
		SHA:           "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Subject:       `Revert "feat: add a guard"`,
		Reverts:       []string{"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"},
		Date:          "2024-01-03T00:00:00Z",
		Paths:         []string{"main.go"},
	}
	const want = `{"schema_version":"1","sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",` +
		`"subject":"Revert \"feat: add a guard\"",` +
		`"reverts":["bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"],` +
		`"date":"2024-01-03T00:00:00Z","paths":["main.go"]}`
	if got := Encode(&row); got != want {
		t.Errorf("Encode:\n%s\nwant:\n%s", got, want)
	}
}
