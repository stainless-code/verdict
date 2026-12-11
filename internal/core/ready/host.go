package readycore

import (
	"context"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/readcommon"
)

type readyHost struct {
	live   func(context.Context, *state, string) *core.RefusalError
	checks func(context.Context, *state) error
}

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

func readyHostFor(prov string) (readyHost, bool) {
	host, ok := readyHosts[prov]
	return host, ok
}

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
