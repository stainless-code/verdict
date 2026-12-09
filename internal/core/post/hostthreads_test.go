package postcore

import (
	"context"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	threadscore "github.com/stainless-code/verdict/internal/core/threads"
	"github.com/stainless-code/verdict/internal/readcommon"
)

// ghThreadsKey scripts the first page of the shared GitHub thread read.
func ghThreadsKey(pr string) string {
	return "gh\x00" + strings.Join(readcommon.ReviewThreadsArgv("acme", "app", pr, ""), "\x00")
}

// TestHostThreadsMissingCommander: with nothing to run the read through, it
// fails instead of spawning a host CLI directly or answering with no threads.
func TestHostThreadsMissingCommander(t *testing.T) {
	t.Parallel()
	for _, provider := range []string{providerGitHub, providerGitLab, providerForgejo, providerBitbucket, providerAzure} {
		threads, _, err := HostThreads(context.Background(), nil, nil, provider, "acme/app", "7")
		if err == nil || threads != nil {
			t.Errorf("%s: HostThreads(nil commander) = %v, %v; want an error", provider, threads, err)
		}
	}
}

// TestHostThreadsRefusesAHostWithNoRead: a fetch-only or unknown host is not
// answered by another host's reader.
func TestHostThreadsRefusesAHostWithNoRead(t *testing.T) {
	t.Parallel()
	for _, provider := range []string{"gitcafe", "gitea", ""} {
		cmdr := &scriptCommander{t: t, out: map[string]scriptResult{}}
		if threads, _, err := HostThreads(context.Background(), cmdr, nil, provider, "acme/app", "7"); err == nil {
			t.Errorf("%q: read %v; want an error", provider, threads)
		}
		if len(cmdr.calls) != 0 || core.CapabilitiesFor(provider).Post {
			t.Errorf("%q: calls = %q; want none", provider, cmdr.calls)
		}
	}
}

// TestHostThreadsReadsAnEmptyListAsNoThreads: each host's own empty list is an
// answer, so refusing an unreadable one must not refuse a quiet pull request.
func TestHostThreadsReadsAnEmptyListAsNoThreads(t *testing.T) {
	t.Parallel()
	for provider, answer := range map[string]restThreads{
		providerForgejo:   forgejoThreadsAnswer(`[]`),
		providerBitbucket: bitbucketThreadsAnswer(`{"values":[]}`),
		providerAzure:     azureThreadsAnswer(`{"count":0,"value":[]}`),
	} {
		threads, err := answer.read(t, provider)
		if err != nil || len(threads) != 0 {
			t.Errorf("%s: HostThreads = %v, %v; want no threads", provider, threads, err)
		}
	}
}

// TestHostThreadsRefusesAnAnswerThatIsNoList covers the hosts the parity
// harness does not drive.
func TestHostThreadsRefusesAnAnswerThatIsNoList(t *testing.T) {
	t.Parallel()
	for name, answer := range map[string]restThreads{
		"forgejo empty":       forgejoThreadsAnswer(``),
		"forgejo null":        forgejoThreadsAnswer(`null`),
		"bitbucket empty":     bitbucketThreadsAnswer(``),
		"bitbucket no values": bitbucketThreadsAnswer(`{}`),
		"bitbucket numeric":   bitbucketThreadsAnswer(`{"values":[],"next":2}`),
		"bitbucket object":    bitbucketThreadsAnswer(`{"values":[],"next":{"href":"x"}}`),
		"azure empty":         azureThreadsAnswer(``),
		"azure no value":      azureThreadsAnswer(`{"count":0}`),
	} {
		provider, _, _ := strings.Cut(name, " ")
		if threads, err := answer.read(t, provider); err == nil {
			t.Errorf("%s: read %v without an error", name, threads)
		}
	}
}

// restThreads is one REST host's scripted thread read.
type restThreads struct {
	env map[string]string
	out map[string]scriptResult
}

func (r restThreads) read(t *testing.T, provider string) ([]threadscore.Live, error) {
	t.Helper()
	cmdr := &scriptCommander{t: t, out: r.out}
	threads, _, err := HostThreads(context.Background(), cmdr, r.env, provider, "acme/app", "7")
	return threads, err
}

func forgejoThreadsAnswer(comments string) restThreads {
	return restThreads{env: forgejoEnv(), out: map[string]scriptResult{
		forgejoReviewsPage(1):        forgejoReviewList(1, `[{"id":301,"state":"COMMENT"}]`),
		forgejoReviewComments("301"): {stdout: comments},
	}}
}

func bitbucketThreadsAnswer(page string) restThreads {
	return restThreads{env: bitbucketEnv(), out: map[string]scriptResult{bitbucketListRoute: {stdout: page}}}
}

func azureThreadsAnswer(list string) restThreads {
	return restThreads{env: azureEnv(), out: map[string]scriptResult{azureThreadsRoute: {stdout: list}}}
}
