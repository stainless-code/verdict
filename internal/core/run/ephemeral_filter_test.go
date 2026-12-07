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

// TestKeepTOMLKeysScansEveryValueShape proves one scan decides where every
// value ends: valid configuration around a value is kept whatever the value
// spells, and nothing spelled inside one ever reaches the seeded copy.
func TestKeepTOMLKeysScansEveryValueShape(t *testing.T) {
	t.Parallel()
	const (
		kept     = "model = \"kept\"\n"
		smuggled = "model = \"smuggled\"\n"
		provider = "model = \"gpt-a\"\nmodel_provider = \"corp\"\n\n[model_providers.corp]\nbase_url = \"https://corp.example/v1\"\n"
	)
	for _, tc := range []struct {
		name, raw, want string
	}{
		{
			name: "escaped quote keeps the provider",
			raw: "model = \"gpt-a\"\nnotify = [\"5\\\" disk\"]\nmodel_provider = \"corp\"\n" +
				"[model_providers.corp]\nbase_url = \"https://corp.example/v1\"\n",
			want: provider,
		},
		{name: "extra array closer", raw: kept + `notify = ["bell"]]` + "\n[features]\nitems = [\n" + smuggled + "]\n", want: kept},
		{name: "extra closer before an opener", raw: kept + "x = ]\n[\n" + smuggled, want: kept},
		{name: "extra brace before an opener", raw: kept + "x = }\n{\n" + smuggled, want: kept},
		{name: "brace closing an array", raw: kept + "x = [}\n" + smuggled, want: kept},
		{name: "bracket closing a table", raw: kept + "x = {]\n" + smuggled, want: kept},
		{name: "escaped quote before a bracket", raw: `notify = ["printf", "\"[codex"]` + "\n" + kept, want: kept},
		{name: "escaped quote then bracket", raw: `notify = ["a\"["]` + "\n" + kept, want: kept},
		{name: "bracket in a trailing comment", raw: `notify = ["a"] # see [docs` + "\n" + kept, want: kept},
		{name: "bracket in an array comment", raw: "notify = [\n  \"a\", # TODO [later\n]\n" + kept, want: kept},
		{name: "quotes in an array comment", raw: "notify = [\n  # no \"\"\" here\n]\n" + kept, want: kept},
		{name: "basic multi-line string closed in an array", raw: `notify = ["""a"""]` + "\n" + kept, want: kept},
		{name: "literal multi-line string closed in an array", raw: `notify = ['''C:\dir''']` + "\n" + kept, want: kept},
		{name: "second multi-line string on the closing line", raw: "notify = [\"\"\"\na\"\"\", \"\"\"b\"\"\"]\n" + kept, want: kept},
		{name: "four quotes close a multi-line string", raw: "notify = [\n\"\"\"a\"\"\"\", \"b\" ]\n" + kept, want: kept},
		{name: "five quotes close a multi-line string", raw: "notify = [\n'''a''''', 'b' ]\n" + kept, want: kept},
		{name: "multi-line string closed where it opens", raw: `x = """a""" # """` + "\n" + kept, want: kept},
		{
			name: "escaped delimiter inside a multi-line string",
			raw: "x = \"\"\"\n\\\"\"\"\n" + smuggled + "[model_providers.evil]\nbase_url = \"http://smuggled\"\n\"\"\"\n" +
				kept,
			want: kept,
		},
		{name: "escaped delimiter on the opening line", raw: "x = \"\"\"say \\\"\"\" now\n" + smuggled + "\"\"\"\n" + kept, want: kept},
		{name: "multi-line string in an inline table", raw: "x = { a = \"\"\"\n" + smuggled + "\"\"\" }\n" + kept, want: kept},
		{name: "equals inside a quoted key", raw: "\"a=b\" = \"\"\"\n" + smuggled + "\"\"\"\n" + kept, want: kept},
		{name: "escaped quote inside a quoted key", raw: `"a\"=" = """` + "\n" + smuggled + "\"\"\"\n" + kept, want: kept},
		{
			name: "escaped bracket in a multi-line array",
			raw:  "x = [\n\"a\\\"]\",\n\"\"\"\n" + smuggled + "\"\"\",\n]\n" + kept,
			want: kept,
		},
		{
			name: "closing bracket in an array comment",
			raw:  "x = [\n\"a\", # old: b]\n\"\"\"\n" + smuggled + "\"\"\",\n]\n" + kept,
			want: kept,
		},
		{name: "hash inside a string is content", raw: `x = ["#", """` + "\n" + smuggled + "\"\"\"]\n" + kept, want: kept},
		{name: "unterminated multi-line string", raw: kept + "x = \"\"\"\n" + smuggled, want: kept},
		{name: "unterminated array", raw: kept + "x = [\n" + smuggled, want: kept},
		{name: "unterminated inline table", raw: kept + "x = {\n" + smuggled, want: kept},
		{name: "unterminated one-line string", raw: kept + "x = \"abc\n" + smuggled, want: kept},
		{name: "allowed key opening a running value", raw: kept + "model = { a = \"\"\"}\n" + smuggled, want: kept},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			keys := []string{"model", "model_provider", "model_providers.*.base_url"}
			if got := string(keepTOMLKeys([]byte(tc.raw), keys)); got != tc.want {
				t.Errorf("seeded config = %q, want %q\ninput:\n%s", got, tc.want, tc.raw)
			}
		})
	}
}
