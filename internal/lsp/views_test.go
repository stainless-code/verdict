package lsp

import (
	"encoding/json"
	"strings"
	"testing"
)

// listCommand runs one executeCommand in a fresh read-only session over root:
// the list commands read, so --read-only keeps them.
func listCommand(t *testing.T, root, name string, argument any) wireFrame {
	t.Helper()
	cfg := newConfig(root)
	cfg.ReadOnly, cfg.NoWatch = true, true
	s := startSession(t, cfg)
	s.initialize(1, nil)
	s.notify(methodInitialized, map[string]any{})
	params := map[string]any{"command": name}
	if argument != nil {
		params["arguments"] = []any{argument}
	}
	s.request(2, methodExecuteCommand, params)
	_, resp := s.awaitResponse(2)
	finishOK(t, s, 3)
	return resp
}

type listedData struct {
	FetchedAt string          `json:"fetched_at"`
	Selected  json.RawMessage `json:"selected"`
	Files     json.RawMessage `json:"files"`
	Threads   json.RawMessage `json:"threads"`
	Rows      []listedRow     `json:"rows"`
}

type listedRow struct {
	Root   string `json:"root"`
	Bundle string `json:"bundle"`
	Open   int    `json:"open"`
}

// listData is a list command's envelope data.
func listData(t *testing.T, resp *wireFrame) listedData {
	t.Helper()
	if resp.Error != nil {
		t.Fatalf("command failed: %s", resp.raw)
	}
	var envelope struct {
		Verb string     `json:"verb"`
		Data listedData `json:"data"`
	}
	if err := json.Unmarshal(resp.Result, &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Verb != "lsp" {
		t.Fatalf("verb = %q; want lsp", envelope.Verb)
	}
	return envelope.Data
}

// rootID is the served identity of the one root, read from the listing.
func rootID(t *testing.T, root string) string {
	t.Helper()
	resp := listCommand(t, root, CommandBundles, nil)
	rows := listData(t, &resp).Rows
	if len(rows) == 0 {
		t.Fatalf("no bundle rows: %s", resp.raw)
	}
	return rows[0].Root
}

func TestBundlesCommandListsAndNamesThePublishedBundle(t *testing.T) {
	t.Parallel()
	resp := listCommand(t, fixtureRoot(t), CommandBundles, nil)
	data := listData(t, &resp)
	if got := string(data.Selected); !strings.Contains(got, `"bundle":"local-1"`) {
		t.Fatalf("selected = %s; want local-1", got)
	}
	if len(data.Rows) != 1 || data.Rows[0].Bundle != "local-1" || data.Rows[0].Open != 2 {
		t.Fatalf("rows = %+v; want local-1 with 2 open", data.Rows)
	}
}

// listedPaths checks each file's uri against its path and joins the paths.
func listedPaths(t *testing.T, root string, files json.RawMessage) string {
	t.Helper()
	var listed []struct {
		Path string `json:"path"`
		URI  string `json:"uri"`
	}
	if err := json.Unmarshal(files, &listed); err != nil {
		t.Fatal(err)
	}
	paths := make([]string, 0, len(listed))
	for _, file := range listed {
		paths = append(paths, file.Path)
		if file.URI != fileURI(root, file.Path) {
			t.Errorf("uri = %q; want %q", file.URI, fileURI(root, file.Path))
		}
	}
	return strings.Join(paths, ",")
}

// TestFindingsCommandFilters pins the grouping and both filters: a file with
// no matching finding is absent, and triaged is every status but open.
func TestFindingsCommandFilters(t *testing.T) {
	t.Parallel()
	root := checkout(t)
	writeBundle(t, root, "local-1",
		findingJSON(sigCrit, "open", "critical", "notes.txt", 2),
		findingJSON(sigImp, "wont-fix", "important", "other.go", 4),
	)
	id := rootID(t, root)
	for name, tc := range map[string]struct {
		argument map[string]any
		paths    string
	}{
		"all":      {argument: map[string]any{}, paths: "notes.txt,other.go"},
		"open":     {argument: map[string]any{"state": "open"}, paths: "notes.txt"},
		"triaged":  {argument: map[string]any{"state": "triaged"}, paths: "other.go"},
		"severity": {argument: map[string]any{"severity": []string{"important"}}, paths: "other.go"},
		"none":     {argument: map[string]any{"severity": []string{"informational"}}, paths: ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tc.argument["root"], tc.argument["bundle"] = id, "local-1"
			resp := listCommand(t, root, CommandFindings, tc.argument)
			if got := listedPaths(t, root, listData(t, &resp).Files); got != tc.paths {
				t.Fatalf("paths = %q; want %q\n%s", got, tc.paths, resp.raw)
			}
		})
	}
}

// TestFindingsCommandCarriesTheReportItem pins one row: the report's own
// fields, and the 0-based whole-line range of its line.
func TestFindingsCommandCarriesTheReportItem(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	resp := listCommand(t, root, CommandFindings,
		map[string]any{"root": rootID(t, root), "bundle": "local-1", "severity": []string{"critical"}})
	got := string(listData(t, &resp).Files)
	for _, want := range []string{
		`"range":{"start":{"line":1,"character":0},"end":{"line":2,"character":0}}`,
		`"sig":"` + sigCrit + `"`, `"severity":"critical"`, `"status":"open"`, `"locator":"notes.txt:2"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("files = %s; want %s", got, want)
		}
	}
}

// threadsFeed writes a feed with one open thread, one resolved, and one whose
// path leaves the root.
func threadsFeed(t *testing.T, root string) {
	t.Helper()
	thread := func(id, resolved, path string) string {
		return `{"id":"` + id + `","path":"` + path + `","line":4,"start_line":null,"side":"RIGHT","resolved":` +
			resolved + `,"outdated":false,"url":null,"author":"ana","author_kind":"human","finding_sig":null,` +
			`"kind":"review-comment","comments":[]}`
	}
	writeFile(t, root, ".verdict/state/local-1/threads.json",
		`{"schema_version":"1","provider":"github","pr":1,"head_sha":"`+headB+`","fetched_at":"2026-01-01T00:00:00Z",`+
			`"threads":[`+thread("T_open", "false", "other.go")+`,`+thread("T_done", "true", "other.go")+`,`+
			thread("T_escape", "false", "../outside")+`]}`)
}

// TestThreadsCommandListsOpenThreads pins that only unresolved threads come
// back, with their place, from the feed on disk.
func TestThreadsCommandListsOpenThreads(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	threadsFeed(t, root)
	resp := listCommand(t, root, CommandThreads, map[string]any{"root": rootID(t, root), "bundle": "local-1"})
	data := listData(t, &resp)
	var rows []struct {
		URI    *string `json:"uri"`
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	if err := json.Unmarshal(data.Threads, &rows); err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(rows))
	for _, row := range rows {
		place := "nowhere"
		if row.URI != nil {
			place = *row.URI
		}
		got = append(got, row.Thread.ID+"@"+place)
	}
	want := "T_open@" + fileURI(root, "other.go") + " T_escape@nowhere"
	if strings.Join(got, " ") != want {
		t.Errorf("threads = %q; want %q", got, want)
	}
	if data.FetchedAt != "2026-01-01T00:00:00Z" {
		t.Errorf("fetched_at = %q", data.FetchedAt)
	}
}

func TestListCommandsRefuseWhatTheyCannotRead(t *testing.T) {
	t.Parallel()
	root := fixtureRoot(t)
	id := rootID(t, root)
	served := func(member string, value any) map[string]any {
		return map[string]any{"root": id, "bundle": "local-1", member: value}
	}
	for name, tc := range map[string]struct {
		argument any
		command  string
		code     string
	}{
		"unknown member":            {command: CommandFindings, code: "bad-params", argument: served("sig", "abcd")},
		"bad state":                 {command: CommandFindings, code: "bad-params", argument: served("state", "closed")},
		"bad severity":              {command: CommandFindings, code: "bad-params", argument: served("severity", []string{"high"})},
		"threads takes no filter":   {command: CommandThreads, code: "bad-params", argument: served("state", "open")},
		"bundles takes no argument": {command: CommandBundles, code: "bad-params", argument: map[string]any{}},
		"unserved root": {
			command: CommandFindings, code: "missing-bundle",
			argument: map[string]any{"root": "elsewhere", "bundle": "local-1"},
		},
		"path as bundle": {
			command: CommandThreads, code: "bad-flags",
			argument: map[string]any{"root": id, "bundle": "../.."},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			resp := listCommand(t, root, tc.command, tc.argument)
			if resp.Error == nil || !strings.Contains(resp.raw, `"code":"`+tc.code+`"`) {
				t.Fatalf("answer = %s; want %s", resp.raw, tc.code)
			}
		})
	}
}
