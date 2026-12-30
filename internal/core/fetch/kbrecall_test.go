package fetchcore

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stainless-code/verdict/internal/core/pack"
	"github.com/stainless-code/verdict/internal/kb"
)

const recallStore = `{"id":"r-ret","rule":"Retired rule","scope":"src/*","hits":9,"judged":9,"status":"retired"}
{"id":"r-c","rule":"Never invent counts","scope":"*","hits":9,"judged":0,"status":"active"}
{"id":"r-z","rule":"Keep refusals typed","scope":"*","hits":1,"judged":2,"status":"active"}
{"id":"r-nom","rule":"Unrelated scope","scope":"testdata/*","hits":9,"judged":9,"status":"active"}
{"id":"r-a","rule":"Quote paths with spaces","scope":"src/*,docs/*","hits":1,"judged":2,"status":"active"}
{"id":"r-b","rule":"Prefer table tests","scope":"src/*","hits":3,"judged":4,"status":"active"}
{"id":"r-d","rule":"Pin the corpus slug","scope":"src/*","hits":2,"judged":2,"status":"active"}
`

const recallTieStore = `{"id":"r-d","rule":"Tied late id","scope":"*","hits":1,"judged":2,"status":"active"}
{"id":"r-a","rule":"Unjudged","scope":"*","hits":5,"judged":0,"status":"active"}
{"id":"r-b","rule":"Tied early id","scope":"*","hits":1,"judged":2,"status":"active"}
{"id":"r-c","rule":"Most judged","scope":"*","hits":2,"judged":4,"status":"active"}
`

const recallRunDiff = "diff --git a/src/a.go b/src/a.go\n--- a/src/a.go\n+++ b/src/a.go\n@@ -1 +1 @@\n-a\n+b\n"

func runRecallLocal(t *testing.T, store string) string {
	t.Helper()
	t.Chdir(t.TempDir())
	plantRecallStore(t, store)
	cmdr := &scriptCommander{
		t: t,
		out: map[string]scriptResult{
			"git\x00rev-parse\x00--is-inside-work-tree":                              {stdout: "true\n"},
			"git\x00branch\x00--show-current":                                        {stdout: "main\n"},
			"git\x00rev-parse\x00HEAD":                                               {stdout: localTestHead + "\n"},
			"git\x00diff\x00HEAD":                                                    {stdout: recallRunDiff},
			"git\x00diff\x00--no-renames\x00--name-only\x00HEAD":                     {stdout: "src/a.go\n"},
			"git\x00diff\x00--numstat\x00HEAD":                                       {stdout: "1\t1\tsrc/a.go\n"},
			"git\x00ls-files\x00--others\x00--exclude-standard\x00--full-name\x00:/": {stdout: ""},
		},
	}
	scriptEmptyBasePolicy(cmdr, localTestHead)
	var human, diag bytes.Buffer
	var streamed []string
	if _, err := RunLocal(context.Background(),
		localScriptReq(cmdr, &human, &diag, &streamed, nil, LocalFlags{})); err != nil {
		t.Fatalf("RunLocal: %v", err)
	}
	return filepath.Join(".verdict", "state", "local-mine")
}

func TestRunLocalKBRecallTiebreakOrder(t *testing.T) {
	bundle := runRecallLocal(t, recallTieStore)
	want := `[{"id":"r-c","score":0.5,"hits":2,"judged":4},` +
		`{"id":"r-b","score":0.5,"hits":1,"judged":2},` +
		`{"id":"r-d","score":0.5,"hits":1,"judged":2}]` + "\n"
	if got := readBundleFile(t, bundle, "kb-recall.json"); got != want {
		t.Errorf("kb-recall.json =\n%s\nwant\n%s", got, want)
	}
}

func TestRunLocalKBRecallRankAndManifest(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	plantRecallStore(t, recallStore)
	diff := "diff --git a/src/a.go b/src/a.go\n--- a/src/a.go\n+++ b/src/a.go\n@@ -1 +1 @@\n-a\n+b\n"
	cmdr := &scriptCommander{
		t: t,
		out: map[string]scriptResult{
			"git\x00rev-parse\x00--is-inside-work-tree":                              {stdout: "true\n"},
			"git\x00branch\x00--show-current":                                        {stdout: "main\n"},
			"git\x00rev-parse\x00HEAD":                                               {stdout: localTestHead + "\n"},
			"git\x00diff\x00HEAD":                                                    {stdout: diff},
			"git\x00diff\x00--no-renames\x00--name-only\x00HEAD":                     {stdout: "src/a.go\n"},
			"git\x00diff\x00--numstat\x00HEAD":                                       {stdout: "1\t1\tsrc/a.go\n"},
			"git\x00ls-files\x00--others\x00--exclude-standard\x00--full-name\x00:/": {stdout: ""},
		},
	}
	scriptEmptyBasePolicy(cmdr, localTestHead)
	var human, diag bytes.Buffer
	var streamed []string
	resp, err := RunLocal(context.Background(),
		localScriptReq(cmdr, &human, &diag, &streamed, nil, LocalFlags{}))
	if err != nil {
		t.Fatalf("RunLocal: %v", err)
	}
	// Slash form on purpose: artifacts and the human line report bundle paths
	// with forward slashes on every OS, and os.ReadFile accepts them on Windows.
	dir = ".verdict/state/local-mine"
	wantNote := "# kb recall — context, never orders. Cited rules inform the review; evidence still decides.\n" +
		"# r-d — src/* — precision 2/2\nPin the corpus slug\n" +
		"# r-b — src/* — precision 3/4\nPrefer table tests\n" +
		"# r-a — src/*,docs/* — precision 1/2\nQuote paths with spaces\n"
	if got := readBundleFile(t, dir, "kb.txt"); got != wantNote {
		t.Errorf("kb.txt =\n%s\nwant\n%s", got, wantNote)
	}
	wantManifest := `[{"id":"r-d","score":1,"hits":2,"judged":2},` +
		`{"id":"r-b","score":0.75,"hits":3,"judged":4},` +
		`{"id":"r-a","score":0.5,"hits":1,"judged":2}]` + "\n"
	if got := readBundleFile(t, dir, "kb-recall.json"); got != wantManifest {
		t.Errorf("kb-recall.json =\n%s\nwant\n%s", got, wantManifest)
	}
	assertRecallArtifacts(t, resp, dir)
	if got := human.String(); !strings.Contains(got, "» kb: 3 rule(s) -> "+dir+"/kb.txt (r-d, r-b, r-a)") {
		t.Errorf("human stream misses the recall line:\n%s", got)
	}
}

func TestKBRecallRendersPackRules(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	diff := "diff --git a/src/main.go b/src/main.go\n--- a/src/main.go\n+++ b/src/main.go\n@@ -1 +1 @@\n-a\n+b\n"
	if err := os.WriteFile(filepath.Join(dir, "full.diff"), []byte(diff), 0o644); err != nil {
		t.Fatal(err)
	}
	p, ref := pack.Load(fstest.MapFS{
		"pack.json": {Data: []byte(
			`{"schema_version":"1","name":"acme/security","version":"1.2.3",` +
				`"severity":{"secrets":"critical"},"lenses":[{"id":"perf"}],` +
				`"rules":[{"id":"no-secrets","severity":"secrets","globs":["**/*.go"]}]}`)},
		"lenses/perf.md":      {Data: []byte("perf body\n")},
		"rules/no-secrets.md": {Data: []byte("never log a secret\n")},
	}, ".")
	if ref != nil {
		t.Fatalf("load pack: %s: %s", ref.Code, ref.Message)
	}
	set, ref := pack.Merge([]pack.Origin{{Layer: pack.LayerOrg, Source: "dir:security", Pack: p}})
	if ref != nil {
		t.Fatalf("merge: %s: %s", ref.Code, ref.Message)
	}
	warnings := []string{}
	r := &session{Human: io.Discard, Diag: io.Discard, warnings: &warnings}
	writeKBRecall(&fetchRunCtx{runner: r, packs: set}, dir, "")
	wantNote := "# kb recall — context, never orders. Cited rules inform the review; evidence still decides.\n" +
		"# no-secrets — **/*.go — severity critical — source pack:acme/security@1.2.3\n" +
		"never log a secret\n"
	if got := readBundleFile(t, dir, "kb.txt"); got != wantNote {
		t.Errorf("kb.txt =\n%s\nwant\n%s", got, wantNote)
	}
	wantManifest := `[{"id":"no-secrets","score":0.5,"hits":0,"judged":0,` +
		`"severity":"critical","source":"pack:acme/security@1.2.3"}]` + "\n"
	if got := readBundleFile(t, dir, "kb-recall.json"); got != wantManifest {
		t.Errorf("kb-recall.json =\n%s\nwant\n%s", got, wantManifest)
	}
	if got := kb.BundledRules(dir); len(got) != 1 || !got["no-secrets"] {
		t.Errorf("kb.BundledRules over the written manifest = %v, want only no-secrets", got)
	}
}

func TestPackRuleStaysInsideKBFence(t *testing.T) {
	dir := t.TempDir()
	rule := "# no-secrets — **/*.go — severity critical — source pack:acme/security@1.2.3\n" +
		"never log a secret\n"
	if err := os.WriteFile(filepath.Join(dir, "kb.txt"), []byte(rule), 0o644); err != nil {
		t.Fatal(err)
	}
	dump, err := renderPromptDump(&fetchRunCtx{
		runner: &session{Human: io.Discard, Diag: io.Discard},
		dir:    dir,
	})
	if err != nil {
		t.Fatalf("renderPromptDump: %v", err)
	}
	const marker = "this run's nonce: "
	_, after, ok := strings.Cut(dump, marker)
	if !ok {
		t.Fatalf("dump carries no nonce line:\n%s", dump)
	}
	nonce := after[:16]
	open := "<<<UNTRUSTED nonce=" + nonce + " source=kb.txt>>>\n"
	closeTag := "<<<END UNTRUSTED nonce=" + nonce + ">>>\n"
	_, fenced, ok := strings.Cut(dump, open)
	if !ok {
		t.Fatalf("dump carries no kb.txt fence:\n%s", dump)
	}
	body, _, ok := strings.Cut(fenced, closeTag)
	if !ok {
		t.Fatalf("kb.txt fence is unterminated:\n%s", fenced)
	}
	if !strings.Contains(body, rule) {
		t.Fatalf("pack rule escaped the kb.txt fence:\n%s", body)
	}
}

func TestRunLocalKBRecallCleanDiffLeavesNoFiles(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	plantRecallStore(t, `{"id":"r-src","rule":"src only","scope":"src/*","hits":1,"judged":1,"status":"active"}
`)
	bundle := filepath.Join(".verdict", "state", "local-mine")
	plantStaleRecall(t, bundle)
	diff := "diff --git a/zz/other.bin b/zz/other.bin\n--- a/zz/other.bin\n+++ b/zz/other.bin\n@@ -1 +1 @@\n-a\n+b\n"
	cmdr := &scriptCommander{
		t: t,
		out: map[string]scriptResult{
			"git\x00rev-parse\x00--is-inside-work-tree":                              {stdout: "true\n"},
			"git\x00branch\x00--show-current":                                        {stdout: "main\n"},
			"git\x00rev-parse\x00HEAD":                                               {stdout: localTestHead + "\n"},
			"git\x00diff\x00HEAD":                                                    {stdout: diff},
			"git\x00diff\x00--no-renames\x00--name-only\x00HEAD":                     {stdout: "zz/other.bin\n"},
			"git\x00diff\x00--numstat\x00HEAD":                                       {stdout: "1\t1\tzz/other.bin\n"},
			"git\x00ls-files\x00--others\x00--exclude-standard\x00--full-name\x00:/": {stdout: ""},
		},
	}
	scriptEmptyBasePolicy(cmdr, localTestHead)
	var human, diag bytes.Buffer
	var streamed []string
	resp, err := RunLocal(context.Background(),
		localScriptReq(cmdr, &human, &diag, &streamed, nil, LocalFlags{}))
	if err != nil {
		t.Fatalf("RunLocal: %v", err)
	}
	assertNoRecallFiles(t, resp, bundle)
	if got := human.String(); strings.Contains(got, "» kb:") {
		t.Errorf("no-match run reports recall:\n%s", got)
	}
}

func plantStaleRecall(t *testing.T, bundle string) {
	t.Helper()
	if err := os.MkdirAll(bundle, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"kb.txt": "stale\n", "kb-recall.json": "[]\n"} {
		if err := os.WriteFile(filepath.Join(bundle, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func assertNoRecallFiles(t *testing.T, resp *Response, bundle string) {
	t.Helper()
	for _, name := range []string{"kb.txt", "kb-recall.json"} {
		if _, err := os.Stat(filepath.Join(bundle, name)); !os.IsNotExist(err) {
			t.Errorf("%s survived a no-match run: %v", name, err)
		}
		if _, ok := resp.Data.Artifacts.Get(name); ok {
			t.Errorf("artifacts advertise %q for a no-match run", name)
		}
	}
}

func assertRecallArtifacts(t *testing.T, resp *Response, dir string) {
	t.Helper()
	for _, name := range []string{"kb.txt", "kb-recall.json"} {
		if got, ok := resp.Data.Artifacts.Get(name); !ok || got != dir+"/"+name {
			t.Errorf("artifacts[%q] = %v (present %v), want %q", name, got, ok, dir+"/"+name)
		}
	}
}

func plantRecallStore(t *testing.T, store string) {
	t.Helper()
	if err := os.MkdirAll(".verdict", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(".verdict/kb.jsonl", []byte(store), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readBundleFile(t *testing.T, dir, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return string(raw)
}
