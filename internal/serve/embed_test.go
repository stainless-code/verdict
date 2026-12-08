package serve

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/cli"
)

// TestEmbedVSCodeChangesOnlyFramingAndTheCookie pins the whole difference
// --embed-vscode makes: the editor's two schemes may frame the page, and the
// session cookie survives being third-party there. Every other directive and
// gate is the default server's.
func TestEmbedVSCodeChangesOnlyFramingAndTheCookie(t *testing.T) {
	t.Parallel()
	server, err := New(&Config{
		Layer: testLayer(writeFixture(t, fixtureFiles()), nil), Port: testPort, Token: testToken,
		Now: fixedNow, ReadOnly: true, EmbedVSCode: true,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ts := serveHandler(t, server)
	exchange := call(t, ts, http.MethodGet, "/?token="+testToken, "", nil)
	const wantPolicy = "default-src 'self'; script-src 'self'; style-src 'self'; " +
		"img-src 'self' data:; connect-src 'self'; base-uri 'none'; " +
		"form-action 'none'; frame-ancestors vscode-webview: vscode-file:"
	if got := exchange.header.Get("Content-Security-Policy"); got != wantPolicy {
		t.Errorf("CSP = %q, want %q", got, wantPolicy)
	}
	cookie := exchange.header.Get("Set-Cookie")
	for _, want := range []string{"Path=/v1", "HttpOnly", "Secure", "SameSite=None", "Partitioned"} {
		if !strings.Contains(cookie, want) {
			t.Errorf("Set-Cookie = %q, want %q", cookie, want)
		}
	}
	if got := call(t, ts, http.MethodGet, "/v1/health", "", nil); got.status != http.StatusUnauthorized {
		t.Errorf("unauthenticated health = %d, want 401", got.status)
	}
	foreign := bearer()
	foreign["Origin"] = "vscode-webview://abc"
	if got := call(t, ts, http.MethodGet, "/v1/health", "", foreign); got.status != http.StatusForbidden {
		t.Errorf("webview-origin health = %d, want 403", got.status)
	}
}

// TestEmbedVSCodeRefusesNonLoopback pins that a bind beyond loopback never
// serves a frameable page.
func TestEmbedVSCodeRefusesNonLoopback(t *testing.T) {
	t.Parallel()
	_, err := New(&Config{
		Layer: testLayer(t.TempDir(), nil), Host: "0.0.0.0", Port: testPort, Token: testToken,
		Now: fixedNow, EmbedVSCode: true,
	})
	if err == nil || !strings.Contains(err.Error(), "--embed-vscode needs a loopback --host") {
		t.Fatalf("New = %v, want the loopback refusal", err)
	}
	out := &syncBuffer{}
	runner := &cli.Runner{Cmd: "serve", Out: out, Human: out, Diag: out, JSONMode: true, Now: fixedNow, Effective: cli.Defaults()}
	code := Run(t.Context(), runner, []string{"--root", t.TempDir(), "--host", "0.0.0.0", "--embed-vscode"}, Request{})
	if code != cli.ExitRefused || !strings.Contains(out.String(), `"bad-flags"`) {
		t.Fatalf("Run = %d %s, want the bad-flags refusal", code, out.String())
	}
}
