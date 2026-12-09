package fetchcore

import (
	"context"
	"testing"

	"github.com/stainless-code/verdict/internal/azure"
	"github.com/stainless-code/verdict/internal/core"
)

const azureThreadsCall = "az\x00rest\x00--method\x00get\x00--resource\x00499b84ac-1321-427f-aa17-267ca6975798\x00--url\x00" +
	"https://example.invalid/acme/_apis/git/repositories/app/pullRequests/7/threads?api-version=7.1\x00--query\x00value\x00-o\x00json"

var azureThreadsTarget = azure.Target{Org: "https://example.invalid", Project: "acme", Repo: "app", PR: 7}

// azureUnreadableThreads are the answers an exit-0 `az rest` can give that are
// not the thread list: none may read as a pull request with no threads.
var azureUnreadableThreads = map[string]string{
	"empty": ``, "null": `null`, "an object": `{"value":[]}`, "not json": `<html>`, "cut array": `[{"id":1},{"id":`,
	"scalars": `[1,2]`, "a scalar among threads": `[{"id":1,"comments":[]},7]`, "a null row": `[null]`,
}

// TestAzureThreadsReadRefusesWhatIsNotAList: the threads verb reports a read
// that answered with something else as an error, so the feed is marked
// truncated instead of passing for an empty one.
func TestAzureThreadsReadRefusesWhatIsNotAList(t *testing.T) {
	t.Parallel()
	for name, answer := range azureUnreadableThreads {
		s, _ := newTestSession(&scriptCommander{t: t, out: map[string]scriptResult{azureThreadsCall: {stdout: answer}}})
		if raw, truncated, err := azureThreadsRead(context.Background(), s, azureThreadsTarget); err == nil || !truncated {
			t.Errorf("%s: read %q, truncated %v, err %v", name, raw, truncated, err)
		}
	}
	s, _ := newTestSession(&scriptCommander{t: t, out: map[string]scriptResult{azureThreadsCall: {stdout: `[]`}}})
	if raw, truncated, err := azureThreadsRead(context.Background(), s, azureThreadsTarget); err != nil || truncated || raw != `[]` {
		t.Errorf("an empty list read %q, truncated %v, err %v", raw, truncated, err)
	}
}

// TestAzureFetchThreadsMarkAnUnreadableAnswerTruncated: the same answers
// reach threads.json as a truncated feed with a warning, never as a complete
// empty one.
func TestAzureFetchThreadsMarkAnUnreadableAnswerTruncated(t *testing.T) {
	t.Parallel()
	for name, answer := range azureUnreadableThreads {
		dir := t.TempDir()
		s, warns := newTestSession(&scriptCommander{t: t, out: map[string]scriptResult{azureThreadsCall: {stdout: answer}}})
		conn := &azureConn{target: azureThreadsTarget}
		if err := azureThreads(context.Background(), s, dir, conn, "7"); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := hostTruncated(t, dir); got != "true" {
			t.Errorf("%s: threads.json truncated = %s, want true", name, got)
		}
		assertWarning(t, *warns, "azure review-thread read failed")
	}
}

// TestAzureThreadsReadRefusesATruncatedCapture: a capture cut at its cap is not
// a shorter list.
func TestAzureThreadsReadRefusesATruncatedCapture(t *testing.T) {
	t.Parallel()
	cmdr := &truncatedCommander{stdout: `[{"id":1,"comments":[]}]`}
	s, _ := newTestSession(cmdr)
	if raw, truncated, err := azureThreadsRead(context.Background(), s, azureThreadsTarget); err == nil || !truncated {
		t.Fatalf("read %q, truncated %v, err %v", raw, truncated, err)
	}
}

type truncatedCommander struct{ stdout string }

func (c *truncatedCommander) Run(context.Context, *core.Command) (core.Result, error) {
	return core.Result{Stdout: c.stdout, StdoutTruncated: true}, nil
}

func (*truncatedCommander) LookPath(string) error { return nil }
