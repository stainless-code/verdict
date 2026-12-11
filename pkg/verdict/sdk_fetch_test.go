package verdict_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stainless-code/verdict/pkg/verdict"
)

func stubTools(t *testing.T, tools ...string) {
	t.Helper()
	dir := t.TempDir()
	// The stubs only have to resolve through exec.LookPath (the commander is
	// a fake, so nothing runs them). Windows resolves a bare name only
	// through PATHEXT, so the stub there is a .bat file.
	name, body := "%s", "#!/bin/sh\nexit 1\n"
	if runtime.GOOS == "windows" {
		name, body = "%s.bat", "@exit /b 1\r\n"
	}
	for _, tool := range tools {
		path := filepath.Join(dir, fmt.Sprintf(name, tool))
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func onlyPath(t *testing.T, tools ...string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		onlyPathWindows(t, tools)
		return
	}
	dir := t.TempDir()
	for _, tool := range tools {
		physical, err := exec.LookPath(tool)
		if err != nil {
			t.Fatalf("host %s: %v", tool, err)
		}
		if err := os.Symlink(physical, filepath.Join(dir, tool)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
}

// onlyPathWindows exposes the named host tools without symlinks: a bare
// symlink name misses PATHEXT and a relocated binary loses its home
// directory for DLL search, so each tool's home directory rides behind an
// isolated dir instead. The named tools resolve and run, while anything
// outside those homes (gh, ps) stays absent.
func onlyPathWindows(t *testing.T, tools []string) {
	t.Helper()
	seen := map[string]bool{}
	homes := []string{t.TempDir()}
	for _, tool := range tools {
		physical, err := exec.LookPath(tool)
		if err != nil {
			t.Fatalf("host %s: %v", tool, err)
		}
		if home := filepath.Dir(physical); !seen[home] {
			seen[home] = true
			homes = append(homes, home)
		}
	}
	t.Setenv("PATH", strings.Join(homes, string(os.PathListSeparator)))
}

const sdkPRJSON = `{"number":7,"title":"Add notes","body":"Body text.","baseRefName":"main",` +
	`"headRefName":"work","headRefOid":"` + sdkHeadA + `","baseRefOid":"` + sdkBaseB + `",` +
	`"author":{"login":"teammate"},"url":"https://github.com/acme/app/pull/7","commits":[],` +
	`"files":[{"path":"notes.txt","additions":1,"deletions":1}],` +
	`"additions":1,"deletions":1,"isDraft":false,"reviewDecision":"","state":"OPEN"}`

const sdkPatchID = "9f3c2a1b7d9f3c2a1b7d9f3c2a1b7d9f3c2a1b7d 0000000000000000000000000000000000000000\n"

const sdkThreadsJSON = `{"data":{"repository":{"pullRequest":{"reviewThreads":` +
	`{"nodes":[],"pageInfo":{"hasNextPage":false,"endCursor":""}}}}}}`

func fetchCommander(t *testing.T) *fakeCommander {
	t.Helper()
	return &fakeCommander{t: t, rules: []cannedRule{
		{tokens: []string{"git remote get-url origin"}, result: verdict.CommandResult{Stdout: "https://github.com/acme/app.git"}},
		{tokens: []string{"gh pr view", "--jq"}, result: verdict.CommandResult{Stdout: "notes.txt (+1/-1)\n"}},
		{tokens: []string{"gh pr view"}, result: verdict.CommandResult{Stdout: sdkPRJSON}},
		{tokens: []string{"gh pr diff"}, result: verdict.CommandResult{Stdout: sdkDiff}},
		{tokens: []string{"git", "patch-id"}, result: verdict.CommandResult{Stdout: sdkPatchID}},
		{tokens: []string{"pulls/7/files"}, result: verdict.CommandResult{
			Stdout: `[{"filename":"notes.txt","status":"modified","additions":1,"deletions":1,"changes":2}]`,
		}},
		{tokens: []string{"pulls/7/reviews"}, result: verdict.CommandResult{Stdout: `[]`}},
		{tokens: []string{"pulls/7/comments"}, result: verdict.CommandResult{Stdout: `[]`}},
		{tokens: []string{"graphql"}, result: verdict.CommandResult{Stdout: sdkThreadsJSON}},
		{tokens: []string{"git", "ls-tree"}, result: verdict.CommandResult{}},
	}}
}

func localCommander(t *testing.T) *fakeCommander {
	t.Helper()
	return &fakeCommander{t: t, rules: []cannedRule{
		{tokens: []string{"git remote get-url origin"}, result: verdict.CommandResult{Stdout: "https://github.com/acme/app.git"}},
		{tokens: []string{"rev-parse", "--is-inside-work-tree"}, result: verdict.CommandResult{Stdout: "true\n"}},
		{tokens: []string{"branch", "--show-current"}, result: verdict.CommandResult{Stdout: "work\n"}},
		{tokens: []string{"rev-parse", "HEAD"}, result: verdict.CommandResult{Stdout: sdkHeadA + "\n"}},
		{tokens: []string{"git", "patch-id"}, result: verdict.CommandResult{Stdout: sdkPatchID}},
		{tokens: []string{"git", "ls-tree"}, result: verdict.CommandResult{}},
		{tokens: []string{"diff", "--numstat"}, result: verdict.CommandResult{Stdout: "1\t1\tnotes.txt\n"}},
		{tokens: []string{"diff", "--no-renames"}, result: verdict.CommandResult{Stdout: "notes.txt\n"}},
		{tokens: []string{"diff", "HEAD"}, result: verdict.CommandResult{Stdout: sdkDiff}},
		{tokens: []string{"ls-files", "--others"}, result: verdict.CommandResult{}},
	}}
}

func TestClientFetch(t *testing.T) {
	t.Chdir(t.TempDir())
	stubTools(t, "gh", "git", "curl", "glab")
	cmdr := fetchCommander(t)
	progress := &recordedProgress{}
	c := newSDKClient(progress, cmdr)
	defer c.Close()

	out, err := c.Fetch(context.Background(), &verdict.FetchRequest{
		Invocation:    sdkInvocation("7"),
		BudgetConsent: true,
		Ignore:        []string{"!**", "!notes.txt"}, NoDefaultExcludes: true,
	})
	requireNoError(t, err)
	assertFetchOverrideReceipt(t, ".verdict/state/7/excluded.json")

	if out.Repo != "acme/app" || out.PR != "7" || out.At != sdkAt {
		t.Errorf("envelope = repo %q pr %q at %q", out.Repo, out.PR, out.At)
	}
	if !strings.HasPrefix(out.Next, "feed .verdict/state/7/procedure.md + .verdict/state/7/PR.json") {
		t.Errorf("next = %q, want the review handoff", out.Next)
	}
	assertFetchedBundle(t, decodeData(t, out.Data))
	assertFetchedFiles(t, ".verdict/state/7", []string{
		"PR.json", "procedure.md", "full.diff", "toc.txt", "roles.txt", "reviews.json", "inline.json", "threads.json",
	})
	for _, want := range []string{"» gh pr view acme/app#7", "» gh pr diff -> .verdict/state/7/full.diff"} {
		if !strings.Contains(progress.joinedHuman(), want) {
			t.Errorf("human = %q, want %q", progress.joinedHuman(), want)
		}
	}
}

func assertFetchedFiles(t *testing.T, dir string, names []string) {
	t.Helper()
	for _, name := range names {
		if readText(t, dir+"/"+name) == "" {
			t.Errorf("%s/%s is empty, want the fetched artifact", dir, name)
		}
	}
}

func assertFetchedBundle(t *testing.T, doc map[string]any) {
	t.Helper()
	assertFields(t, doc, map[string]any{"dir": ".verdict/state/7", "head_sha": sdkHeadA, "base_sha": sdkBaseB})
	assertFields(t, asMap(t, doc["capabilities"], "capabilities"), map[string]any{"provider": "github"})
	assertFields(t, asMap(t, doc["controls"], "controls"), map[string]any{"policy": "base", "sha": sdkBaseB})
	assertNumbers(t, doc, map[string]float64{
		"files": 1, "additions": 1, "deletions": 1, "hunks": 1, "diff_bytes": 146,
	})
	artifacts := asMap(t, doc["artifacts"], "artifacts")
	assertFields(t, artifacts, map[string]any{"PR.json": ".verdict/state/7/PR.json", "full.diff": ".verdict/state/7/full.diff"})
}

func sdkThreadNode(id string, resolved, outdated bool) string {
	return `{"id":"` + id + `","isResolved":` + boolJSON(resolved) +
		`,"isOutdated":` + boolJSON(outdated) + `,"path":"notes.txt","line":2,` +
		`"diffSide":"RIGHT","comments":{"totalCount":1,"nodes":[` +
		`{"id":"c-` + id + `","databaseId":7,"author":{"__typename":"User","login":"ana"},` +
		`"body":"Please rename this.","createdAt":"2026-11-01T10:00:00Z"}]}}`
}

func boolJSON(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func threadsCommander(t *testing.T) *fakeCommander {
	t.Helper()
	page := `{"data":{"repository":{"pullRequest":{"reviewThreads":{` +
		`"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[` +
		sdkThreadNode("t1", false, false) + `,` + sdkThreadNode("t2", true, true) + `]}}}}}`
	return &fakeCommander{t: t, rules: []cannedRule{
		{tokens: []string{"git remote get-url origin"}, result: verdict.CommandResult{Stdout: "https://github.com/acme/app.git"}},
		{tokens: []string{"api", "graphql"}, result: verdict.CommandResult{Stdout: page}},
	}}
}

func TestClientThreads(t *testing.T) {
	t.Chdir(t.TempDir())
	stubTools(t, "gh")
	writePRBundle(t, "7")
	progress := &recordedProgress{}
	c := newSDKClient(progress, threadsCommander(t))
	defer c.Close()

	out, err := c.Threads(context.Background(), &verdict.ThreadsRequest{Invocation: sdkInvocation("7")})
	requireNoError(t, err)
	if out.Repo != "acme/app" || out.PR != "7" || out.At != sdkAt {
		t.Errorf("envelope = repo %q pr %q at %q", out.Repo, out.PR, out.At)
	}
	if out.Next != "address open threads with prompts/address-reviews.md" {
		t.Errorf("next = %q, want the open-thread handoff", out.Next)
	}
	assertThreadsTally(t, out)
	assertThreadsData(t, out)
	if !strings.Contains(readText(t, ".verdict/state/7/threads.json"), `"schema_version": "1"`) {
		t.Error("threads.json does not carry the feed schema version")
	}
	for _, want := range []string{
		"» github threads -> .verdict/state/7/threads.json",
		"done: 2 threads (1 open, 1 outdated) -> .verdict/state/7/threads.json",
	} {
		if !strings.Contains(progress.joinedHuman(), want) {
			t.Errorf("human = %q, want %q", progress.joinedHuman(), want)
		}
	}
}

func assertThreadsTally(t *testing.T, out *verdict.ThreadsResponse) {
	t.Helper()
	if out.Dir != ".verdict/state/7" || out.File != ".verdict/state/7/threads.json" ||
		out.Provider != "github" || out.HeadSHA != sdkHeadA || out.FetchedAt != sdkAt {
		t.Errorf("feed location = %q/%q provider %q head %q at %q",
			out.Dir, out.File, out.Provider, out.HeadSHA, out.FetchedAt)
	}
	if out.Threads != 2 || out.Open != 1 || out.Outdated != 1 || out.Verdict != 0 || out.Truncated {
		t.Errorf("tally = threads %d open %d outdated %d verdict %d truncated %v",
			out.Threads, out.Open, out.Outdated, out.Verdict, out.Truncated)
	}
}

func assertThreadsData(t *testing.T, out *verdict.ThreadsResponse) {
	t.Helper()
	want := `{"dir":".verdict/state/7","file":".verdict/state/7/threads.json","provider":"github",` +
		`"head_sha":"` + sdkHeadA + `","fetched_at":"` + sdkAt + `",` +
		`"threads":2,"open":1,"outdated":1,"verdict":0}`
	if got := string(out.Data); got != want {
		t.Errorf("data = %s\nwant   %s", got, want)
	}
}

func TestClientThreadsProviderReachesValidation(t *testing.T) {
	t.Chdir(t.TempDir())
	stubTools(t, "gh")
	writePRBundle(t, "7")
	cmdr := threadsCommander(t)
	c := newSDKClient(nil, cmdr)
	defer c.Close()

	_, err := c.Threads(context.Background(), &verdict.ThreadsRequest{
		Invocation: sdkInvocation("7"), Provider: "bitcoffee",
	})
	if err == nil {
		t.Fatal("unknown provider refreshed instead of refusing")
	}
	if !strings.Contains(err.Error(), "unknown --provider 'bitcoffee'") {
		t.Errorf("err = %v, want the service's bad-provider refusal", err)
	}
	if len(cmdr.calls) != 0 {
		t.Errorf("unknown provider spawned commands: %q", cmdr.calls)
	}
}

func TestClientThreadsMissingBundle(t *testing.T) {
	t.Chdir(t.TempDir())
	stubTools(t, "gh")
	c := newSDKClient(nil, threadsCommander(t))
	defer c.Close()

	_, err := c.Threads(context.Background(), &verdict.ThreadsRequest{Invocation: sdkInvocation("7")})
	requireRefusal(t, err, "fetch-failed", "try: run 'gh auth status', confirm the repo/PR spelling, then re-run")
}

func TestClientFetchMissingTool(t *testing.T) {
	t.Chdir(t.TempDir())
	onlyPath(t, "git")
	c := newSDKClient(nil, nil)
	defer c.Close()

	_, err := c.Fetch(context.Background(), &verdict.FetchRequest{
		Invocation:    sdkInvocation("7"),
		BudgetConsent: true,
	})
	missing, ok := errors.AsType[*verdict.MissingToolError](err)
	if !ok {
		t.Fatalf("err = %v, want *verdict.MissingToolError", err)
	}
	if missing.Tool != "gh" {
		t.Errorf("tool = %q, want gh", missing.Tool)
	}
}

func stubFetchTools(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	write := func(name, body string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	write("pr.json", sdkPRJSON, 0o644)
	write("pr.diff", sdkDiff, 0o644)
	write("files.stat", "notes.txt (+1/-1)\n", 0o644)
	write("files.json", `[{"filename":"notes.txt","status":"modified",`+
		`"additions":1,"deletions":1,"changes":2}]`, 0o644)
	write("threads.json", sdkThreadsJSON, 0o644)
	write("gh", `#!/bin/sh
case "$*" in
*"pr view"*"--jq"*) cat `+dir+`/files.stat ;;
*"pr view"*) cat `+dir+`/pr.json ;;
*"pr diff"*) cat `+dir+`/pr.diff ;;
*"pulls/7/files"*) cat `+dir+`/files.json ;;
*"pulls/7/reviews"*|*"pulls/7/comments"*) printf '[]' ;;
*graphql*) cat `+dir+`/threads.json ;;
*) printf '{}' ;;
esac
`, 0o755)
	write("git", "#!/bin/sh\ncase \"$*\" in *\" remote get-url origin\") echo https://github.com/acme/app.git ;; esac\nexit 0\n", 0o755)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestClientFetchDefaultRunner(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the default fetch runner spawns POSIX shell stubs")
	}
	t.Chdir(t.TempDir())
	stubFetchTools(t)
	progress := &recordedProgress{}
	c := verdict.New(verdict.Options{
		Now:      func() time.Time { return sdkNow },
		Progress: progress,
	})
	defer c.Close()
	verdict.SetRepoRootForTest(c, func(context.Context) (string, error) { return ".", nil })

	out, err := c.Fetch(context.Background(), &verdict.FetchRequest{
		Invocation:    sdkInvocation("7"),
		BudgetConsent: true,
	})
	requireNoError(t, err)
	assertFetchedBundle(t, decodeData(t, out.Data))
	assertFetchedFiles(t, ".verdict/state/7", []string{"PR.json", "full.diff", "reviews.json", "threads.json"})
	if !strings.Contains(progress.joinedHuman(), "» gh pr view acme/app#7") {
		t.Errorf("human = %q, want the streamed reads", progress.joinedHuman())
	}
}

func TestClientRepoRootSeam(t *testing.T) {
	t.Chdir(t.TempDir())
	c := verdict.New(verdict.Options{Now: func() time.Time { return sdkNow }})
	defer c.Close()
	verdict.SetRepoRootForTest(c, func(context.Context) (string, error) {
		return "", errors.New("no checkout here")
	})

	_, err := c.Fetch(context.Background(), &verdict.FetchRequest{
		Invocation:    sdkInvocation("7"),
		BudgetConsent: true,
	})
	if err == nil || !strings.Contains(err.Error(), "resolve repository root: no checkout here") {
		t.Fatalf("fetch error = %v, want the injected root's failure", err)
	}
}

func TestClientFetchLocal(t *testing.T) {
	t.Chdir(t.TempDir())
	stubTools(t, "git")
	cmdr := localCommander(t)
	progress := &recordedProgress{}
	c := newSDKClient(progress, cmdr)
	defer c.Close()

	out, err := c.FetchLocal(context.Background(), &verdict.FetchLocalRequest{
		Invocation:    sdkInvocation("probe"),
		BudgetConsent: true,
		Ignore:        []string{"!**", "!notes.txt"}, NoDefaultExcludes: true,
	})
	requireNoError(t, err)
	assertFetchOverrideReceipt(t, ".verdict/state/local-probe/excluded.json")

	if out.Repo != "acme/app" || out.At != sdkAt {
		t.Errorf("envelope = repo %q at %q", out.Repo, out.At)
	}
	if !strings.Contains(out.Next, ".verdict/state/local-probe/source.json") {
		t.Errorf("next = %q, want the local review handoff", out.Next)
	}
	assertLocalBundle(t, decodeData(t, out.Data))
	assertFetchedFiles(t, ".verdict/state/local-probe", []string{"source.json", "full.diff", "toc.txt", "roles.txt"})
	if !strings.Contains(readText(t, ".verdict/state/local-probe/source.json"), sdkHeadA) {
		t.Error("source.json does not name the head commit")
	}
	if !strings.Contains(progress.joinedHuman(), "done: .verdict/state/local-probe/source.json") {
		t.Errorf("human = %q, want the local fetch summary", progress.joinedHuman())
	}
}

func TestClientFetchLocalDefaultRunner(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture drives a POSIX git checkout")
	}
	dir := t.TempDir()
	t.Chdir(dir)
	sdkGitRepo(t, dir, map[string]string{"notes.txt": "top\nold line\nbottom\n"})
	writeFile("notes.txt", "top\nnew line\nbottom\n")
	c := verdict.New(verdict.Options{Now: func() time.Time { return sdkNow }})
	defer c.Close()

	out, err := c.FetchLocal(context.Background(), &verdict.FetchLocalRequest{
		Invocation:    sdkInvocation("probe"),
		BudgetConsent: true,
	})
	requireNoError(t, err)
	doc := decodeData(t, out.Data)
	assertFields(t, doc, map[string]any{"dir": ".verdict/state/local-probe", "kind": "worktree"})
	assertNumbers(t, doc, map[string]float64{"files": 1, "additions": 1, "deletions": 1})
	assertFetchedFiles(t, ".verdict/state/local-probe", []string{"source.json", "full.diff", "toc.txt"})
	if !strings.Contains(readText(t, ".verdict/state/local-probe/full.diff"), "+new line") {
		t.Error("full.diff does not carry the worktree change")
	}
}

func assertLocalBundle(t *testing.T, doc map[string]any) {
	t.Helper()
	assertFields(t, doc, map[string]any{"dir": ".verdict/state/local-probe", "kind": "worktree", "base_sha": sdkHeadA})
	assertNumbers(t, doc, map[string]float64{"files": 1, "additions": 1, "deletions": 1, "hunks": 1, "diff_bytes": 146})
	if omitted := asSlice(t, doc["omitted"], "omitted"); len(omitted) != 0 {
		t.Errorf("omitted = %v, want the whole diff in bounds", omitted)
	}
}

const incrementalDiff = "diff --git a/notes.txt b/notes.txt\n--- a/notes.txt\n+++ b/notes.txt\n" +
	"@@ -1,1 +1,2 @@\n top\n+later line\n"

func TestClientFetchBaseOverride(t *testing.T) {
	t.Chdir(t.TempDir())
	stubTools(t, "gh", "git", "curl", "glab")
	cmdr := fetchCommander(t)
	cmdr.rules = append(cmdr.rules, cannedRule{
		tokens: []string{"compare/" + sdkBaseB},
		result: verdict.CommandResult{Stdout: incrementalDiff},
	})
	progress := &recordedProgress{}
	c := newSDKClient(progress, cmdr)
	defer c.Close()

	_, err := c.Fetch(context.Background(), &verdict.FetchRequest{
		Invocation:    sdkInvocation("7"),
		BaseSHA:       sdkBaseB,
		BudgetConsent: true,
	})
	requireNoError(t, err)
	if !cmdr.spawned("compare/" + sdkBaseB + "..." + sdkHeadA) {
		t.Fatalf("no compare spawn for the base override: %q", cmdr.calls)
	}
	if got := readText(t, ".verdict/state/7/incremental.diff"); got != incrementalDiff {
		t.Errorf("incremental.diff = %q, want the compare payload", got)
	}
	if want := "» compare " + sdkBaseB + "..." + sdkHeadA + " -> .verdict/state/7/incremental.diff"; !strings.Contains(progress.joinedHuman(), want) {
		t.Errorf("human = %q, want %q", progress.joinedHuman(), want)
	}
}

func TestClientFetchNoBaseSkipsCompare(t *testing.T) {
	t.Chdir(t.TempDir())
	stubTools(t, "gh", "git", "curl", "glab")
	cmdr := fetchCommander(t)
	c := newSDKClient(nil, cmdr)
	defer c.Close()

	_, err := c.Fetch(context.Background(), &verdict.FetchRequest{
		Invocation:    sdkInvocation("7"),
		BudgetConsent: true,
	})
	requireNoError(t, err)
	if !strings.Contains(readText(t, ".verdict/state/7/full.diff"), "+new line") {
		t.Fatalf("plain fetch did not run: full.diff missing the PR diff")
	}
	if cmdr.spawned("compare/") {
		t.Errorf("no-base fetch spawned a compare: %q", cmdr.calls)
	}
	if _, err := os.Stat(".verdict/state/7/incremental.diff"); !os.IsNotExist(err) {
		t.Errorf("no-base fetch wrote incremental.diff")
	}
}

func TestClientFetchProviderReachesValidation(t *testing.T) {
	t.Chdir(t.TempDir())
	stubTools(t, "gh", "git", "curl", "glab")
	cmdr := fetchCommander(t)
	c := newSDKClient(nil, cmdr)
	defer c.Close()

	_, err := c.Fetch(context.Background(), &verdict.FetchRequest{
		Invocation:    sdkInvocation("7"),
		Provider:      "bitcoffee",
		BudgetConsent: true,
	})
	if err == nil {
		t.Fatal("unknown provider fetched instead of refusing")
	}
	if !strings.Contains(err.Error(), "unknown --provider 'bitcoffee'") {
		t.Errorf("err = %v, want the service's bad-provider refusal", err)
	}
	if len(cmdr.calls) != 0 {
		t.Errorf("unknown provider spawned commands: %q", cmdr.calls)
	}
}

func assertFetchOverrideReceipt(t *testing.T, path string) {
	t.Helper()
	receipt := readText(t, path)
	if !strings.Contains(receipt, `"no_default_excludes": true`) || !strings.Contains(receipt, `"!notes.txt"`) {
		t.Fatalf("missing SDK overrides: %s", receipt)
	}
}
