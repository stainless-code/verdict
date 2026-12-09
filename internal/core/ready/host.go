package readycore

import (
	"context"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/readcommon"
)

// readyHost is one provider's live-read surface: the PR-state and CI-check
// reads the advisory joins with the shared thread read. Provider selection
// stays one table lookup so a new host adds a row, never a host-name branch
// at a call site.
type readyHost struct {
	live   func(context.Context, *state, string) *core.RefusalError
	checks func(context.Context, *state) error
}

// Shared refusal codes and state words: one spelling across both hosts so
// the wire keeps a single vocabulary.
const (
	codeThreadsFailed = "threads-failed"
	kindSignalUnknown = "signal-unknown"
	stateOpen         = "OPEN"
)

var readyHosts = map[string]readyHost{
	providerGitHub:    {live: githubLive, checks: githubChecks},
	providerGitLab:    {live: gitlabLive, checks: gitlabChecks},
	providerBitbucket: {live: bitbucketLive, checks: bitbucketChecks},
	providerForgejo:   {live: forgejoLive, checks: forgejoChecks},
	providerAzure:     {live: azureLive, checks: azureChecks},
}

// readyHostFor resolves the live-read surface for one provider: false
// names a host verdict cannot advise on yet.
func readyHostFor(prov string) (readyHost, bool) {
	host, ok := readyHosts[prov]
	return host, ok
}

// readyHost gates the advisory on the bundle kind: a host outside the
// table refuses typed naming the host.
func (st *state) readyHost(dir string) (readyHost, *core.RefusalError) {
	prov, present := readcommon.OpenBundle(dir).ProviderMarker()
	if !present {
		prov = providerGitHub
	}
	if host, ok := readyHostFor(prov); ok {
		st.provider = prov
		return host, nil
	}
	return readyHost{}, st.withWarnings(&core.RefusalError{
		Code: "provider-unimplemented",
		Message: core.Msgf("ready on %s is not implemented yet (no live reads for it — "+
			"supported hosts: %s)", prov, strings.Join(core.ReadyProviders(), ", ")),
	})
}
