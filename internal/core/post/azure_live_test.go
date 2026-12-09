package postcore

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/azure"
	"github.com/stainless-code/verdict/internal/core"
)

const (
	azureTestProject = "8d5b0f1e-3a77-4c0e-9d3b-0a1b2c3d4e5f"
	azureNewHead     = "cccccccccccccccccccccccccccccccccccccccc"

	azureWriteHeaders = "\x00--headers\x00Content-Type=application/json\x00--body\x00@" + bodyPlaceholder
	azureWriteResp    = "\x00--resource\x00499b84ac-1321-427f-aa17-267ca6975798\x00--url\x00"
	azurePatchThread  = "az\x00rest\x00--method\x00patch" + azureWriteResp + azureBase + "/threads/501?api-version=7.1" + azureWriteHeaders
	azurePostReply    = "az\x00rest\x00--method\x00post" + azureWriteResp + azureBase + "/threads/501/comments?api-version=7.1" + azureWriteHeaders
)

func azureScript(t *testing.T, routes map[string]scriptResult) *scriptCommander {
	t.Helper()
	return &scriptCommander{t: t, out: routes}
}

func resolve(t *testing.T, cmdr Commander, env map[string]string, pr, thread string) error {
	t.Helper()
	return azureHost{}.resolveThread(context.Background(), cmdr, env, "acme/app", pr, thread)
}

func TestAzureResolveWritesFixedToTheThread(t *testing.T) {
	t.Parallel()
	cmdr := azureScript(t, map[string]scriptResult{azurePatchThread: {stdout: `{"id":501,"status":"fixed"}`}})
	if err := resolve(t, cmdr, azureEnv(), "7", "501"); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if len(cmdr.bodies) != 1 || strings.Join(strings.Fields(cmdr.bodies[0]), "") != `{"status":"fixed"}` {
		t.Fatalf("bodies = %q, want one fixed status", cmdr.bodies)
	}
}

func TestAzureResolveReadsANumericAnswer(t *testing.T) {
	t.Parallel()
	cmdr := azureScript(t, map[string]scriptResult{azurePatchThread: {stdout: `{"id":501,"status":2}`}})
	if err := resolve(t, cmdr, azureEnv(), "7", "501"); err != nil {
		t.Fatalf("a numeric fixed status was refused: %v", err)
	}
}

func TestAzureResolveRefusesAnAnswerThatIsNotFixed(t *testing.T) {
	t.Parallel()
	for name, answer := range map[string]string{
		"active": `{"id":501,"status":"active"}`, "other thread": `{"id":502,"status":"fixed"}`,
		"no status": `{"id":501}`, "not json": `x`, "empty": ``,
	} {
		cmdr := azureScript(t, map[string]scriptResult{azurePatchThread: {stdout: answer}})
		if err := resolve(t, cmdr, azureEnv(), "7", "501"); err == nil {
			t.Errorf("%s: the answer was taken for a resolve", name)
		}
	}
}

func TestAzureResolveReportsAFailedWrite(t *testing.T) {
	t.Parallel()
	cmdr := azureScript(t, map[string]scriptResult{azurePatchThread: {stderr: "TF401027: no permission", fail: true}})
	err := resolve(t, cmdr, azureEnv(), "7", "501")
	if err == nil || !strings.Contains(err.Error(), "TF401027") {
		t.Fatalf("resolve = %v, want the host's own reason", err)
	}
}

type azureBadTarget struct {
	env    map[string]string
	pr     string
	thread string
	root   string
}

// TestAzureWritesCheckTheTargetBeforeAnyCall: a bad organization, pull request
// or thread must never spawn `az`, which would buy a token for it.
func TestAzureWritesCheckTheTargetBeforeAnyCall(t *testing.T) {
	t.Parallel()
	good := azureEnv()
	for name, tc := range map[string]azureBadTarget{
		"org off the allowlist": {map[string]string{azure.EnvOrg: "https://evil.example.com/acme"}, "7", "501", "1"},
		"no org":                {map[string]string{}, "7", "501", "1"},
		"pr not a number":       {good, "7/../8", "501", "1"},
		"pr zero":               {good, "0", "501", "1"},
		"thread traversal":      {good, "7", "501/../9", "1"},
		"thread zero":           {good, "7", "0", "1"},
		"thread not a number":   {good, "7", "x", "1"},
		"root not a number":     {good, "7", "501", "x"},
		"root zero":             {good, "7", "501", "0"},
	} {
		checkAzureBadTarget(t, name, tc)
	}
}

func checkAzureBadTarget(t *testing.T, name string, tc azureBadTarget) {
	t.Helper()
	cmdr := azureScript(t, nil)
	if tc.root == "1" && resolve(t, cmdr, tc.env, tc.pr, tc.thread) == nil {
		t.Errorf("%s: resolve was accepted", name)
	}
	if _, err := (azureHost{}).replyThread(context.Background(), cmdr, tc.env, "acme/app", tc.pr, tc.root, tc.thread, "hi"); err == nil {
		t.Errorf("%s: reply was accepted", name)
	}
	if len(cmdr.calls) != 0 {
		t.Errorf("%s: az was spawned with %q", name, cmdr.calls)
	}
}

func TestAzureWritesCheckTheRepoBeforeAnyCall(t *testing.T) {
	t.Parallel()
	for _, repo := range []string{"acme", "acme/", "/app", "acme/..", "../app", "acme/app/x"} {
		cmdr := azureScript(t, nil)
		if err := (azureHost{}).resolveThread(context.Background(), cmdr, azureEnv(), repo, "7", "501"); err == nil {
			t.Errorf("repo %q: resolve was accepted", repo)
		}
		if len(cmdr.calls) != 0 {
			t.Errorf("repo %q: az was spawned with %q", repo, cmdr.calls)
		}
	}
}

func TestAzureReplyAnswersTheRootComment(t *testing.T) {
	t.Parallel()
	cmdr := azureScript(t, map[string]scriptResult{azurePostReply: {stdout: `{"id":3,"content":"thanks"}`}})
	id, err := azureHost{}.replyThread(context.Background(), cmdr, azureEnv(), "acme/app", "7", "1", "501", "thanks")
	if err != nil || id != "3" {
		t.Fatalf("reply = %q, %v; want comment 3", id, err)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(cmdr.bodies[0]), &doc); err != nil {
		t.Fatalf("body: %v", err)
	}
	if doc["content"] != "thanks" || doc["parentCommentId"] != float64(1) || doc["commentType"] != float64(azureCommentTypeText) {
		t.Fatalf("body = %v, want the reply under comment 1", doc)
	}
}

func TestAzureReplyRefusesAnAnswerWithNoID(t *testing.T) {
	t.Parallel()
	for name, answer := range map[string]string{"no id": `{"content":"x"}`, "not json": `x`, "empty": ``} {
		cmdr := azureScript(t, map[string]scriptResult{azurePostReply: {stdout: answer}})
		if _, err := (azureHost{}).replyThread(context.Background(), cmdr, azureEnv(), "acme/app", "7", "1", "501", "x"); err == nil {
			t.Errorf("%s: the answer was taken for a reply", name)
		}
	}
}

func TestAzureReplyReportsAFailedWrite(t *testing.T) {
	t.Parallel()
	cmdr := azureScript(t, map[string]scriptResult{azurePostReply: {stderr: "TF401027: no permission", fail: true}})
	_, err := azureHost{}.replyThread(context.Background(), cmdr, azureEnv(), "acme/app", "7", "1", "501", "x")
	if err == nil || !strings.Contains(err.Error(), "TF401027") {
		t.Fatalf("reply = %v, want the host's own reason", err)
	}
}

// TestAzureReadRefusesATruncatedCapture: a capture cut at its cap is not a
// shorter answer, whatever the remainder parses as.
func TestAzureReadRefusesATruncatedCapture(t *testing.T) {
	t.Parallel()
	cmdr := &truncatingCommander{stdout: `{"count":0,"value":[]}`}
	if _, _, err := azureRead(context.Background(), cmdr, azureBase+"/threads?api-version=7.1"); err == nil {
		t.Fatal("a truncated capture was read")
	}
	if _, err := azureThreadList(context.Background(), cmdr, azure.Target{Org: azureOrg, Project: "acme", Repo: "app", PR: 7}); err == nil {
		t.Fatal("a truncated thread list was counted")
	}
}

type truncatingCommander struct{ stdout string }

func (c *truncatingCommander) LookPath(string) error { return nil }

func (c *truncatingCommander) Run(context.Context, *core.Command) (core.Result, error) {
	return core.Result{Stdout: c.stdout, StdoutTruncated: true}, nil
}

func TestAzureThreadListRefusesACountThatDisagrees(t *testing.T) {
	t.Parallel()
	cmdr := azureScript(t, map[string]scriptResult{azureThreadsRoute: {stdout: `{"count":2,"value":[{"id":1}]}`}})
	if _, err := azureThreadList(context.Background(), cmdr, azure.Target{Org: azureOrg, Project: "acme", Repo: "app", PR: 7}); err == nil {
		t.Fatal("a list shorter than its count was read")
	}
}

func TestOpenAzureChecksTheOrganizationBeforeAnyCall(t *testing.T) {
	t.Parallel()
	cmdr := azureScript(t, nil)
	if _, ref := OpenAzure(cmdr, map[string]string{azure.EnvOrg: "https://evil.example.com/acme"}, "acme/app", "7"); ref == nil {
		t.Fatal("an organization off the allowlist was opened")
	}
	if len(cmdr.calls) != 0 {
		t.Fatalf("az was spawned with %q", cmdr.calls)
	}
}

const (
	azureIterationsRoute  = azureReadPrefix + azureBase + "/iterations?api-version=7.1"
	azureStatusesRoute    = azureReadPrefix + azureBase + "/statuses?api-version=7.1"
	azureEvaluationsRoute = azureReadPrefix + azureOrg + "/acme/_apis/policy/evaluations?artifactId=" +
		"vstfs%3A%2F%2F%2FCodeReview%2FCodeReviewId%2F" + azureTestProject + "%2F7&$top=101&api-version=7.1-preview.1"
)

func azurePullDoc(merge, head string) string {
	return `{"status":"active","mergeStatus":"` + merge + `","isDraft":false,"lastMergeSourceCommit":{"commitId":"` + head + `"},` +
		`"repository":{"project":{"id":"` + azureTestProject + `"}},"createdBy":{"id":"author"}}`
}

func openAzure(t *testing.T, cmdr Commander) *AzurePR {
	t.Helper()
	pr, ref := OpenAzure(cmdr, azureEnv(), "acme/app", "7")
	if ref != nil {
		t.Fatal(ref)
	}
	return pr
}

func azureCIScript(t *testing.T, evals, statuses string) *AzurePR {
	t.Helper()
	cmdr := azureScript(t, map[string]scriptResult{
		azurePullRoute:        {stdout: azurePullDoc("succeeded", azureNewHead)},
		azureIterationsRoute:  {stdout: `{"count":1,"value":[{"id":4,"sourceRefCommit":{"commitId":"` + azureNewHead + `"}}]}`},
		azureStatusesRoute:    {stdout: statuses},
		azureEvaluationsRoute: {stdout: evals},
	})
	return openAzure(t, cmdr)
}

func TestAzureCIReadsEveryCheckOfTheHead(t *testing.T) {
	t.Parallel()
	evals := `{"count":1,"value":[{"status":"rejected","configuration":{"isEnabled":true,"isBlocking":true,"isDeleted":false,` +
		`"type":{"id":"` + "0609b952-1397-4640-95ec-e00a01b2c241" + `"},"settings":{"displayName":"build"}}}]}`
	pr := azureCIScript(t, evals, `{"count":0,"value":[]}`)
	doc, _, err := pr.Pull(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	checks, unknown, err := pr.CI(context.Background(), &doc)
	if err != nil || unknown != "" || len(checks) != 1 || checks[0].State != azure.CheckFail || checks[0].Name != "build" {
		t.Fatalf("CI = %+v, %q, %v; want one failing build", checks, unknown, err)
	}
}

func TestAzureCIRefusesCutOrShapelessReads(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ evals, statuses string }{
		"evaluation page full": {`{"count":100,"value":[` + strings.Repeat(`{},`, 99) + `{}]}`, `{"value":[]}`},
		"evaluation token":     {`{"continuationToken":"x","value":[]}`, `{"value":[]}`},
		"evaluation no list":   {`{}`, `{"value":[]}`},
		"status count short":   {`{"value":[]}`, `{"count":3,"value":[]}`},
		"status no list":       {`{"value":[]}`, `{}`},
	} {
		pr := azureCIScript(t, tc.evals, tc.statuses)
		doc, _, err := pr.Pull(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if checks, unknown, err := pr.CI(context.Background(), &doc); err == nil {
			t.Errorf("%s: read %+v %q", name, checks, unknown)
		}
	}
}

func TestAzureCIRefusesAPullThatNamesNoProject(t *testing.T) {
	t.Parallel()
	pr := azureCIScript(t, `{"value":[]}`, `{"value":[]}`)
	if _, _, err := pr.CI(context.Background(), &azure.PullDoc{Head: azureNewHead, MergeStatus: "succeeded"}); err == nil {
		t.Fatal("policies were read for a pull request with no project id")
	}
}

func TestAzureHeadIsTheIterationSourceOnly(t *testing.T) {
	t.Parallel()
	cmdr := azureScript(t, map[string]scriptResult{
		azureIterationsRoute: {stdout: `{"count":2,"value":[{"id":1,"sourceRefCommit":{"commitId":"` + azureHead +
			`"}},{"id":2,"sourceRefCommit":{"commitId":"` + azureNewHead + `"}}]}`},
	})
	pr := openAzure(t, cmdr)
	moved, _, err := pr.Head(context.Background(), &azure.PullDoc{Head: azureHead})
	if err != nil || moved != "" {
		t.Fatalf("a head older than the newest iteration read as %q, %v", moved, err)
	}
	tied, latest, err := pr.Head(context.Background(), &azure.PullDoc{Head: azureNewHead})
	if err != nil || tied != azureNewHead || latest.ID != 2 {
		t.Fatalf("the newest iteration's head read as %q (%+v), %v", tied, latest, err)
	}
}

func TestAzureChangedFilesTakeOnlyWholeCommits(t *testing.T) {
	t.Parallel()
	cmdr := azureScript(t, nil)
	pr := openAzure(t, cmdr)
	if _, err := pr.ChangedFiles(context.Background(), "HEAD~1", azureNewHead); err == nil {
		t.Fatal("a symbolic ref reached the compare")
	}
	if len(cmdr.calls) != 0 {
		t.Fatalf("az was spawned with %q", cmdr.calls)
	}
}

func TestAzureChangedFilesRefuseACutCompare(t *testing.T) {
	t.Parallel()
	url := azureReadPrefix + azureOrg + "/acme/_apis/git/repositories/app/diffs/commits?baseVersion=" + azureHead +
		"&baseVersionType=commit&targetVersion=" + azureNewHead + "&targetVersionType=commit&$top=1000&api-version=7.1"
	cmdr := azureScript(t, map[string]scriptResult{url: {stdout: `{"allChangesIncluded":false,"changes":[{"item":{"path":"/a.go"}}]}`}})
	pr := openAzure(t, cmdr)
	if files, err := pr.ChangedFiles(context.Background(), azureHead, azureNewHead); err == nil {
		t.Fatalf("a compare the host says it cut short was read: %v", files)
	}
}
