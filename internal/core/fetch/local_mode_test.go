package fetchcore

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/core"
)

const (
	localTestHead = "cccccccccccccccccccccccccccccccccccccccc"
	localTestTree = "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
)

func localScriptReq(
	cmdr *scriptCommander, human, diag *bytes.Buffer, warnings *[]string,
	//nolint:gocritic // the helper mirrors the production API, which takes the flags by value
	env map[string]string, flags LocalFlags,
) *LocalRequest {
	root := ""
	read := core.ReadRequest{
		Runtime: &core.Runtime{
			Env:       env,
			Now:       func() time.Time { return fetchTestTime },
			Progress:  testProgress{warnings: warnings},
			Commander: cmdr,
		},
		Repo: "o/r",
		Pr:   "mine",
		Root: &root,
	}
	flags.HeadControls = true
	return &LocalRequest{
		ReadRequest: read,
		Flags:       flags,
		Effective:   core.Defaults(),
		Warnings:    []string{},
		Human:       human,
		Diag:        diag,
	}
}

const stagedRange = "\x00" + localTestHead + "\x00" + localTestTree

func stagedLocalCommander(t *testing.T, diff string) *scriptCommander {
	t.Helper()
	cmdr := &scriptCommander{
		t: t,
		out: map[string]scriptResult{
			"git\x00rev-parse\x00--is-inside-work-tree":                              {stdout: "true\n"},
			"git\x00branch\x00--show-current":                                        {stdout: "main\n"},
			"git\x00rev-parse\x00HEAD":                                               {stdout: localTestHead + "\n"},
			"git\x00write-tree":                                                      {stdout: localTestTree + "\n"},
			"git\x00diff" + stagedRange:                                              {stdout: diff},
			"git\x00diff\x00--no-renames\x00--name-only" + stagedRange:               {stdout: "a.txt\n"},
			"git\x00diff\x00--numstat" + stagedRange:                                 {stdout: "1\t1\ta.txt\n"},
			"git\x00ls-files\x00--others\x00--exclude-standard\x00--full-name\x00:/": {stdout: ""},
		},
	}
	scriptEmptyBasePolicy(cmdr, localTestHead)
	return cmdr
}

func scriptEmptyBasePolicy(cmdr *scriptCommander, base string) {
	cmdr.out["git\x00ls-tree\x00-lz\x00"+base+"\x00--\x00.verdict/config.json"] = scriptResult{stdout: ""}
	cmdr.out["git\x00ls-tree\x00-lz\x00"+base+"\x00--\x00.verdict/config.json\x00.verdict/kb.jsonl\x00.verdict/learnings.md"] = scriptResult{stdout: ""}
	cmdr.out["git\x00ls-tree\x00-r\x00--name-only\x00"+base+"\x00--\x00.verdict/overrides/"] = scriptResult{stdout: ""}
}

func scriptBasePolicy(cmdr *scriptCommander, base, body string) {
	entry := baseLsTree(base, body)
	cmdr.out["git\x00ls-tree\x00-lz\x00"+base+"\x00--\x00.verdict/config.json"] = scriptResult{stdout: entry}
	cmdr.out["git\x00show\x00"+base+":.verdict/config.json"] = scriptResult{stdout: body}
	cmdr.out["git\x00ls-tree\x00-lz\x00"+base+"\x00--\x00.verdict/config.json\x00.verdict/kb.jsonl\x00.verdict/learnings.md"] = scriptResult{stdout: entry}
	cmdr.out["git\x00ls-tree\x00-r\x00--name-only\x00"+base+"\x00--\x00.verdict/overrides/"] = scriptResult{stdout: ""}
}

func TestRunLocalSelectorExclusivity(t *testing.T) {
	cases := []struct {
		name  string
		flags LocalFlags
	}{
		{"range+base", LocalFlags{RangeSpec: "a..b", BaseRef: "main"}},
		{"range+staged", LocalFlags{RangeSpec: "a..b", Staged: true}},
		{"range+stash", LocalFlags{RangeSpec: "a..b", HasStash: true}},
		{"base+staged", LocalFlags{BaseRef: "main", Staged: true}},
		{"base+stash", LocalFlags{BaseRef: "main", HasStash: true}},
		{"staged+stash", LocalFlags{Staged: true, HasStash: true}},
		{"all four", LocalFlags{RangeSpec: "a..b", BaseRef: "main", Staged: true, HasStash: true}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assertExclusivityRefusal(t, &c.flags)
		})
	}
}

func assertExclusivityRefusal(t *testing.T, flags *LocalFlags) {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	cmdr := &scriptCommander{t: t, out: map[string]scriptResult{
		"git\x00rev-parse\x00--is-inside-work-tree": {stdout: "true\n"},
		"git\x00branch\x00--show-current":           {stdout: "main\n"},
	}}
	var human, diag bytes.Buffer
	var streamed []string
	_, err := RunLocal(context.Background(),
		localScriptReq(cmdr, &human, &diag, &streamed, nil, *flags))
	ref := requireRefusal(t, err, "bad-flags")
	if !strings.Contains(ref.Message, "mutually exclusive") {
		t.Errorf("refusal misses the exclusivity cause: %q", ref.Message)
	}
	if !strings.Contains(ref.Message, "--range") || !strings.Contains(ref.Message, "--stash") {
		t.Errorf("refusal does not name the selector set: %q", ref.Message)
	}
	if len(cmdr.calls) != 2 {
		t.Errorf("refusal spawned %q; want only the two repo probes", cmdr.calls)
	}
	if _, serr := os.Stat(filepath.Join(".verdict", "state", "local-mine")); !os.IsNotExist(serr) {
		t.Errorf("refusal wrote the bundle dir")
	}
}

const cleanStagedDiff = "diff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n@@ -1 +1 @@\n-a\n+b\n"

func stagedCleanRun(t *testing.T) *Response {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	cmdr := stagedLocalCommander(t, cleanStagedDiff)
	var human, diag bytes.Buffer
	var streamed []string
	resp, err := RunLocal(context.Background(),
		localScriptReq(cmdr, &human, &diag, &streamed, nil, LocalFlags{Staged: true}))
	if err != nil {
		t.Fatalf("RunLocal: %v", err)
	}
	return resp
}

func TestRunLocalStagedSingleSelector(t *testing.T) {
	resp := stagedCleanRun(t)
	if resp.Data == nil || resp.Data.Kind != modeStaged {
		t.Fatalf("data = %+v, want kind %q", resp.Data, modeStaged)
	}
	if resp.Data.BaseSHA != localTestHead || resp.Data.HeadSHA != localTestTree {
		t.Errorf("heads = %q %q, want %q %q", resp.Data.BaseSHA, resp.Data.HeadSHA, localTestHead, localTestTree)
	}
	assertSourceKind(t, modeStaged)
}

func TestRunLocalStagedBundleAndEnvelope(t *testing.T) {
	resp := stagedCleanRun(t)
	if raw, rerr := os.ReadFile(filepath.Join(".verdict", "state", "local-mine", "full.diff")); rerr != nil || string(raw) != cleanStagedDiff {
		t.Errorf("full.diff = %q, %v", raw, rerr)
	}
	if resp.Data.DiffBytes != int64(len(cleanStagedDiff)) {
		t.Errorf("diff_bytes = %d, want %d", resp.Data.DiffBytes, len(cleanStagedDiff))
	}
	if resp.Data.Hunks != 1 {
		t.Errorf("hunks = %d, want 1", resp.Data.Hunks)
	}
	for _, advisory := range []string{"no @@ hunks", "empty diff", "binary files skipped"} {
		if warningContains(resp.Warnings, advisory) {
			t.Errorf("warnings = %v, want no %q advisory for a one-hunk staged diff", resp.Warnings, advisory)
		}
	}
}

func assertSourceKind(t *testing.T, want string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(".verdict", "state", "local-mine", "source.json"))
	if err != nil {
		t.Fatalf("source.json: %v", err)
	}
	if !strings.Contains(string(raw), `"kind": "`+want+`"`) {
		t.Errorf("source.json misses kind %q:\n%s", want, raw)
	}
}

func TestRunLocalCapInclusiveAtBoundary(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	cmdr := stagedLocalCommander(t, capTestDiff)
	var human, diag bytes.Buffer
	var streamed []string
	env := map[string]string{"REVIEW_MAX_BYTES": strconv.Itoa(len(capTestDiff))}
	resp, err := RunLocal(context.Background(),
		localScriptReq(cmdr, &human, &diag, &streamed, env, LocalFlags{Staged: true}))
	if err != nil {
		t.Fatalf("RunLocal at exactly the cap: %v", err)
	}
	if resp.Data.Cap == nil {
		t.Fatal("an overridden cap does not ride the envelope")
	}
}

func TestRunLocalCapRefusesOneByteOver(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	capBytes := len(capTestDiff) - 1
	cmdr := stagedLocalCommander(t, capTestDiff)
	var human, diag bytes.Buffer
	var streamed []string
	env := map[string]string{"REVIEW_MAX_BYTES": strconv.Itoa(capBytes)}
	_, err := RunLocal(context.Background(),
		localScriptReq(cmdr, &human, &diag, &streamed, env, LocalFlags{Staged: true}))
	ref := requireRefusal(t, err, "diff-too-large")
	for _, want := range []string{strconv.Itoa(len(capTestDiff)), strconv.Itoa(capBytes)} {
		if !strings.Contains(ref.Message, want) {
			t.Errorf("refusal misses %q: %q", want, ref.Message)
		}
	}
	if len(ref.Candidates) == 0 {
		t.Errorf("refusal carries no split candidates")
	}
}

func TestRunLocalBinaryDiffWarnsNoHunks(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	binary := "diff --git a/img.png b/img.png\nBinary files a/img.png and b/img.png differ\n"
	cmdr := &scriptCommander{
		t: t,
		out: map[string]scriptResult{
			"git\x00rev-parse\x00--is-inside-work-tree":                              {stdout: "true\n"},
			"git\x00branch\x00--show-current":                                        {stdout: "main\n"},
			"git\x00rev-parse\x00HEAD":                                               {stdout: localTestHead + "\n"},
			"git\x00diff\x00HEAD":                                                    {stdout: binary},
			"git\x00diff\x00--no-renames\x00--name-only\x00HEAD":                     {stdout: "img.png\n"},
			"git\x00diff\x00--numstat\x00HEAD":                                       {stdout: "-\t-\timg.png\n"},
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
	if !warningContains(resp.Warnings, "no @@ hunks — binary/mode-only changes") {
		t.Errorf("warnings = %v, want the no-hunks advisory", resp.Warnings)
	}
	if !warningContains(resp.Warnings, "binary files skipped, no hunks") {
		t.Errorf("warnings = %v, want the binary-files advisory", resp.Warnings)
	}
	if warningContains(resp.Warnings, "empty diff") {
		t.Errorf("warnings = %v, want no empty-diff warning for a non-empty diff", resp.Warnings)
	}
}

func TestRunLocalEmptyDiffWarns(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	cmdr := &scriptCommander{
		t: t,
		out: map[string]scriptResult{
			"git\x00rev-parse\x00--is-inside-work-tree":                              {stdout: "true\n"},
			"git\x00branch\x00--show-current":                                        {stdout: "main\n"},
			"git\x00rev-parse\x00HEAD":                                               {stdout: localTestHead + "\n"},
			"git\x00diff\x00HEAD":                                                    {stdout: ""},
			"git\x00diff\x00--no-renames\x00--name-only\x00HEAD":                     {stdout: ""},
			"git\x00diff\x00--numstat\x00HEAD":                                       {stdout: ""},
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
	if !warningContains(resp.Warnings, "empty diff (0 bytes)") {
		t.Errorf("warnings = %v, want the empty-diff advisory", resp.Warnings)
	}
	if warningContains(resp.Warnings, "no @@ hunks") {
		t.Errorf("warnings = %v, want no no-hunks advisory on an empty diff", resp.Warnings)
	}
	if warningContains(resp.Warnings, "paths filter matched nothing") {
		t.Errorf("warnings = %v, want no paths-filter advisory without --paths", resp.Warnings)
	}
	if resp.Data.Files != 0 || resp.Data.DiffBytes != 0 || resp.Data.Hunks != 0 {
		t.Errorf("stats = %+v, want all zero", resp.Data)
	}
}

func TestBinarySkippedNeedsBothSidesBinary(t *testing.T) {
	rows := "-\t-\timg.png\n-\t3\thalf.txt\n3\t-\thalf.bin\n12\t4\tnotes.txt\n"
	if got := binarySkipped(rows); !slices.Equal(got, []string{"img.png"}) {
		t.Errorf("binarySkipped = %v, want [img.png]", got)
	}
}
