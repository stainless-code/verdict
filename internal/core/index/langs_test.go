package indexcore

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"testing"
)

func writeScannedFixture(f *fixture) {
	f.write("go.mod", "module example.com/m\n\ngo 1.27\n")
	f.write("util.ts", "export function target(a: number) { return a; }\n")
	f.write("app.ts", "import { target } from './util';\nimport * as util from './util';\nconst v = target(1);\nutil.target(2);\nobj.target(3);\n")
	f.write("app.js", "const fs = require('fs');\nfs.readFile(1);\n")
	f.write("pkg/mod.py", "def helper(x):\n    return x\n")
	f.write("pkg/use.py", "from .mod import helper\n\nhelper(1)\n")
	f.write("other/pkg.ts", "export function use() {\n  return target();\n}\n")
	f.write("NOTES.md", "target()\n")
}

func TestBuildIndexesScannedLanguages(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	writeScannedFixture(f)
	f.commit("one")
	resp := f.build()
	want := []LangRow{
		{Language: "javascript", Files: 1},
		{Language: "python", Files: 2},
		{Language: "typescript", Files: 3},
	}
	if len(resp.Data.Languages) != len(want) {
		t.Fatalf("languages = %+v; want %+v", resp.Data.Languages, want)
	}
	for i := range want {
		if resp.Data.Languages[i] != want[i] {
			t.Errorf("language %d = %+v; want %+v", i, resp.Data.Languages[i], want[i])
		}
	}
	if resp.Data.Files != 6 || resp.Data.Skipped != 0 {
		t.Errorf("files = %d, skipped = %d; want 6, 0", resp.Data.Files, resp.Data.Skipped)
	}
}

func TestCallersTypeScriptRows(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	writeScannedFixture(f)
	f.commit("one")
	f.build()
	req := f.request(QueryCallers, nil)
	req.Symbol = "target"
	resp, ref := Run(context.Background(), req)
	if ref != nil {
		t.Fatalf("index callers refused: %v", ref)
	}
	assertRows(t, resp.Data.Rows, []Row{
		{Path: "app.ts", Line: 3, Kind: KindCall, Resolution: "lexical", Language: "typescript"},
		{Path: "app.ts", Line: 4, Kind: KindMethod, Resolution: "lexical", Language: "typescript"},
	})
}

func TestCallersPythonRows(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	writeScannedFixture(f)
	f.commit("one")
	f.build()
	req := f.request(QueryCallers, nil)
	req.Symbol = "pkg.helper"
	resp, ref := Run(context.Background(), req)
	if ref != nil {
		t.Fatalf("index callers refused: %v", ref)
	}
	assertRows(t, resp.Data.Rows, []Row{
		{Path: "pkg/use.py", Line: 3, Kind: KindCall, Resolution: "lexical", Language: "python"},
	})
}

func callersOf(t *testing.T, f *fixture, symbol string) *Response {
	t.Helper()
	req := f.request(QueryCallers, nil)
	req.Symbol = symbol
	resp, ref := Run(context.Background(), req)
	if ref != nil {
		t.Fatalf("index callers %s refused: %v", symbol, ref)
	}
	return resp
}

func TestCallersPythonRespectsDeclarationKind(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.write("lib/saver.py", "def save(value):\n    return value\n")
	f.write("lib/store.py", "class Log:\n    def write(self, text):\n        return text\n")
	f.write("lib/uses.py", "import saver\nfrom .saver import save\nfrom .store import Log\n\n\n"+
		"def flush(value, log: Log):\n    log.save(value)\n    log.write(value)\n    saver.save(value)\n    return save(value)\n")
	f.write("lib/make.py", "import lib.store\n\n\ndef build():\n    return lib.store.Log()\n")
	f.commit("one")
	f.build()
	assertRows(t, callersOf(t, f, "lib.save").Data.Rows, []Row{
		{Path: "lib/uses.py", Line: 9, Kind: KindMethod, Resolution: "lexical", Language: "python"},
		{Path: "lib/uses.py", Line: 10, Kind: KindCall, Resolution: "lexical", Language: "python"},
	})
	assertRows(t, callersOf(t, f, "lib.write").Data.Rows, []Row{
		{Path: "lib/uses.py", Line: 8, Kind: KindMethod, Resolution: "lexical", Language: "python"},
	})
	assertRows(t, callersOf(t, f, "lib.Log").Data.Rows, []Row{
		{Path: "lib/make.py", Line: 5, Kind: KindMethod, Resolution: "lexical", Language: "python"},
	})
}

func TestTestsForScannedLanguages(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.write("util.ts", "export function target(a: number) { return a; }\n")
	f.write("util.test.ts", "import { target } from './util';\n\ntarget(1);\n")
	f.write("tests/extra.spec.ts", "import { target } from '../util';\n\ntarget(2);\n")
	f.write("tests/unrelated.spec.ts", "import { other } from '../nowhere';\n\nother(3);\n")
	f.write("pkg/mod.py", "def helper(x):\n    return x\n")
	f.write("pkg/test_mod.py", "from .mod import helper\n\nhelper(1)\n")
	f.write("tests/test_use.py", "from pkg.mod import helper\n\nhelper(2)\n")
	f.commit("one")
	f.build()
	assertTestRows(t, f.queryPath(QueryTestsFor, "util.ts").Data.TestRows, []TestRow{
		{Path: "tests/extra.spec.ts", Via: viaReferences, Depth: 1},
		{Path: "tests/unrelated.spec.ts", Via: viaTransitiveImport, Depth: 1},
		{Path: "util.test.ts", Via: viaSamePackage},
	})
	assertTestRows(t, f.queryPath(QueryTestsFor, "pkg/mod.py").Data.TestRows, []TestRow{
		{Path: "pkg/test_mod.py", Via: viaSamePackage},
		{Path: "tests/test_use.py", Via: viaReferences, Depth: 1},
	})
}

func TestTestsForUnresolvedSpecifierIsNoEdge(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.write("util.ts", "export function target(a: number) { return a; }\n")
	f.write("tests/deep.spec.ts", "import { other } from '../nowhere';\n\nother(1);\n")
	f.commit("one")
	f.build()
	assertTestRows(t, f.queryPath(QueryTestsFor, "util.ts").Data.TestRows, nil)
}

func TestSharedBlobParsesPerLanguage(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.write("same.ts", "shared(1)\n")
	f.write("same.py", "shared(1)\n")
	f.write("other.ts", "other(1)\n")
	f.commit("one")
	assertBuildCounts(t, f, []buildCount{{3, 0}, {2, 1}})
	tree, ref := readTree(storePath(f.dir), treeRef{tree: f.bodyTree()})
	if ref != nil {
		t.Fatalf("readTree refused: %v", ref)
	}
	want := []struct{ path, lang, call string }{
		{"other.ts", "typescript", "other"},
		{"same.py", "python", "shared"},
		{"same.ts", "typescript", "shared"},
	}
	if len(tree.Files) != len(want) {
		t.Fatalf("files = %+v; want two", tree.Files)
	}
	for i := range want {
		assertScannedFile(t, &tree.Files[i], want[i].path, want[i].lang, want[i].call)
	}
	if n := storeFiles(t, f.dir, "shards"); n != 1 {
		t.Errorf("shards = %d; want 1, for the one blob only a single language claims", n)
	}
	const sharedBlob = "2cf812485aef6b0f59dd7407debb4c6cd3476357"
	if _, err := os.Stat(shardPath(storePath(f.dir), sharedBlob)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("shard for the blob two languages share: err = %v; want it never written", err)
	}
}

type buildCount struct{ parsed, reused int }

func assertBuildCounts(t *testing.T, f *fixture, want []buildCount) {
	t.Helper()
	for i, w := range want {
		resp := f.build()
		if resp.Data.Parsed != w.parsed || resp.Data.Reused != w.reused {
			t.Errorf("build %d parsed/reused = %d/%d; want %d/%d",
				i+1, resp.Data.Parsed, resp.Data.Reused, w.parsed, w.reused)
		}
	}
}

func assertScannedFile(t *testing.T, got *treeFile, path, lang, call string) {
	t.Helper()
	if got.Path != path || got.Language != lang {
		t.Errorf("file = %s/%s; want %s/%s", got.Path, got.Language, path, lang)
	}
	if refs := got.Refs; len(refs) != 1 || refs[0].Name != call {
		t.Errorf("%s refs = %+v; want one call of %s", got.Path, refs, call)
	}
}

func TestScannedFileRefusal(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	writeScannedFixture(f)
	f.commit("one")
	f.build()
	req := f.request(QueryTestsFor, nil)
	req.Path = "NOTES.md"
	_, ref := Run(context.Background(), req)
	assertRefusal(t, ref, "bad-flags", "index tests-for: NOTES.md is not an indexed source file at "+f.bodyTree())
}

func TestTestPathNamesEveryLanguageRule(t *testing.T) {
	t.Parallel()
	cases := []struct {
		path string
		want bool
	}{
		{"a/a_test.go", true},
		{"a/a.go", false},
		{"web/util.test.ts", true},
		{"web/util.spec.js", true},
		{"web/__tests__/util.js", true},
		{"web/util.ts", false},
		{"pkg/test_mod.py", true},
		{"pkg/mod_test.py", true},
		{"pkg/conftest.py", true},
		{"pkg/tests/helper.py", true},
		{"pkg/mod.py", false},
		{"docs/readme.md", false},
	}
	for _, c := range cases {
		if got := testPath(indexedLanguage(c.path), c.path); got != c.want {
			t.Errorf("testPath(%q) = %v; want %v", c.path, got, c.want)
		}
	}
}

func writeMixedLanguageFixture(f *fixture) {
	f.write("go.mod", "module example.com/m\n\ngo 1.27\n")
	f.write("pkg/main.go", "package pkg\n\nfunc Target() {}\n")
	f.write("pkg/main_test.go", "package pkg\n\nimport \"testing\"\n\nfunc TestTarget(t *testing.T) {\n\tTarget()\n}\n")
	f.write("pkg/mod.py", "def Target():\n    return 1\n")
	f.write("pkg/test_mod.py", "from .mod import Target\n\nTarget()\n")
}

func TestCandidatesStayInsideOneLanguage(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	writeMixedLanguageFixture(f)
	f.commit("one")
	f.build()
	assertTestRows(t, f.queryPath(QueryTestsFor, "pkg/main.go").Data.TestRows, []TestRow{
		{Path: "pkg/main_test.go", Via: viaSamePackage},
	})
	assertTestRows(t, f.queryPath(QueryTestsFor, "pkg/mod.py").Data.TestRows, []TestRow{
		{Path: "pkg/test_mod.py", Via: viaSamePackage},
	})
}

func TestImportEdgeStaysInsideOneLanguage(t *testing.T) {
	t.Parallel()
	const goTarget = "package pkg\n\nfunc Target() {}\n"
	const tsTarget = "export function Target() {\n  return 1;\n}\n"
	cases := []struct {
		name, target, targetBody, test, testBody string
		want                                     []TestRow
	}{
		{
			name:   "go target, same directory javascript test",
			target: "pkg/app.go", targetBody: goTarget,
			test: "pkg/app.test.js", testBody: "import \"./app\";\nexport const x = 1;\n",
		},
		{
			name:   "go target, same directory typescript test",
			target: "pkg/app.go", targetBody: goTarget,
			test: "pkg/app.test.ts", testBody: "import \"./app\";\nexport const x = 1;\n",
		},
		{
			name:   "go target, same directory python test",
			target: "pkg/app.go", targetBody: goTarget,
			test: "pkg/test_app.py", testBody: "from .app import Target\n",
		},
		{
			name:   "go target, other directory javascript test",
			target: "pkg/app.go", targetBody: goTarget,
			test: "checks/app.test.js", testBody: "import \"../pkg/app\";\nexport const x = 1;\n",
		},
		{
			name:   "go target, other directory typescript test",
			target: "pkg/app.go", targetBody: goTarget,
			test: "checks/app.test.ts", testBody: "import \"../pkg/app\";\nexport const x = 1;\n",
		},
		{
			name:   "go target, other directory python test",
			target: "pkg/app.go", targetBody: goTarget,
			test: "checks/test_app.py", testBody: "from pkg import app\n",
		},
		{
			name:   "go target, same directory go test",
			target: "pkg/app.go", targetBody: goTarget,
			test:     "pkg/app_test.go",
			testBody: "package pkg\n\nimport \"testing\"\n\nfunc TestTarget(t *testing.T) {\n\tTarget()\n}\n",
			want:     []TestRow{{Path: "pkg/app_test.go", Via: viaSamePackage}},
		},
		{
			name:   "typescript target, other directory typescript test",
			target: "web/app.ts", targetBody: tsTarget,
			test: "checks/app.test.ts", testBody: "import \"../web/app\";\nexport const x = 1;\n",
			want: []TestRow{{Path: "checks/app.test.ts", Via: viaReferences, Depth: 1}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.write("go.mod", "module example.com/m\n\ngo 1.27\n")
			f.write(tc.target, tc.targetBody)
			f.write(tc.test, tc.testBody)
			f.commit("one")
			f.build()
			assertTestRows(t, f.queryPath(QueryTestsFor, tc.target).Data.TestRows, tc.want)
			resp := blastRun(t, f, func(r *Request) { r.Paths = []string{tc.target} })
			assertTestRows(t, resp.Data.Blast.Tests, tc.want)
		})
	}
}

func TestCallersStayInsideOneLanguage(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.write("go.mod", "module example.com/m\n\ngo 1.27\n")
	f.write("pkg/main.go", "package pkg\n\nfunc Target() {}\n")
	f.write("pkg/job.py", "def run():\n    Target()\n")
	f.write("pkg2/mod.py", "def Target():\n    return 1\n")
	f.commit("one")
	f.build()
	req := f.request(QueryCallers, nil)
	req.Symbol = "pkg.Target"
	resp, ref := Run(context.Background(), req)
	if ref != nil {
		t.Fatalf("index callers refused: %v", ref)
	}
	assertRows(t, resp.Data.Rows, nil)
}

func TestTestsForPythonSubmoduleImport(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.write("go.mod", "module example.com/m\n\ngo 1.27\n")
	f.write("lib/mod.py", "def helper(x):\n    return x\n")
	f.write("lib/other.py", "def helper(x):\n    return x\n")
	f.write("tests/test_mod.py", "from lib import mod\n\nmod.helper(1)\n")
	f.write("tests/test_other.py", "from lib import other\n\nother.helper(1)\n")
	f.commit("one")
	f.build()
	assertTestRows(t, f.queryPath(QueryTestsFor, "lib/mod.py").Data.TestRows, []TestRow{
		{Path: "tests/test_mod.py", Via: viaReferences, Depth: 1},
		{Path: "tests/test_other.py", Via: viaImportsModule, Depth: 1},
	})
}

func TestRenameAcrossLanguagesReparses(t *testing.T) {
	t.Parallel()
	const src = "function target(a) { return a; }\n"
	f := newFixture(t)
	f.write("same.py", src)
	f.commit("one")
	f.build()
	f.git("mv", "same.py", "same.ts")
	f.commit("rename")
	resp := f.build()
	if resp.Data.Parsed != 1 || resp.Data.Reused != 0 {
		t.Errorf("parsed/reused = %d/%d; want 1/0 for the renamed file", resp.Data.Parsed, resp.Data.Reused)
	}
	tree, ref := readTree(storePath(f.dir), treeRef{tree: f.bodyTree()})
	if ref != nil {
		t.Fatalf("readTree refused: %v", ref)
	}
	if len(tree.Files) != 1 || tree.Files[0].Language != "typescript" {
		t.Fatalf("files = %+v; want one typescript file", tree.Files)
	}
	assertDecls(t, tree.Files[0].Decls, []decl{{Name: "target", Kind: "func", Line: 1}})
}
