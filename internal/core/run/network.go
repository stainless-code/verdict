package run

import (
	"context"
	"os"
	"slices"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/egress"
	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/jq"
)

// relaySocketPlaceholder is the per-launch socket in a --print render.
const relaySocketPlaceholder = "{egress-socket}"

// minUnprivilegedPort is the lowest port the relay can listen on: it holds no
// capability inside its namespace.
const minUnprivilegedPort = 1024

// ownNetwork resolves what a Linux launch's proxy allows and the binary the
// sandbox runs as its relay.
func (b *reviewBox) ownNetwork(def *agentcatalog.Launch, extra []string) error {
	for _, port := range b.loopbackPorts {
		if port < minUnprivilegedPort {
			return &policyError{err: jq.NewErrf("sandbox.loopback_ports lists %d, and on Linux the review sandbox "+
				"can only forward ports from %d up; move the service to a higher port", port, minUnprivilegedPort)}
		}
	}
	for _, entry := range slices.Concat(def.EgressHosts, extra) {
		address, why := agentcatalog.EgressHost(entry)
		if why != "" {
			return &policyError{err: jq.NewErrf("the egress host %q %s", entry, why)}
		}
		b.egressHosts = append(b.egressHosts, address)
	}
	self, err := os.Executable()
	if err != nil {
		return &policyError{err: jq.Sealed("name verdict's own binary for the sandbox's relay", err)}
	}
	b.relayBinary, b.relaySocket, b.egressEnv = self, relaySocketPlaceholder, def.EgressEnv
	return nil
}

// network opens one launch's way out of its network namespace: a proxy of its
// own, a copy of the box that mounts its socket, and the environment that
// points the agent's clients at the relay. closeNetwork ends the proxy and,
// for a named agent, warns about what it turned away. A box that shares no
// namespace comes back as it was.
func (st *state) network(ctx context.Context, box *reviewBox, env []string,
) (launch *reviewBox, launchEnv []string, closeNetwork func(agent string), err error) {
	if box.relayBinary == "" {
		return box, env, func(string) {}, nil
	}
	proxy, err := egress.Start(ctx, egress.Config{
		Allow: box.egressHosts, LoopbackPorts: box.loopbackPorts, Env: st.req.Environ,
	})
	if err != nil {
		return nil, nil, nil, err //nolint:wrapcheck // the proxy's message is the refusal's reason
	}
	own := *box
	own.relaySocket = proxy.Socket()
	launchEnv = egress.Env(hostsandbox.OverrideEnv(env, box.egressEnv), proxy.Token(), box.loopbackPorts)
	return &own, launchEnv, st.closeProxy(proxy), nil
}

func (st *state) closeProxy(proxy *egress.Proxy) func(agent string) {
	return func(agent string) {
		refused := proxy.Refused()
		if err := proxy.Close(); err != nil {
			st.warn(core.Msgf("review sandbox cleanup: the egress proxy was not fully closed (%v)", err))
		}
		if agent != "" && len(refused) > 0 {
			st.warn(core.Msgf("the review sandbox refused %s a connection to %s; add a host under "+
				"sandbox.egress_hosts in your settings only if your model setup needs it", agent, capList(refused)))
		}
	}
}

// wrapLaunch opens the launch's network and wraps its argv in the box that
// mounts it. closeNetwork is the caller's to run when err is nil.
func (st *state) wrapLaunch(ctx context.Context, box *reviewBox, env []string,
	wrap func(*reviewBox) ([]string, error),
) (wrapped, launchEnv []string, closeNetwork func(agent string), err error) {
	own, launchEnv, closeNetwork, err := st.network(ctx, box, env)
	if err != nil {
		return nil, nil, nil, err
	}
	wrapped, err = wrap(own)
	if err != nil {
		closeNetwork("")
		return nil, nil, nil, err
	}
	return wrapped, launchEnv, closeNetwork, nil
}
