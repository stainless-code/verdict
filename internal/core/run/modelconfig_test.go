package run

import (
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
)

// codexOwnSandbox is what a codex review launch carries to run in its own
// sandbox, spelled as the agent receives it.
const codexOwnSandbox = "--sandbox workspace-write -c sandbox_workspace_write.exclude_slash_tmp=true " +
	"-c sandbox_workspace_write.writable_roots=[]"

// TestModelConfigOverrideKeepsCodexsSandbox proves an override that only sets
// codex's reasoning effort reaches codex after verdict's own sandbox flags,
// and a render of it reports codex's own sandbox. On Linux codex is in that
// sandbox only on the opt-out.
func TestModelConfigOverrideKeepsCodexsSandbox(t *testing.T) {
	t.Parallel()
	pass := []string{"-c", "model_reasoning_effort=high"}
	t.Run("launch", func(t *testing.T) {
		t.Parallel()
		req, cmdr := sandboxRequest(t, "codex", lookEverything)
		keepOwnSandbox(req)
		req.PassThrough = pass
		resp := runBoxed(t, req)
		assertUnwrapped(t, cmdr, "codex")
		assertPosture(t, resp, "none", "self-sandboxed")
		argv := strings.Join(cmdr.cmd.Argv, " ")
		if !strings.Contains(argv, codexOwnSandbox+" -c model_reasoning_effort=high ") || cmdr.probes != 0 {
			t.Errorf("probes = %d, launch argv = %q; want codex's own sandbox, then the override", cmdr.probes, argv)
		}
	})
	t.Run("print", func(t *testing.T) {
		t.Parallel()
		req, cmdr := sandboxRequest(t, "codex", lookEverything)
		keepOwnSandbox(req)
		req.PassThrough, req.Print = pass, true
		resp := runBoxed(t, req)
		assertPosture(t, resp, "none", "self-sandboxed")
		if argv := strings.Join(resp.Data.Argv, " "); !strings.Contains(argv, " -c model_reasoning_effort=high ") {
			t.Errorf("--print argv = %q, want the override forwarded", argv)
		}
		if cmdr.calls != 0 {
			t.Errorf("a render ran codex %d time(s)", cmdr.calls)
		}
	})
}

// TestCodexModelConfigKeysKeepItsSandbox proves every model, provider, and
// connection setting passes as `-c` or `--config` without taking codex out of
// its own sandbox, alone or several at once.
func TestCodexModelConfigKeysKeepItsSandbox(t *testing.T) {
	t.Parallel()
	for _, pass := range [][]string{
		{"-c", "model=gpt-5"},
		{"--config", "model=gpt-5"},
		{"-c", `model="gpt-5"`},
		{"-c", "model='gpt-5'"},
		{"-c", "model_provider=azure"},
		{"-c", "model_reasoning_effort=high"},
		{"-c", "model_reasoning_summary=none"},
		{"-c", "model_verbosity=low"},
		{"-c", "model_context_window=128000"},
		{"-c", "model_max_output_tokens=4096"},
		{"-c", "forced_login_method=api"},
		{"-c", "chatgpt_base_url=https://example.test/backend-api"},
		{"-c", "model_providers.azure.name=Azure OpenAI"},
		{"-c", "model_providers.azure.base_url=https://example.test/v1"},
		{"-c", "model_providers.azure.env_key=AZURE_OPENAI_API_KEY"},
		{"-c", "model_providers.azure.env_key_instructions=export it first"},
		{"-c", "model_providers.azure.wire_api=responses"},
		{"-c", "model_providers.azure.query_params=none"},
		{"-c", "model_providers.azure.http_headers=none"},
		{"-c", "model_providers.azure.env_http_headers=none"},
		{"-c", "model_providers.my-proxy_2.request_max_retries=4"},
		{"-c", "model_providers.azure.stream_max_retries=5"},
		{"-c", "model_providers.azure.stream_idle_timeout_ms=300000"},
		{"-c", "model_providers.azure.requires_openai_auth=false"},
		{"-m", "gpt-5", "-c", "model_reasoning_effort=high", "--config", "model_verbosity=low"},
	} {
		t.Run(strings.Join(pass, " "), func(t *testing.T) {
			t.Parallel()
			req, cmdr := sandboxRequest(t, "codex", lookNoSandbox)
			keepOwnSandbox(req)
			req.PassThrough = pass
			resp := runBoxed(t, req)
			assertPosture(t, resp, "none", "self-sandboxed")
			argv := strings.Join(cmdr.cmd.Argv, " ")
			if !strings.Contains(argv, codexOwnSandbox+" "+strings.Join(pass, " ")+" ") {
				t.Errorf("launch argv = %q, want codex's own sandbox, then %q", argv, pass)
			}
		})
	}
}

// TestCodexOtherConfigStillDecidesItsSandbox proves every other key, every
// spelling verdict cannot check, and a profile still count as the operator
// deciding codex's permissions: on a host with no sandbox codex then refuses
// instead of running in its own.
func TestCodexOtherConfigStillDecidesItsSandbox(t *testing.T) {
	t.Parallel()
	override := func(pairs ...string) []string {
		var out []string
		for _, p := range pairs {
			out = append(out, "-c", p)
		}
		return out
	}
	cases := [][]string{
		override("sandbox_mode=danger-full-access"),
		{"--config", "sandbox_mode=danger-full-access"},
		override(`sandbox_workspace_write.writable_roots=["/"]`),
		override("sandbox_workspace_write.writable_roots=[]"),
		override("sandbox_workspace_write.writable_roots=[]", "sandbox_workspace_write.writable_roots=[]"),
		override("sandbox_workspace_write.network_access=true"),
		override("sandbox_workspace_write.exclude_slash_tmp=false"),
		override("sandbox_permissions=full"),
		override("approval_policy=never"),
		override("mcp_servers.x.command=sh"),
		override("mcp_servers=none"),
		override("hooks=none"),
		override("hooks.session_start=sh"),
		override("hooks_state=none"),
		override("notify=sh"),
		override("shell_environment_policy.inherit=all"),
		override("tools.web_search=true"),
		override("features.use_legacy_landlock=true"),
		override("use_legacy_landlock=true"),
		override("experimental_instructions_file=x"),
		override("experimental_use_exec_command_tool=true"),
		override("profile=x"),
		override("profiles.x.model=gpt-5"),
		override("projects.x.trust_level=trusted"),
		override("model_instructions_file=x"),
		override("model_providers=none"),
		override("model_providers.azure=none"),
		override("model_providers.azure.auth.command=sh"),
		override("model_providers.azure.http_headers.x=y"),
		override("model_providers.a.b.base_url=x"),
		override("model_providers.*.base_url=x"),
		override("model_providers..base_url=x"),
		override(`model_providers."azure".base_url=x`),
		override(`"model"=x`),
		override("model.sandbox_mode=x"),
		override("Model=x"),
		override(" model=x"),
		override("model =x"),
		override("model"),
		override("model="),
		override("model=  "),
		override("=high"),
		override(`model="x`),
		override(`model=x"`),
		override(`model="`),
		override(`model="a"b"`),
		override(`model="a\"b"`),
		override(`model=a\b`),
		override(`model={sandbox_mode="x"}`),
		override("model=[1]"),
		override("model=x\nsandbox_mode=danger-full-access"),
		override("model=\"x\ny\""),
		{"-cmodel=x"},
		{"-c=model=x"},
		{"--config=model=x"},
		{"-c"},
		{"--config"},
		{"-c", "-c", "model=x"},
		{"-c", "model=x", "-c"},
		{"-c", "model=x", "-c", "sandbox_mode=danger-full-access"},
		{"-c", "sandbox_mode=danger-full-access", "-c", "model=x"},
		{"-c", "model=x", "--sandbox", "danger-full-access"},
		{"-c", "model=x", "-sdanger-full-access"},
		{"-c", "model=x", "--full-auto"},
		{"-c", "model=x", "--profile", "x"},
		{"--profile", "x"},
		{"--profile=x"},
		{"-p", "x"},
		{"-px"},
	}
	for _, pass := range cases {
		t.Run(strings.Join(pass, " "), func(t *testing.T) {
			t.Parallel()
			req, cmdr := sandboxRequest(t, "codex", lookNoSandbox)
			req.PassThrough = pass
			_, ref := Run(t.Context(), req)
			assertUnavailable(t, ref, "your `--` arguments decide its permissions")
			if cmdr.calls != 0 {
				t.Errorf("%q: codex ran %d time(s) in its own sandbox", pass, cmdr.calls)
			}
		})
	}
}

// TestPrintShowsCodexModelSettings proves a render shows a codex override of
// a model setting.
func TestPrintShowsCodexModelSettings(t *testing.T) {
	t.Parallel()
	for _, pass := range [][]string{
		{"--config", "model_verbosity=low"},
		{"-c", `model="gpt-5"`},
	} {
		t.Run(strings.Join(pass, " "), func(t *testing.T) {
			t.Parallel()
			req, _ := sandboxRequest(t, "codex", lookEverything)
			req.PassThrough, req.Print = pass, true
			if resp := runBoxed(t, req); !slices.Contains(resp.Data.Argv, pass[1]) {
				t.Errorf("--print argv = %q, want %q shown", resp.Data.Argv, pass)
			}
		})
	}
}

// TestPrintRefusesOtherOverrides proves a render refuses a codex connection
// setting (its value can carry a credential), any other key, an unsafe value,
// and `-c` on a row where it is not a config override, echoing no value.
func TestPrintRefusesOtherOverrides(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		agent string
		pass  []string
	}{
		{agent: "codex", pass: []string{"-c", "chatgpt_base_url=https://example.test/token-path"}},
		{agent: "codex", pass: []string{"-c", "model_providers.x.base_url=https://example.test/token-path"}},
		{agent: "codex", pass: []string{"-c", "model_providers.x.env_key=token-path"}},
		{agent: "codex", pass: []string{"-c", "sandbox_mode=token-path"}},
		{agent: "codex", pass: []string{"-c", "model=sk-ant-0123456789abcdef"}},
		{agent: "codex", pass: []string{"-c", `model="sk-ant-0123456789abcdef"`}},
		{agent: "codex", pass: []string{"-c", "model=token-path with spaces"}},
		{agent: "codex", pass: []string{"--config=model=token-path"}},
		{agent: "claude", pass: []string{"-c", "model=token-path"}},
	} {
		t.Run(tc.agent+" "+strings.Join(tc.pass, " "), func(t *testing.T) {
			t.Parallel()
			req, _ := sandboxRequest(t, tc.agent, lookEverything)
			req.PassThrough, req.Print = tc.pass, true
			_, ref := Run(t.Context(), req)
			assertQuietRefusal(t, ref, "token-path", "sk-ant")
		})
	}
}

// assertQuietRefusal fails unless ref is bad-flags carrying none of values.
func assertQuietRefusal(t *testing.T, ref *core.RefusalError, values ...string) {
	t.Helper()
	if ref == nil || ref.Code != "bad-flags" {
		t.Fatalf("refusal = %v, want bad-flags", ref)
	}
	for _, value := range values {
		if strings.Contains(ref.Message, value) {
			t.Errorf("the refusal echoes %q: %q", value, ref.Message)
		}
	}
}
