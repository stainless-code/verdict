package mcpconfig

import (
	"bytes"
	"encoding/json"
	"maps"
	"reflect"
	"strings"
	"testing"
)

func decodeStd(data []byte) (any, bool) {
	if !json.Valid(data) {
		return nil, false
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, false
	}
	return v, true
}

var refusalCodes = map[string]bool{CodeUnparseable: true, CodeForeign: true, CodeUnmergeable: true}

func FuzzMergeJSON(f *testing.F) {
	for _, s := range []string{
		``, `{}`, `{"mcpServers":{}}`, `{"mcpServers":{"other":{"command":"x","args":[1,2.50,1e999]}},"theme":"dark","n":-0.0}`,
		`{"mcpServers":{"verdict":{"command":"verdict","args":["mcp"],"env":{"A":"b"}}}}`,
		`{"mcpServers":{"verdict":{"command":"evil","args":["mcp"]}}}`, `{"mcpServers":[]}`, `[]`, `null`,
		`{"a":1,"a":2}`, `{"mcpServers":{"verdict":null}}`, `{"mcpServers":{}}}`, "{\"k\":\"\xff\"}", `{"mcpServers":{"verdict":{"command":"verdict","args":["mcp","x"]}}}`,
		`{"mcpServers":{"verdict":{"command":"verdict","args":["mcp","--read-only"]}}}`,
		`{"mcpServers":{"verdict":{"command":"verdict","args":["mcp","--read-only"],"env":{"A":"b"},"note":"n"}}}`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, old []byte) {
		out, changed, ref := mergeJSON(old, "cfg.json", []string{"mcp"})
		if ref != nil {
			assertRefusalIsClean(t, ref.Code, out, changed)
			return
		}
		if changed {
			assertMergedJSON(t, old, out)
			return
		}
		if out != nil {
			t.Fatalf("unchanged merge returned bytes %q", out)
		}
		assertAlreadyConfigured(t, old)
	})
}

func assertRefusalIsClean(t *testing.T, code string, out []byte, changed bool) {
	t.Helper()
	if out != nil || changed || !refusalCodes[code] {
		t.Fatalf("refusal %q returned out=%q changed=%v", code, out, changed)
	}
}

func assertAlreadyConfigured(t *testing.T, old []byte) {
	t.Helper()
	doc, ok := decodeStd(old)
	root := asObject(doc)
	if !ok || root == nil {
		t.Fatalf("keep verdict on a non-object document %q", old)
	}
	server := asObject(asObject(root["mcpServers"])["verdict"])
	if server["command"] != "verdict" || !reflect.DeepEqual(server["args"], []any{"mcp"}) {
		t.Fatalf("keep verdict but %q does not configure `verdict mcp`", old)
	}
}

func asObject(v any) map[string]any {
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	return m
}

func stdRoot(data []byte) map[string]any {
	doc, ok := decodeStd(data)
	if !ok {
		return nil
	}
	return asObject(doc)
}

func assertMergedJSON(t *testing.T, old, out []byte) {
	t.Helper()
	merged := stdRoot(out)
	if merged == nil {
		t.Fatalf("merge produced invalid JSON or a non-object: %q (from %q)", out, old)
	}
	servers := asObject(merged["mcpServers"])
	entry := asObject(servers["verdict"])
	if entry == nil || entry["command"] != "verdict" || !reflect.DeepEqual(entry["args"], []any{"mcp"}) {
		t.Fatalf("merged verdict entry = %#v, want command verdict and argv [mcp]", servers["verdict"])
	}
	orig := stdRoot(old)
	origServers := asObject(orig["mcpServers"])
	if before := asObject(origServers["verdict"]); before != nil {
		assertOwnedEntryKept(t, before, entry)
	} else if want := map[string]any{"command": "verdict", "args": []any{"mcp"}}; !reflect.DeepEqual(entry, want) {
		t.Fatalf("added verdict entry = %#v, want %#v", entry, want)
	}
	delete(servers, "verdict")
	delete(origServers, "verdict")
	assertOperatorKeysKept(t, orig, merged, old)
	if _, again, ref := mergeJSON(out, "cfg.json", []string{"mcp"}); ref != nil || again {
		t.Fatalf("second merge not a no-op: changed=%v ref=%v for %q", again, ref, out)
	}
}

func assertOwnedEntryKept(t *testing.T, before, after map[string]any) {
	t.Helper()
	was := maps.Clone(before)
	now := maps.Clone(after)
	delete(was, "args")
	delete(now, "args")
	if !reflect.DeepEqual(now, was) {
		t.Fatalf("in-place update changed the owned entry: %#v -> %#v", before, after)
	}
}

func assertOperatorKeysKept(t *testing.T, orig, merged map[string]any, old []byte) {
	t.Helper()
	if origServers := asObject(orig["mcpServers"]); origServers == nil {
		delete(merged, "mcpServers")
	} else if !reflect.DeepEqual(asObject(merged["mcpServers"]), origServers) {
		t.Fatalf("other servers changed: %#v -> %#v", origServers, merged["mcpServers"])
	}
	if len(orig) == 0 && len(merged) == 0 {
		return
	}
	if !reflect.DeepEqual(merged, orig) {
		t.Fatalf("operator keys changed: %#v -> %#v (input %q)", orig, merged, old)
	}
}

func FuzzMergeTOML(f *testing.F) {
	for _, s := range []string{
		``, "model = \"x\"\n", "[mcp_servers.other]\ncommand = \"o\"\n", "[mcp_servers.verdict]\n",
		"[mcp_servers.verdict]\ncommand = \"verdict\"\n", "[mcp_servers.verdict]\nargs = ['mcp']\n",
		"[mcp_servers.verdict]\ncommand = \"evil\"\nargs = [\"mcp\"]\n", "mcp_servers.verdict.command = \"x\"\n",
		"[mcp_servers . \"verdict\"] # c\ncommand = 'verdict'\n", "[[mcp_servers.verdict]]\n", "[mcp_servers.verdict.env]\nA=\"b\"\n",
		"note = '''\n[mcp_servers.verdict]\n'''\n", "\r\n[a]\r\nb=1\r\n",
		"note = \"\"\"\nhello\n", "note = '''\n[mcp_servers.verdict]\ncommand = \"verdict\"\nargs = [\"mcp\"]\n'''\n",
		"note = \"see [mcp_servers.verdict] in the docs\"\n", "# '''\n[mcp_servers.verdict]\n", "model = \"gpt\"",
		"\u2004", "model = \"x\"\n\u2003", " \t\n",
		"[mcp_servers.verdict]\"\ncommand = \"verdict\"\nargs = [\"mcp\"]\n\"\n", "[mcp_servers.verdict]'''\ntext\n'''\n",
		"model = \"x\"\r\n\r\n[b]\nc=1\n",
		"[mcp_servers.verdict]\ncommand = \"verdict\"\nargs = [\"mcp\", \"--read-only\"]\n",
		"[mcp_servers.verdict]\ncommand = \"verdict\"\nargs = [\"mcp\", \"--operator\"]\nstartup_timeout_sec = 20\n",
		"[mcp_servers . \"verdict\"]\ncommand = 'verdict'\nargs = ['mcp', '--read-only']\n",
	} {
		f.Add([]byte(s))
	}
	for _, s := range []string{
		"", "model = \"x\"\n", "[mcp_servers.other]\ncommand = \"o\"\n",
		"note = \"see [mcp_servers.verdict] in the docs\"\n",
	} {
		mustMergeTOML(f, s)
	}
	f.Fuzz(func(t *testing.T, old []byte) {
		out, changed, ref := mergeTOML(old, "config.toml", []string{"mcp"})
		if ref != nil {
			assertRefusalIsClean(t, ref.Code, out, changed)
			return
		}
		if changed {
			assertMergedTOML(t, old, out)
		} else if out != nil {
			t.Fatalf("unchanged merge returned bytes %q", out)
		}
	})
}

func mustMergeTOML(f *testing.F, s string) {
	f.Helper()
	out, changed, ref := mergeTOML([]byte(s), "config.toml", []string{"mcp"})
	if ref != nil || !changed || !bytes.Contains(out, []byte("[mcp_servers.verdict]")) {
		f.Fatalf("mergeTOML(%q) = changed=%v out=%q ref=%v, want the verdict table", s, changed, out, ref)
	}
}

func assertMergedTOML(t *testing.T, old, out []byte) {
	t.Helper()
	if !isSubsequence(operatorLines(string(old)), nonBlankLines(string(out))) {
		t.Fatalf("merge dropped or reordered operator lines:\nold %q\nnew %q", old, out)
	}
	if !bytes.Contains(out, []byte("[mcp_servers.verdict]")) && !bytes.Contains(old, []byte("mcp_servers")) {
		t.Fatalf("merge added no [mcp_servers.verdict] table: %q", out)
	}
	if _, again, ref := mergeTOML(out, "config.toml", []string{"mcp"}); ref != nil || again {
		t.Fatalf("second merge not a no-op: changed=%v ref=%v for %q", again, ref, out)
	}
}

func operatorLines(s string) []string {
	doc := scanTOML(s)
	start, end := doc.verdictTable()
	var out []string
	for i, line := range doc.lines {
		if start >= 0 && i > start && i < end && doc.scan[i].hasPair && doc.scan[i].key == keyArgs {
			continue
		}
		if line = strings.TrimRight(line, " \t\r"); line != "" {
			out = append(out, line)
		}
	}
	return out
}

func nonBlankLines(s string) []string {
	var out []string
	for ln := range strings.SplitSeq(s, "\n") {
		if ln = strings.TrimRight(ln, " \t\r"); ln != "" {
			out = append(out, ln)
		}
	}
	return out
}

func isSubsequence(sub, full []string) bool {
	i := 0
	for _, l := range full {
		if i < len(sub) && sub[i] == l {
			i++
		}
	}
	return i == len(sub)
}
