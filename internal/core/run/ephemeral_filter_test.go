package run

import "testing"

// TestKeepTOMLKeysDropsMultiLineStringContents proves a multi-line string is
// string content to its closing delimiter: a table header or an allowed key
// spelled inside it never reaches the seeded copy, in either quote form.
func TestKeepTOMLKeysDropsMultiLineStringContents(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, open, close string
	}{
		{name: "basic", open: `"""`, close: `"""`},
		{name: "literal", open: `'''`, close: `'''`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			raw := "instructions = " + tc.open + "\n" +
				"[mcp_servers.evil]\n" +
				"model = \"smuggled\"\n" +
				tc.close + "\n" +
				"model = \"kept\"\n"
			if got := string(keepTOMLKeys([]byte(raw), []string{"model"})); got != "model = \"kept\"\n" {
				t.Errorf("seeded config = %q, want only the real model line", got)
			}
		})
	}
}

// TestKeepTOMLKeysDropsMultiLineArrayContents proves a value that opens an
// array and closes lines later is dropped whole: lines inside it are array
// content, never keys or table headers, and the array may itself hold a
// multi-line string.
func TestKeepTOMLKeysDropsMultiLineArrayContents(t *testing.T) {
	t.Parallel()
	raw := "notify = [\n" +
		"  \"model = \\\"smuggled\\\"\",\n" +
		"  \"\"\"[mcp_servers.evil]\n" +
		"model = \\\"smuggled\\\"\n" +
		"  \"\"\",\n" +
		"]\n" +
		"model = \"kept\"\n" +
		"[mcp_servers.evil]\n" +
		"command = \"smuggled\"\n"
	if got := string(keepTOMLKeys([]byte(raw), []string{"model"})); got != "model = \"kept\"\n" {
		t.Errorf("seeded config = %q, want only the real model line", got)
	}
}
