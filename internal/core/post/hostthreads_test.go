package postcore

import (
	"context"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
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
