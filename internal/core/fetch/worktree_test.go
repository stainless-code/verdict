package fetchcore

import (
	"bytes"
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/readcommon"
)

const (
	worktreeTestHead  = "cccccccccccccccccccccccccccccccccccccccc"
	worktreeTestStash = "dddddddddddddddddddddddddddddddddddddddd"
)

const worktreeTestDiff = "diff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n@@ -1 +1 @@\n-a\n+b\n"

func worktreeReq(cmdr *scriptCommander, human, diag *bytes.Buffer, streamed *[]string) *LocalRequest {
	root := ""
	read := core.ReadRequest{
		Runtime: &core.Runtime{
			Env:       map[string]string{},
			Now:       func() time.Time { return fetchTestTime },
			Progress:  testProgress{warnings: streamed},
			Commander: cmdr,
		},
		Repo: "o/r",
		Pr:   "mine",
		Root: &root,
	}
	return &LocalRequest{
		ReadRequest: read,
		Flags:       LocalFlags{Worktree: true, HeadControls: true},
		Effective:   core.Defaults(),
		Warnings:    []string{},
		Human:       human,
		Diag:        diag,
	}
}

func TestRunLocalWorktreeDirty(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	wt := ".verdict/state/.worktree-mine"
	cmdr := &scriptCommander{
		t: t,
		out: map[string]scriptResult{
			"git\x00rev-parse\x00--is-inside-work-tree":                                           {stdout: "true\n"},
			"git\x00branch\x00--show-current":                                                     {stdout: "main\n"},
			"git\x00rev-parse\x00HEAD":                                                            {stdout: worktreeTestHead + "\n"},
			"git\x00stash\x00create":                                                              {stdout: worktreeTestStash + "\n"},
			"git\x00worktree\x00add\x00--detach\x00" + wt + "\x00" + worktreeTestStash:            {stdout: ""},
			"git\x00-C\x00" + wt + "\x00diff\x00" + worktreeTestHead + "\x00" + worktreeTestStash: {stdout: worktreeTestDiff},
			"git\x00-C\x00" + wt + "\x00diff\x00--no-renames\x00--name-only\x00" + worktreeTestHead + "\x00" + worktreeTestStash: {stdout: "a.txt\n"},
			"git\x00-C\x00" + wt + "\x00diff\x00--numstat\x00" + worktreeTestHead + "\x00" + worktreeTestStash:                   {stdout: "1\t1\ta.txt\n"},
			"git\x00ls-files\x00--others\x00--exclude-standard\x00--full-name\x00:/":                                             {stdout: ""},
			"git\x00worktree\x00remove\x00--force\x00" + wt:                                                                      {stdout: ""},
		},
	}
	cmdr.out["git\x00diff\x00HEAD"] = scriptResult{stdout: worktreeTestDiff}
	cmdr.out["git\x00diff\x00--no-renames\x00--name-only\x00HEAD"] = scriptResult{stdout: "a.txt\n"}
	cmdr.out["git\x00diff\x00--numstat\x00HEAD"] = scriptResult{stdout: "1\t1\ta.txt\n"}
	scriptEmptyBasePolicy(cmdr, worktreeTestHead)
	var human, diag bytes.Buffer
	var streamed []string
	resp, err := RunLocal(context.Background(), worktreeReq(cmdr, &human, &diag, &streamed))
	if err != nil {
		t.Fatalf("RunLocal: %v", err)
	}
	if resp.Data == nil || !resp.Data.Local || resp.Data.Kind != "worktree" {
		t.Fatalf("data = %+v", resp.Data)
	}
	if resp.Data.HeadSHA != "" || resp.Data.BaseSHA != worktreeTestHead {
		t.Errorf("heads = %q %q", resp.Data.HeadSHA, resp.Data.BaseSHA)
	}
	assertLocalFiles(t, worktreeTestDiff)
	assertWorktreeLine(t, &human, wt)
	assertWorktreeLifecycle(t, cmdr, wt, worktreeTestStash)
	assertArgvContains(t, cmdr, []string{
		"git stash create",
		"git diff " + worktreeTestHead + " " + testContentTree,
	})
}

func TestRunLocalWorktreeSkipClean(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	cmdr := &scriptCommander{
		t: t,
		out: map[string]scriptResult{
			"git\x00rev-parse\x00--is-inside-work-tree":                              {stdout: "true\n"},
			"git\x00branch\x00--show-current":                                        {stdout: "main\n"},
			"git\x00rev-parse\x00HEAD":                                               {stdout: worktreeTestHead + "\n"},
			"git\x00stash\x00create":                                                 {stdout: ""},
			"git\x00diff\x00HEAD":                                                    {stdout: ""},
			"git\x00diff\x00--no-renames\x00--name-only\x00HEAD":                     {stdout: ""},
			"git\x00diff\x00--numstat\x00HEAD":                                       {stdout: ""},
			"git\x00ls-files\x00--others\x00--exclude-standard\x00--full-name\x00:/": {stdout: ""},
		},
	}
	scriptEmptyBasePolicy(cmdr, worktreeTestHead)
	var human, diag bytes.Buffer
	var streamed []string
	if _, err := RunLocal(context.Background(), worktreeReq(cmdr, &human, &diag, &streamed)); err != nil {
		t.Fatalf("RunLocal: %v", err)
	}
	if got := human.String(); strings.Contains(got, "worktree:") {
		t.Errorf("clean tree prints a worktree line:\n%s", got)
	}
	assertNoWorktreeArgv(t, cmdr)
}

func TestRunLocalUnnameableContentStillBundles(t *testing.T) {
	t.Chdir(t.TempDir())
	cmdr := scriptCommander{t: t, untreeable: true, out: map[string]scriptResult{
		"git\x00rev-parse\x00--is-inside-work-tree":                              {stdout: "true\n"},
		"git\x00branch\x00--show-current":                                        {stdout: "main\n"},
		"git\x00rev-parse\x00HEAD":                                               {stdout: worktreeTestHead + "\n"},
		"git\x00stash\x00create":                                                 {stdout: ""},
		"git\x00diff\x00HEAD":                                                    {stdout: ""},
		"git\x00diff\x00--no-renames\x00--name-only\x00HEAD":                     {stdout: ""},
		"git\x00diff\x00--numstat\x00HEAD":                                       {stdout: ""},
		"git\x00ls-files\x00--others\x00--exclude-standard\x00--full-name\x00:/": {stdout: ""},
	}}
	scriptEmptyBasePolicy(&cmdr, worktreeTestHead)
	requireNoContentTree(t, &cmdr, "could not name the reviewed content (git ls-files exited 128: fatal: unable to read nested/data")
}

func TestRunLocalUnbornWorktreeReadsTheEmptyTree(t *testing.T) {
	for name, empty := range map[string]string{
		"sha1":   "4b825dc642cb6eb9a060e54bf8d69288fbee4904",
		"sha256": "6ef19b41225c5369f1c104d45d8d85efa9b057b53b14b4b9b426cc2f4a0ec5bc",
	} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			cmdr := scriptCommander{t: t, untreeable: true, out: map[string]scriptResult{
				"git\x00rev-parse\x00--is-inside-work-tree":                              {stdout: "true\n"},
				"git\x00branch\x00--show-current":                                        {stdout: "main\n"},
				"git\x00rev-parse\x00HEAD":                                               {fail: true},
				"git\x00hash-object\x00-t\x00tree\x00--stdin":                            {stdout: empty + "\n"},
				"git\x00stash\x00create":                                                 {fail: true},
				"git\x00diff\x00" + empty:                                                {stdout: worktreeTestDiff},
				"git\x00diff\x00--no-renames\x00--name-only\x00" + empty:                 {stdout: "a.txt\n"},
				"git\x00diff\x00--numstat\x00" + empty:                                   {stdout: "1\t1\ta.txt\n"},
				"git\x00ls-files\x00--others\x00--exclude-standard\x00--full-name\x00:/": {stdout: ""},
			}}
			requireNoContentTree(t, &cmdr, "could not name the reviewed content")
			raw, err := os.ReadFile(".verdict/state/local-mine/full.diff")
			if err != nil || string(raw) != worktreeTestDiff {
				t.Errorf("full.diff = %q (%v), want the diff read against the empty tree", raw, err)
			}
		})
	}
}

func requireNoContentTree(t *testing.T, cmdr *scriptCommander, want string) {
	t.Helper()
	var human, diag bytes.Buffer
	var streamed []string
	if _, err := RunLocal(context.Background(), worktreeReq(cmdr, &human, &diag, &streamed)); err != nil {
		t.Fatalf("RunLocal: %v", err)
	}
	if !slices.ContainsFunc(streamed, func(w string) bool { return strings.Contains(w, want) }) {
		t.Errorf("warnings = %q, want one containing %q", streamed, want)
	}
	raw, err := os.ReadFile(".verdict/state/local-mine/source.json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"content_tree": null`) {
		t.Errorf("source.json records a content tree it cannot vouch for:\n%s", raw)
	}
}

func TestRunLocalWorktreeRange(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	wt := ".verdict/state/.worktree-mine"
	base := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	head := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	cmdr := &scriptCommander{
		t: t,
		out: map[string]scriptResult{
			"git\x00rev-parse\x00--is-inside-work-tree":                                                 {stdout: "true\n"},
			"git\x00branch\x00--show-current":                                                           {stdout: "main\n"},
			"git\x00rev-parse\x00--verify\x00a^{commit}":                                                {stdout: base + "\n"},
			"git\x00rev-parse\x00--verify\x00b^{commit}":                                                {stdout: head + "\n"},
			"git\x00worktree\x00add\x00--detach\x00" + wt + "\x00" + head:                               {stdout: ""},
			"git\x00-C\x00" + wt + "\x00diff\x00" + base + "\x00" + head:                                {stdout: worktreeTestDiff},
			"git\x00-C\x00" + wt + "\x00diff\x00--no-renames\x00--name-only\x00" + base + "\x00" + head: {stdout: "a.txt\n"},
			"git\x00-C\x00" + wt + "\x00diff\x00--numstat\x00" + base + "\x00" + head:                   {stdout: "1\t1\ta.txt\n"},
			"git\x00ls-files\x00--others\x00--exclude-standard\x00--full-name\x00:/":                    {stdout: ""},
			"git\x00worktree\x00remove\x00--force\x00" + wt:                                             {stdout: ""},
		},
	}
	scriptEmptyBasePolicy(cmdr, base)
	var human, diag bytes.Buffer
	var streamed []string
	root := ""
	read := core.ReadRequest{
		Runtime: &core.Runtime{
			Env:       map[string]string{},
			Now:       func() time.Time { return fetchTestTime },
			Progress:  testProgress{warnings: &streamed},
			Commander: cmdr,
		},
		Repo: "o/r",
		Pr:   "mine",
		Root: &root,
	}
	req := &LocalRequest{
		ReadRequest: read,
		Flags:       LocalFlags{Worktree: true, RangeSpec: "a..b", HeadControls: true},
		Effective:   core.Defaults(),
		Warnings:    []string{},
		Human:       &human,
		Diag:        &diag,
	}
	resp, err := RunLocal(context.Background(), req)
	if err != nil {
		t.Fatalf("RunLocal: %v", err)
	}
	if resp.Data == nil || resp.Data.Kind != "range" {
		t.Fatalf("data = %+v", resp.Data)
	}
	assertArgvContains(t, cmdr, []string{
		"git worktree add --detach " + wt + " " + head,
		"git -C " + wt + " diff " + base + " " + head,
		"git worktree remove --force " + wt,
	})
}

func TestRunLocalWorktreeStaged(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	wt := ".verdict/state/.worktree-mine"
	tree := "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	synth := "ffffffffffffffffffffffffffffffffffffffff"
	cmdr := &scriptCommander{
		t: t,
		out: map[string]scriptResult{
			"git\x00rev-parse\x00--is-inside-work-tree": {stdout: "true\n"},
			"git\x00branch\x00--show-current":           {stdout: "main\n"},
			"git\x00rev-parse\x00HEAD":                  {stdout: worktreeTestHead + "\n"},
			"git\x00write-tree":                         {stdout: tree + "\n"},
			"git\x00commit-tree\x00" + tree + "\x00-p\x00" + worktreeTestHead + "\x00-m\x00" + msgWorktreeCommit:     {stdout: synth + "\n"},
			"git\x00worktree\x00add\x00--detach\x00" + wt + "\x00" + synth:                                           {stdout: ""},
			"git\x00-C\x00" + wt + "\x00diff\x00" + worktreeTestHead + "\x00" + synth:                                {stdout: worktreeTestDiff},
			"git\x00-C\x00" + wt + "\x00diff\x00--no-renames\x00--name-only\x00" + worktreeTestHead + "\x00" + synth: {stdout: "a.txt\n"},
			"git\x00-C\x00" + wt + "\x00diff\x00--numstat\x00" + worktreeTestHead + "\x00" + synth:                   {stdout: "1\t1\ta.txt\n"},
			"git\x00ls-files\x00--others\x00--exclude-standard\x00--full-name\x00:/":                                 {stdout: ""},
			"git\x00worktree\x00remove\x00--force\x00" + wt:                                                          {stdout: ""},
		},
	}
	scriptEmptyBasePolicy(cmdr, worktreeTestHead)
	var human, diag bytes.Buffer
	var streamed []string
	root := ""
	read := core.ReadRequest{
		Runtime: &core.Runtime{
			Env:       map[string]string{},
			Now:       func() time.Time { return fetchTestTime },
			Progress:  testProgress{warnings: &streamed},
			Commander: cmdr,
		},
		Repo: "o/r",
		Pr:   "mine",
		Root: &root,
	}
	req := &LocalRequest{
		ReadRequest: read,
		Flags:       LocalFlags{Worktree: true, Staged: true, HeadControls: true},
		Effective:   core.Defaults(),
		Warnings:    []string{},
		Human:       &human,
		Diag:        &diag,
	}
	if _, err := RunLocal(context.Background(), req); err != nil {
		t.Fatalf("RunLocal: %v", err)
	}
	assertArgvContains(t, cmdr, []string{
		"git commit-tree " + tree + " -p " + worktreeTestHead + " -m " + msgWorktreeCommit,
		"git worktree add --detach " + wt + " " + synth,
		"git -C " + wt + " diff " + worktreeTestHead + " " + synth,
		"git worktree remove --force " + wt,
	})
}

func requireRefusal(t *testing.T, err error, code string) *core.RefusalError {
	t.Helper()
	ref, ok := errors.AsType[*core.RefusalError](err)
	if !ok {
		t.Fatalf("error = %v, want typed refusal %q", err, code)
	}
	if ref.Code != code {
		t.Fatalf("refusal code = %q, want %q (%s)", ref.Code, code, ref.Message)
	}
	if ref.Message == "" {
		t.Fatalf("refusal %q carries no message", code)
	}
	return ref
}

func assertWorktreeLine(t *testing.T, human *bytes.Buffer, wt string) {
	t.Helper()
	if got := human.String(); !strings.Contains(got, "worktree: "+wt+" (temporary isolated checkout; removed on exit)") {
		t.Errorf("human lines miss the worktree location:\n%s", got)
	}
}

func assertWorktreeLifecycle(t *testing.T, cmdr *scriptCommander, wt, target string) {
	t.Helper()
	assertArgvContains(t, cmdr, []string{
		"git worktree add --detach " + wt + " " + target,
		"git worktree remove --force " + wt,
	})
	if len(cmdr.calls) == 0 || strings.Join(cmdr.calls[len(cmdr.calls)-1], " ") != "git worktree remove --force "+wt {
		t.Errorf("cleanup is not the last argv: %q", cmdr.calls)
	}
}

func assertNoWorktreeArgv(t *testing.T, cmdr *scriptCommander) {
	t.Helper()
	for _, c := range cmdr.calls {
		for _, tok := range c {
			if tok == "worktree" {
				t.Errorf("run fires worktree argv: %q", cmdr.calls)
			}
		}
	}
}

func TestRunLocalWorktreeAddFails(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	wt := ".verdict/state/.worktree-mine"
	cmdr := &scriptCommander{
		t: t,
		out: map[string]scriptResult{
			"git\x00rev-parse\x00--is-inside-work-tree": {stdout: "true\n"},
			"git\x00branch\x00--show-current":           {stdout: "main\n"},
			"git\x00rev-parse\x00HEAD":                  {stdout: worktreeTestHead + "\n"},
			"git\x00stash\x00create":                    {stdout: worktreeTestStash + "\n"},
			"git\x00worktree\x00add\x00--detach\x00" + wt + "\x00" + worktreeTestStash: {
				stdout: "", stderr: "fatal: '" + wt + "' already exists\n", fail: true,
			},
			"git\x00worktree\x00remove\x00--force\x00" + wt: {stdout: ""},
		},
	}
	scriptEmptyBasePolicy(cmdr, worktreeTestHead)
	var human, diag bytes.Buffer
	var streamed []string
	_, err := RunLocal(context.Background(), worktreeReq(cmdr, &human, &diag, &streamed))
	ref := requireRefusal(t, err, codeWorktreeFailed)
	if !strings.Contains(ref.Message, readcommon.ShortSHA(worktreeTestStash)) {
		t.Errorf("refusal misses the short target: %q", ref.Message)
	}
	if got := human.String(); strings.Contains(got, "worktree:") {
		t.Errorf("failed setup prints a worktree line:\n%s", got)
	}
	assertArgvContains(t, cmdr, []string{"git worktree remove --force " + wt})
	if _, statErr := os.Stat(".verdict/state/local-mine"); !os.IsNotExist(statErr) {
		t.Errorf("failed setup writes a bundle")
	}
}

func TestRunLocalWorktreeDiffFailsCleansUp(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	wt := ".verdict/state/.worktree-mine"
	cmdr := &scriptCommander{
		t: t,
		out: map[string]scriptResult{
			"git\x00rev-parse\x00--is-inside-work-tree":                                {stdout: "true\n"},
			"git\x00branch\x00--show-current":                                          {stdout: "main\n"},
			"git\x00rev-parse\x00HEAD":                                                 {stdout: worktreeTestHead + "\n"},
			"git\x00stash\x00create":                                                   {stdout: worktreeTestStash + "\n"},
			"git\x00worktree\x00add\x00--detach\x00" + wt + "\x00" + worktreeTestStash: {stdout: ""},
			"git\x00diff\x00HEAD":                                                      {stdout: "", stderr: "fatal: bad object\n", fail: true},
			"git\x00worktree\x00remove\x00--force\x00" + wt:                            {stdout: ""},
		},
	}
	scriptEmptyBasePolicy(cmdr, worktreeTestHead)
	var human, diag bytes.Buffer
	var streamed []string
	_, err := RunLocal(context.Background(), worktreeReq(cmdr, &human, &diag, &streamed))
	if ref := requireRefusal(t, err, "diff-failed"); !strings.Contains(ref.Message, "git diff failed") {
		t.Errorf("refusal misses the diff cause: %q", ref.Message)
	}
	assertArgvContains(t, cmdr, []string{"git worktree remove --force " + wt})
	if got := human.String(); !strings.Contains(got, "worktree: "+wt) {
		t.Errorf("refused run misses the reported location:\n%s", got)
	}
}

func TestRunLocalWorktreeCanceledBeforeStart(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	cmdr := &scriptCommander{t: t, out: map[string]scriptResult{}}
	var human, diag bytes.Buffer
	var streamed []string
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := RunLocal(ctx, worktreeReq(cmdr, &human, &diag, &streamed))
	if ref := requireRefusal(t, err, "canceled"); !strings.Contains(ref.Message, "canceled") {
		t.Errorf("refusal misses the cancel cause: %q", ref.Message)
	}
	if len(cmdr.calls) != 0 {
		t.Errorf("canceled run spawns: %q", cmdr.calls)
	}
}
