package run

import (
	"cmp"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/egress"
	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/jq"
)

// minUnprivilegedPort is the lowest port the relay can listen on: it holds no
// capability inside its namespace.
const minUnprivilegedPort = 1024

// ownNetwork resolves what a Linux launch's proxy allows, what it chains
// through, and the binary the sandbox runs as its relay. env is the launch's
// and host the operator's: a proxy there that cannot be chained refuses here,
// so --print says what a launch would do.
func (b *reviewBox) ownNetwork(def *agentcatalog.Launch, extra, env, host []string) error {
	chain, err := upstreamEnv(def, env, host)
	if err := cmp.Or(err, relayable(b.loopbackPorts)); err != nil {
		return &policyError{err: err}
	}
	b.upstreamEnv = chain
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
	b.relayBinary, b.egressEnv = self, def.EgressEnv
	return nil
}

// upstreamEnv is the environment whose proxy the launch's own proxy chains
// through: the operator's, or, where they set no HTTPS proxy and the agent
// takes one from its settings, that setting — which the relay's variables
// would otherwise override inside the sandbox. It refuses one that cannot be
// chained.
func upstreamEnv(def *agentcatalog.Launch, env, host []string) ([]string, error) {
	value := settingProxy(def, env)
	if value == "" || slices.ContainsFunc(host, setsHTTPSProxy) {
		return host, egress.CheckEnv(host) //nolint:wrapcheck // the proxy's message is the refusal's reason
	}
	chain := append(slices.Clone(host), "HTTPS_PROXY="+value)
	if err := egress.CheckEnv(chain); err != nil {
		at := def.ProxySetting
		return nil, jq.NewErrf("%s in %s's %s, read as HTTPS_PROXY: %v", at.Key, def.Name, at.File, err)
	}
	return chain, nil
}

// setsHTTPSProxy reports either spelling, empty included: a client that fills
// in only an unset variable leaves an empty one alone.
func setsHTTPSProxy(entry string) bool {
	name, _, _ := strings.Cut(entry, inlineValue)
	return name == "HTTPS_PROXY" || name == "https_proxy"
}

// settingProxy reads the proxy from the file the launch's throwaway home is
// seeded from, "" when it names none. A file that cannot be read safely names
// none here and refuses the launch when it is copied.
func settingProxy(def *agentcatalog.Launch, env []string) string {
	at := def.ProxySetting
	if at == nil {
		return ""
	}
	var settings map[string]any
	for _, v := range def.StateEphemeral {
		if json.Unmarshal(seededSetting(v, *at, env), &settings) == nil {
			break
		}
	}
	value, _ := settings[at.Key].(string) //nolint:errcheck // any other type names no proxy
	return strings.TrimSpace(value)
}

// seededSetting is the proxy's file as the copy would keep it, that key alone.
func seededSetting(v agentcatalog.EphemeralVar, at agentcatalog.SeedKey, env []string) []byte {
	home, ok := hostsandbox.Home(env)
	if !ok || !filepath.IsAbs(home) {
		return nil
	}
	source, err := ephemeralSource(v, home, env)
	if err != nil {
		return nil
	}
	root, err := openSource(source)
	if err != nil {
		return nil
	}
	defer func() { _ = root.Close() }()
	raw, err := readSeed(root, filepath.FromSlash(at.File))
	if err != nil || raw == nil {
		return nil
	}
	return filterSeed(at.File, raw, []string{at.Key})
}

// relayable reports a listed port the relay could not listen on.
func relayable(ports []int) error {
	for _, port := range ports {
		if port < minUnprivilegedPort {
			return jq.NewErrf("sandbox.loopback_ports lists %d, and on Linux the review sandbox "+
				"can only forward ports from %d up; move the service to a higher port", port, minUnprivilegedPort)
		}
	}
	return nil
}

// network opens one launch's way out of its network namespace: a proxy of its
// own, a copy of the box that passes on its descriptor, and the environment
// that points the agent's clients at the relay. closeNetwork ends the proxy
// and, for a named agent, warns about what it turned away. A box that shares
// no namespace comes back as it was.
func (st *state) network(ctx context.Context, box *reviewBox, env []string,
) (launch *reviewBox, launchEnv []string, closeNetwork func(agent string), err error) {
	if box.relayBinary == "" {
		return box, env, func(string) {}, nil
	}
	proxy, err := egress.Start(ctx, egress.Config{
		Allow: box.egressHosts, LoopbackPorts: box.loopbackPorts, Env: box.upstreamEnv,
	})
	if err != nil {
		return nil, nil, nil, err //nolint:wrapcheck // the proxy's message is the refusal's reason
	}
	own := *box
	own.control = proxy.Control()
	launchEnv = egress.Env(hostsandbox.OverrideEnv(env, box.egressEnv), proxy.Token(), box.loopbackPorts)
	return &own, launchEnv, st.closeProxy(proxy), nil
}

func (st *state) closeProxy(proxy *egress.Proxy) func(agent string) {
	return func(agent string) {
		refused, overflowed := proxy.Refused(), proxy.Overflowed()
		if err := proxy.Close(); err != nil {
			st.warn(core.Msgf("review sandbox cleanup: the egress proxy was not fully closed (%v)", err))
		}
		if agent != "" {
			st.warnTurnedAway(agent, refused, overflowed)
		}
	}
}

func (st *state) warnTurnedAway(agent string, refused []string, overflowed int) {
	if len(refused) > 0 {
		st.warn(core.Msgf("the review sandbox refused %s a connection to %s; add a host under "+
			"sandbox.egress_hosts in your settings only if your model setup needs it", agent, capList(refused)))
	}
	if overflowed > 0 {
		st.warn(core.Msgf("the review sandbox turned away %d connection(s) from %s: it held as many at once "+
			"as one launch may", overflowed, agent))
	}
}

// wrappedLaunch is one launch inside its own network: the box that passes on
// the proxy's descriptor, the argv it wraps, and the environment.
type wrappedLaunch struct {
	box   *reviewBox
	close func(agent string)
	argv  []string
	env   []string
}

// wrapLaunch opens the launch's network and wraps its argv in the box that
// passes it on. The result's close is the caller's to run when err is nil.
func (st *state) wrapLaunch(ctx context.Context, box *reviewBox, env []string,
	wrap func(*reviewBox) ([]string, error),
) (*wrappedLaunch, error) {
	own, launchEnv, closeNetwork, err := st.network(ctx, box, env)
	if err != nil {
		return nil, err
	}
	argv, err := wrap(own)
	if err != nil {
		closeNetwork("")
		return nil, err
	}
	return &wrappedLaunch{box: own, close: closeNetwork, argv: argv, env: launchEnv}, nil
}
