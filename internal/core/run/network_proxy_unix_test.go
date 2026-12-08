//go:build unix

package run

import (
	"bufio"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/egress"
	"github.com/stainless-code/verdict/internal/hostsandbox"
)

// shippedLaunch is a shipped row's launch.
func shippedLaunch(t *testing.T, name string) *agentcatalog.Launch {
	t.Helper()
	for _, agent := range agentcatalog.All() {
		if agent.Name == name && agent.Launch != nil {
			return agent.Launch
		}
	}
	t.Fatalf("no shipped launch %q", name)
	return nil
}

// piHome is a home whose pi settings name proxy.
func piHome(t *testing.T, dir, proxy string) string {
	t.Helper()
	home := t.TempDir()
	writeUnder(t, home, dir+"/settings.json", `{"httpProxy":"`+proxy+`","defaultModel":"m"}`)
	return home
}

// chained is the proxy a launch of agent would chain through.
func chained(t *testing.T, agent string, env, host []string) string {
	t.Helper()
	box := &reviewBox{}
	if err := box.ownNetwork(shippedLaunch(t, agent), nil, env, host); err != nil {
		t.Fatal(err)
	}
	return hostsandbox.EnvLookup(box.upstreamEnv, "HTTPS_PROXY")
}

// TestPiKeepsTheProxyFromItsSettings: inside the sandbox its variables point
// at the relay, so a proxy it only had in settings.json is chained instead.
func TestPiKeepsTheProxyFromItsSettings(t *testing.T) {
	t.Parallel()
	const setting = "http://settings.test:3128"
	home := []string{"HOME=" + piHome(t, ".pi/agent", " "+setting+" ")}
	relocated := piHome(t, "elsewhere", setting)
	for name, tc := range map[string]struct {
		agent, want string
		env, host   []string
	}{
		"only the setting":          {agent: "pi", env: home, want: setting},
		"only HTTP_PROXY set":       {agent: "pi", env: home, host: []string{"HTTP_PROXY=http://plain.test"}, want: setting},
		"over ALL_PROXY, as pi":     {agent: "pi", env: home, host: []string{"ALL_PROXY=http://all.test"}, want: setting},
		"the environment wins":      {agent: "pi", env: home, host: []string{"HTTPS_PROXY=http://env.test"}, want: "http://env.test"},
		"an empty variable too":     {agent: "pi", env: home, host: []string{"https_proxy="}},
		"a relocated agent dir":     {agent: "pi", env: []string{"HOME=" + t.TempDir(), "PI_CODING_AGENT_DIR=" + relocated + "/elsewhere"}, want: setting},
		"no settings file":          {agent: "pi", env: []string{"HOME=" + t.TempDir()}},
		"another agent's launching": {agent: "claude", env: home},
	} {
		if got := chained(t, tc.agent, tc.env, tc.host); got != tc.want {
			t.Errorf("%s: chains %q, want %q", name, got, tc.want)
		}
	}
}

// TestPiRefusesASettingsProxyItCannotChain: going direct would route around
// the proxy the operator chose.
func TestPiRefusesASettingsProxyItCannotChain(t *testing.T) {
	t.Parallel()
	env := []string{"HOME=" + piHome(t, ".pi/agent", "socks5://me:secret@proxy.test:1080")}
	err := (&reviewBox{}).ownNetwork(shippedLaunch(t, "pi"), nil, env, nil)
	if err == nil || !strings.Contains(err.Error(), "httpProxy in pi's settings.json") {
		t.Fatalf("ownNetwork = %v, want a refusal naming the setting", err)
	}
	if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "proxy.test") {
		t.Errorf("the refusal quotes the operator's value: %v", err)
	}
}

// askLaunchProxy asks a launch's proxy for a tunnel, as its relay would.
func askLaunchProxy(t *testing.T, control *os.File, env []string, target string) {
	t.Helper()
	relay, err := url.Parse(hostsandbox.EnvLookup(env, "HTTPS_PROXY"))
	if err != nil || relay.User == nil {
		t.Fatalf("the launch's HTTPS_PROXY = %v, %v", relay, err)
	}
	password, _ := relay.User.Password()
	conn, err := egress.Dial(control)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := conn.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
		t.Fatal(err)
	}
	auth := base64.StdEncoding.EncodeToString([]byte(relay.User.Username() + ":" + password))
	if _, err := io.WriteString(conn, "CONNECT "+target+" HTTP/1.1\r\nHost: "+target+
		"\r\nProxy-Authorization: Basic "+auth+"\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
}

// TestLaunchProxyChainsWhatTheBoxResolved ties the resolved proxy to the one a
// launch actually runs.
func TestLaunchProxyChainsWhatTheBoxResolved(t *testing.T) {
	t.Parallel()
	asked := make(chan string, 1)
	operator := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked <- r.Host
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(operator.Close)
	st := &state{}
	box := &reviewBox{
		relayBinary: "verdict", egressHosts: []string{"192.0.2.7:443"},
		upstreamEnv: []string{"HTTPS_PROXY=" + operator.URL},
	}
	own, env, closeNetwork, err := st.network(t.Context(), box, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeNetwork("") })
	askLaunchProxy(t, own.control, env, "192.0.2.7:443")
	got := []string{}
	select {
	case host := <-asked:
		got = append(got, host)
	case <-time.After(15 * time.Second):
	}
	if !slices.Equal(got, []string{"192.0.2.7:443"}) {
		t.Errorf("the operator's proxy was asked %q", got)
	}
}
