package initcore

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
)

type wiredCase struct {
	agent      string
	keySecret  string
	wantKey    string
	wantSecret string
	wantSkill  string
	wantModel  string
	wantPerm   string
	wantCode   string
	wantInHint string
}

func TestWiredOptions(t *testing.T) {
	t.Parallel()
	for _, tc := range []wiredCase{
		{
			agent:      "claude",
			wantKey:    "ANTHROPIC_API_KEY",
			wantSecret: "ANTHROPIC_API_KEY",
			wantSkill:  "claude",
			wantModel:  "--model",
			wantPerm:   "--permission-mode acceptEdits",
		},
		{
			agent:      "claude",
			keySecret:  "REVIEW_KEY",
			wantKey:    "ANTHROPIC_API_KEY",
			wantSecret: "REVIEW_KEY",
			wantSkill:  "claude",
			wantModel:  "--model",
			wantPerm:   "--permission-mode acceptEdits",
		},
		{
			agent:      "codex",
			wantKey:    "OPENAI_API_KEY",
			wantSecret: "OPENAI_API_KEY",
			wantSkill:  "codex",
			wantModel:  "--model",
			wantPerm:   "--sandbox workspace-write",
		},
		{
			agent:      "opencode",
			keySecret:  "OPENCODE_ZEN_KEY",
			wantKey:    "OPENCODE_ZEN_KEY",
			wantSecret: "OPENCODE_ZEN_KEY",
			wantSkill:  "opencode",
			wantModel:  "--model",
		},
		{
			agent:      "amp",
			keySecret:  "AMP_API_KEY",
			wantKey:    "AMP_API_KEY",
			wantSecret: "AMP_API_KEY",
			wantSkill:  "agents",
			wantModel:  "--model",
		},
	} {
		t.Run(tc.agent+"/"+tc.keySecret, func(t *testing.T) {
			t.Parallel()
			checkWiring(t, &tc)
		})
	}
}

func checkWiring(t *testing.T, tc *wiredCase) {
	t.Helper()
	got, ref := wiredOptions(tc.agent, tc.keySecret)
	if ref != nil {
		t.Fatalf("wiredOptions(%q, %q) refused: %s: %s", tc.agent, tc.keySecret, ref.Code, ref.Message)
	}
	for _, field := range []struct{ name, got, want string }{
		{"keyEnv", got.keyEnv, tc.wantKey},
		{"keySecret", got.keySecret, tc.wantSecret},
		{"skillAgent", got.skillAgent, tc.wantSkill},
		{"modelFlag", got.modelFlag, tc.wantModel},
		{"permission", got.permission, tc.wantPerm},
	} {
		if field.got != field.want {
			t.Fatalf("wiredOptions(%q, %q).%s = %q, want %q",
				tc.agent, tc.keySecret, field.name, field.got, field.want)
		}
	}
}

func TestWiredOptionsRefuse(t *testing.T) {
	t.Parallel()
	for _, tc := range []wiredCase{
		{agent: "amp", wantCode: "bad-settings", wantInHint: "--key-secret"},
		{agent: "claude", keySecret: "anthropic-key", wantCode: "bad-settings", wantInHint: "invalid --key-secret"},
		{agent: "claud", wantCode: "unknown-agent", wantInHint: "known: adal, agy, amp"},
	} {
		t.Run(tc.agent+"/"+tc.keySecret, func(t *testing.T) {
			t.Parallel()
			checkWiringRefusal(t, &tc)
		})
	}
}

func checkWiringRefusal(t *testing.T, tc *wiredCase) {
	t.Helper()
	_, ref := wiredOptions(tc.agent, tc.keySecret)
	if ref == nil || ref.Code != tc.wantCode {
		t.Fatalf("wiredOptions(%q, %q) refusal = %v, want %s", tc.agent, tc.keySecret, ref, tc.wantCode)
	}
	if !strings.Contains(ref.Message, tc.wantInHint) {
		t.Fatalf("refusal %q does not name %q", ref.Message, tc.wantInHint)
	}
}

type renderCase struct {
	name   string
	agent  string
	secret string
	lines  []string
}

func TestRenderWorkflowCarriesTheAgentKeyWiring(t *testing.T) {
	t.Parallel()
	for _, tc := range []renderCase{
		{
			name:  "claude",
			agent: "claude",
			lines: []string{
				"          VERDICT_AGENT: claude",
				"          VERDICT_MODEL: ${{ vars.VERDICT_MODEL }}",
				"          ANTHROPIC_API_KEY: ${{ secrets.ANTHROPIC_API_KEY }}",
				`          if [ -n "${VERDICT_MODEL:-}" ]; then agent_args=(-- --model "$VERDICT_MODEL"); fi`,
				"          # verdict adds only a write scoped to the review bundle " +
					"(--allowedTools=Edit(./.verdict/state/<pr>/**/*.json));",
				"          # this agent's broader documented flag, --permission-mode acceptEdits, " +
					"stays yours to append inside agent_args.",
				"          # Install claude on the runner before this step: verdict installs",
				"          # itself and never downloads an agent CLI.",
				"          #   curl -fsSL https://claude.ai/install.sh | bash",
			},
		},
		{
			name:   "claude naming another repository secret",
			agent:  "claude",
			secret: "REVIEW_KEY",
			lines: []string{
				"          ANTHROPIC_API_KEY: ${{ secrets.REVIEW_KEY }}",
			},
		},
		{
			name:   "amp with an explicit secret",
			agent:  "amp",
			secret: "AMP_API_KEY",
			lines: []string{
				"          VERDICT_AGENT: amp",
				"          AMP_API_KEY: ${{ secrets.AMP_API_KEY }}",
				"          # This agent has no documented permission flag.",
				"          #   npm install -g @ampcode/cli",
				"          # On a Linux runner verdict refuses amp: it is not verified to reach its",
				"          # model from inside the review sandbox. Use a macOS runner, or generate this",
				"          # file for one of these: claude, opencode, pi.",
			},
		},
		{
			name:  "codex",
			agent: "codex",
			lines: []string{
				"          OPENAI_API_KEY: ${{ secrets.OPENAI_API_KEY }}",
				"          # On a Linux runner verdict's review sandbox confines this agent, so it needs no",
				"          # permission flag:",
				"          # https://github.com/stainless-code/verdict/blob/main/docs/sandbox-limits.md#linux-what-a-review-on-a-ci-runner-needs",
				"          # codex reviews only on your opt-in, so the line below refuses as written:",
				"          # --allow-agent-shell lets the pull request talk its model into running",
				"          # commands on this runner.",
				"          # Or generate this file for an agent that needs no opt-in.",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			checkRenderedWorkflow(t, tc)
		})
	}
}

func checkRenderedWorkflow(t *testing.T, tc renderCase) {
	t.Helper()
	for _, ci := range Providers() {
		if ci.name == "gitlab" {
			continue
		}
		body, ref := RenderWorkflow(ci.name, tc.agent, tc.secret)
		if ref != nil {
			t.Fatalf("render %s: %s: %s", ci.name, ref.Code, ref.Message)
		}
		for _, want := range tc.lines {
			assertWorkflowLine(t, string(body), want)
		}
	}
}

func TestRenderWorkflowInstallsASkillAgentTheInstallerAccepts(t *testing.T) {
	t.Parallel()
	for _, tc := range []skillStepCase{
		{name: "shared directory", agent: "amp", secret: "AMP_API_KEY", env: "VERDICT_SKILL_AGENT", value: "agents"},
		{name: "own directory", agent: "claude", env: "VERDICT_AGENT", value: "claude"},
		{name: "own directory, second agent", agent: "codex", env: "VERDICT_AGENT", value: "codex"},
	} {
		t.Run(tc.name+"/"+tc.agent, func(t *testing.T) {
			t.Parallel()
			checkSkillStep(t, &tc)
		})
	}
}

type skillStepCase struct {
	name   string
	agent  string
	secret string
	env    string
	value  string
}

func checkSkillStep(t *testing.T, tc *skillStepCase) {
	t.Helper()
	for _, ci := range Providers() {
		body, ref := RenderWorkflow(ci.name, tc.agent, tc.secret)
		if ref != nil {
			t.Fatalf("render %s: %s: %s", ci.name, ref.Code, ref.Message)
		}
		checkSkillStepFor(t, ci.name, string(body), tc)
	}
}

func checkSkillStepFor(t *testing.T, ciName, body string, tc *skillStepCase) {
	t.Helper()
	if ciName == "gitlab" {
		checkGitLabSkillStep(t, body, tc)
		return
	}
	step := workflowStep(body, "Install the review skill")
	if step == "" {
		t.Fatalf("%s: the render carries no skill step", ciName)
	}
	for _, want := range []string{
		"          " + tc.env + ": " + tc.value,
		`          verdict skill install --agent "$` + tc.env + `"`,
	} {
		if !strings.Contains(step, want) {
			t.Fatalf("skill step carries no line %q:\n%s", want, step)
		}
	}
	if other := otherSkillEnv(tc.env); strings.Contains(step, other+": ") {
		t.Fatalf("skill step names %s as well:\n%s", other, step)
	}
}

func checkGitLabSkillStep(t *testing.T, body string, tc *skillStepCase) {
	t.Helper()
	call := "      verdict skill install --agent \"$" + tc.env + "\""
	assertWorkflowLine(t, body, call)
	if tc.env == "VERDICT_SKILL_AGENT" {
		assertWorkflowLine(t, body, "    VERDICT_SKILL_AGENT: "+tc.value)
		assertWorkflowLine(t, body, "    VERDICT_AGENT: "+tc.agent)
		return
	}
	assertWorkflowLine(t, body, "    VERDICT_AGENT: "+tc.value)
	if strings.Contains(body, "VERDICT_SKILL_AGENT") {
		t.Fatalf("a row with its own skills directory names the shared one:\n%s", body)
	}
}

func workflowStep(body, name string) string {
	lines := strings.Split(body, "\n")
	start := slices.Index(lines, "      - name: "+name)
	if start < 0 {
		return ""
	}
	for i := start + 1; i < len(lines); i++ {
		if strings.HasPrefix(lines[i], "      - name: ") {
			return strings.Join(lines[start:i], "\n")
		}
	}
	return strings.Join(lines[start:], "\n")
}

func otherSkillEnv(env string) string {
	if env == "VERDICT_AGENT" {
		return "VERDICT_SKILL_AGENT"
	}
	return "VERDICT_AGENT"
}

func TestRenderWorkflowKeepsThePermissionHintOutOfArgv(t *testing.T) {
	t.Parallel()
	for _, ci := range Providers() {
		assertPermissionHintNotInArgv(t, ci)
	}
}

func assertPermissionHintNotInArgv(t *testing.T, ci *ciProvider) {
	t.Helper()
	body, ref := RenderWorkflow(ci.Name(), "claude", "")
	if ref != nil {
		t.Fatalf("render %s: %s: %s", ci.Name(), ref.Code, ref.Message)
	}
	for line := range strings.SplitSeq(string(body), "\n") {
		checkPermissionArgvLine(t, ci.Name(), line)
	}
}

func checkPermissionArgvLine(t *testing.T, ci, line string) {
	t.Helper()
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "verdict run ") {
		return
	}
	if strings.Contains(trimmed, "--permission-mode") {
		t.Fatalf("%s: the agent step bakes the permission flag into argv: %s", ci, trimmed)
	}
}

func assertWorkflowLine(t *testing.T, body, want string) {
	t.Helper()
	for line := range strings.SplitSeq(body, "\n") {
		if line == want {
			return
		}
	}
	t.Fatalf("workflow carries no line %q", want)
}

type providerPathCase struct { //nolint:govet // the case mirrors the provider registry it grades
	name string
	dirs []string
	base string
	path string
}

func TestProvidersDeclareTheirPaths(t *testing.T) {
	t.Parallel()
	want := []providerPathCase{
		{
			name: "github",
			dirs: []string{".github", ".github/workflows"},
			base: "verdict-review.yml",
			path: ".github/workflows/verdict-review.yml",
		},
		{
			name: "forgejo",
			dirs: []string{".forgejo", ".forgejo/workflows"},
			base: "verdict-review.yml",
			path: ".forgejo/workflows/verdict-review.yml",
		},
		{
			name: "gitlab",
			dirs: []string{".gitlab", ".gitlab/ci"},
			base: "verdict-review.yml",
			path: ".gitlab/ci/verdict-review.yml",
		},
	}
	got := Providers()
	if len(got) != len(want) {
		t.Fatalf("Providers() = %d entries, want %d", len(got), len(want))
	}
	for i, tc := range want {
		assertProviderPath(t, got[i], tc)
	}
	assertProviderRoots(t)
}

func assertProviderPath(t *testing.T, ci *ciProvider, want providerPathCase) {
	t.Helper()
	if ci.name != want.name || !slices.Equal(ci.dirs, want.dirs) {
		t.Fatalf("provider = {name:%q dirs:%q}, want %+v", ci.name, ci.dirs, want)
	}
	if ci.base != want.base || ci.path() != want.path {
		t.Fatalf("provider = {base:%q path:%q}, want %+v", ci.base, ci.path(), want)
	}
}

func assertProviderRoots(t *testing.T) {
	t.Helper()
	if values := CIValues(); values != "github|forgejo|gitlab" {
		t.Fatalf("CIValues() = %q, want %q", values, "github|forgejo|gitlab")
	}
	root, ok := LookupCI("gitlab")
	if !ok || root.root == nil || root.root.name != ".gitlab-ci.yml" {
		t.Fatalf("the gitlab provider plans no .gitlab-ci.yml root")
	}
	for _, name := range []string{"github", "forgejo"} {
		if single, ok := LookupCI(name); !ok || single.root != nil {
			t.Fatalf("%s plans a root file; only GitLab does", name)
		}
	}
}

func TestLookupCIRejectsAnUnknownProvider(t *testing.T) {
	t.Parallel()
	if _, ok := LookupCI("bogus"); ok {
		t.Fatal("LookupCI accepted an unknown provider")
	}
	_, ref := RenderWorkflow("bogus", "claude", "")
	if ref == nil || ref.Code != "bad-settings" {
		t.Fatalf("RenderWorkflow(bogus) refusal = %v, want bad-settings", ref)
	}
	if !strings.Contains(ref.Message, "github|forgejo|gitlab") {
		t.Fatalf("the refusal does not name the accepted values: %q", ref.Message)
	}
}

func TestForgejoWorkflowCarriesTheProviderContract(t *testing.T) {
	t.Parallel()
	body, ref := RenderWorkflow("forgejo", "claude", "")
	if ref != nil {
		t.Fatalf("render forgejo: %s: %s", ref.Code, ref.Message)
	}
	workflow := string(body)
	assertForgejoHeader(t, workflow)
	assertForgejoLines(t, workflow)
	assertForgejoAbsences(t, workflow)
	if got := strings.Count(workflow, "--provider forgejo"); got != 1 {
		t.Fatalf("the Forgejo render carries --provider forgejo %d times, want 1 (the fetch step)", got)
	}
	wantSteps := []string{
		"Checkout",
		"Install verdict",
		"Install the review skill",
		"Prepare the review sandbox (Linux runners)",
		"Fetch the PR bundle",
		"Readiness pre-check (saves agent spend)",
		"Agent review (verdict run --agent, your agent + your key)",
		"Post the review",
		"Review summary (advisory, never gates)",
		"Merge gate (findings + freshness + coverage + live threads)",
	}
	if steps := workflowStepNames(workflow); !slices.Equal(steps, wantSteps) {
		t.Fatalf("Forgejo step names = %q, want %q", steps, wantSteps)
	}
}

func assertForgejoHeader(t *testing.T, workflow string) {
	t.Helper()
	first, _, _ := strings.Cut(workflow, "\n")
	if want := "# Generated by `verdict init --ci forgejo`. Review before committing."; first != want {
		t.Fatalf("first line = %q, want %q", first, want)
	}
}

func assertForgejoLines(t *testing.T, workflow string) {
	t.Helper()
	for _, want := range []string{
		"          FORGEJO_HOST: ${{ github.server_url }}",
		"          FORGEJO_TOKEN: ${{ github.token }}",
		"          FORGEJO_TOKEN: \"\"",
		"          GITHUB_TOKEN: \"\"",
		"          GH_TOKEN: \"\"",
		`          verdict fetch "$VERDICT_REPOSITORY" "$VERDICT_PR" --provider forgejo`,
		`          verdict ready "$VERDICT_REPOSITORY" "$VERDICT_PR" --check`,
		"        uses: https://github.com/stainless-code/verdict/setup-verdict@" +
			SetupVerdictPin + " # " + SetupVerdictVersion,
	} {
		assertWorkflowLine(t, workflow, want)
	}
}

func assertForgejoAbsences(t *testing.T, workflow string) {
	t.Helper()
	for _, forbidden := range []string{"permissions:", "secrets.GITHUB_TOKEN"} {
		if strings.Contains(workflow, forbidden) {
			t.Fatalf("the Forgejo render carries %q", forbidden)
		}
	}
}

func TestGitLabWorkflowCarriesTheProviderContract(t *testing.T) {
	t.Parallel()
	body, ref := RenderWorkflow("gitlab", "claude", "")
	if ref != nil {
		t.Fatalf("render gitlab: %s: %s", ref.Code, ref.Message)
	}
	workflow := string(body)
	assertGitLabHeader(t, workflow)
	assertGitLabLines(t, workflow)
	assertGitLabAbsences(t, workflow)
	if got := strings.Count(workflow, "--provider gitlab"); got != 1 {
		t.Fatalf("the GitLab render carries --provider gitlab %d times, want 1 (the fetch block)", got)
	}
}

func assertGitLabHeader(t *testing.T, workflow string) {
	t.Helper()
	lines := strings.Split(workflow, "\n")
	if want := "# Generated by `verdict init --ci gitlab`. Review before committing."; lines[0] != want {
		t.Fatalf("first line = %q, want %q", lines[0], want)
	}
	if want := "# Commit this file: every merge request then runs verdict on your runner with"; lines[2] != want {
		t.Fatalf("header line 3 = %q, want %q", lines[2], want)
	}
}

func assertGitLabLines(t *testing.T, workflow string) {
	t.Helper()
	for _, want := range []string{
		"verdict-review:",
		"  stage: test",
		`    - if: '$CI_PIPELINE_SOURCE == "merge_request_event" && $CI_MERGE_REQUEST_SOURCE_PROJECT_PATH == $CI_PROJECT_PATH'`,
		`    GIT_DEPTH: "0"`,
		"    VERDICT_REPOSITORY: $CI_PROJECT_PATH",
		"    VERDICT_PR: $CI_MERGE_REQUEST_IID",
		"    VERDICT_AGENT: claude",
		"    GITLAB_HOST: $CI_SERVER_FQDN",
		"  interruptible: true",
		"  timeout: 30 minutes",
		`      curl -fsSL "https://raw.githubusercontent.com/stainless-code/verdict/` + SetupVerdictPin + `/install.sh" ` + `\`,
		`      verdict skill install --agent "$VERDICT_AGENT"`,
		`      verdict fetch "$VERDICT_REPOSITORY" "$VERDICT_PR" --provider gitlab`,
		`      verdict ready "$VERDICT_REPOSITORY" "$VERDICT_PR" --check`,
		"        unset GITLAB_TOKEN GLAB_TOKEN GITLAB_ACCESS_TOKEN OAUTH_TOKEN CI_JOB_TOKEN GLAB_ENABLE_CI_AUTOLOGIN GH_TOKEN GITHUB_TOKEN",
		`        verdict run "$VERDICT_REPOSITORY" "$VERDICT_PR" --agent "$VERDICT_AGENT" "${agent_args[@]}"`,
		"        --max-severity important --require-head --live auto",
	} {
		assertWorkflowLine(t, workflow, want)
	}
}

func assertGitLabAbsences(t *testing.T, workflow string) {
	t.Helper()
	for _, forbidden := range []string{
		"uses:", "permissions:", "on:", "env:", "pull_request", "concurrency:",
		"secrets.", "ANTHROPIC_API_KEY", "GITLAB_TOKEN:",
	} {
		if strings.Contains(workflow, forbidden) {
			t.Fatalf("the GitLab render carries %q", forbidden)
		}
	}
}

func TestGitLabWorkflowCarriesTheAgentKeyWiring(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		agent     string
		secret    string
		keyInFile string
		lines     []string
		absent    []string
		keyCount  int
	}{
		{
			name:  "claude with the documented key variable",
			agent: "claude",
			lines: []string{
				"    VERDICT_AGENT: claude",
				"      # verdict adds only a write scoped to the review bundle " +
					"(--allowedTools=Edit(./.verdict/state/<pr>/**/*.json));",
				"      #   curl -fsSL https://claude.ai/install.sh | bash",
			},
			absent: []string{"ANTHROPIC_API_KEY", "VERDICT_SKILL_AGENT"},
		},
		{
			name:   "claude naming another CI/CD variable",
			agent:  "claude",
			secret: "REVIEW_KEY",
			lines: []string{
				"    ANTHROPIC_API_KEY: $REVIEW_KEY",
			},
			keyCount:  1,
			keyInFile: "ANTHROPIC_API_KEY",
		},
		{
			name:   "amp with an explicit variable",
			agent:  "amp",
			secret: "AMP_API_KEY",
			lines: []string{
				"    VERDICT_AGENT: amp",
				"    VERDICT_SKILL_AGENT: agents",
				"      verdict skill install --agent \"$VERDICT_SKILL_AGENT\"",
				"    # Set AMP_API_KEY as a masked project variable: this",
				"      # This agent has no documented permission flag.",
				"      #   npm install -g @ampcode/cli",
			},
			absent:    []string{"ANTHROPIC_API_KEY", "AMP_API_KEY: $AMP_API_KEY"},
			keyCount:  2,
			keyInFile: "AMP_API_KEY",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			checkGitLabWiring(t, tc.agent, tc.secret, tc.lines, tc.absent, tc.keyCount, tc.keyInFile)
		})
	}
}

func checkGitLabWiring(t *testing.T, agent, secret string, lines, absent []string, keyCount int, key string) {
	t.Helper()
	body, ref := RenderWorkflow("gitlab", agent, secret)
	if ref != nil {
		t.Fatalf("render gitlab/%s: %s: %s", agent, ref.Code, ref.Message)
	}
	workflow := string(body)
	for _, want := range lines {
		assertWorkflowLine(t, workflow, want)
	}
	for _, forbidden := range absent {
		if strings.Contains(workflow, forbidden) {
			t.Fatalf("the GitLab render carries %q:\n%s", forbidden, workflow)
		}
	}
	if key == "" {
		return
	}
	if got := strings.Count(workflow, key); got != keyCount {
		t.Fatalf("the render names %q %d times, want %d", key, got, keyCount)
	}
}

func TestGitLabRootFileShape(t *testing.T) {
	t.Parallel()
	path, body, ok := RootFile("gitlab")
	if !ok {
		t.Fatal("RootFile(gitlab) reports no second file")
	}
	if path != ".gitlab-ci.yml" {
		t.Fatalf("RootFile(gitlab) path = %q, want .gitlab-ci.yml", path)
	}
	want := "# Generated by `verdict init --ci gitlab`. Review before committing.\n" +
		"#\n" +
		"# Commit this file: every merge request then runs verdict on your runner with\n" +
		"# your agent and your own model key. Regenerate after upgrading verdict.\n" +
		"\n" +
		"# One include, so this file stays yours to edit. Delete the include to turn\n" +
		"# the automatic review off; .gitlab/ci/verdict-review.yml is the pipeline.\n" +
		"\n" +
		"include:\n" +
		"  - local: .gitlab/ci/verdict-review.yml\n"
	if string(body) != want {
		t.Fatalf("RootFile(gitlab) body = %q, want %q", body, want)
	}
	if snippet := IncludeSnippet("gitlab"); snippet != "include:\n  - local: .gitlab/ci/verdict-review.yml\n" {
		t.Fatalf("IncludeSnippet(gitlab) = %q", snippet)
	}
	if path, body, ok := RootFile("github"); ok || path != "" || body != nil {
		t.Fatalf("RootFile(github) = %q, %q, %v; want no second file", path, body, ok)
	}
	if snippet := IncludeSnippet("forgejo"); snippet != "" {
		t.Fatalf("IncludeSnippet(forgejo) = %q, want the empty string", snippet)
	}
}

func workflowStepNames(workflow string) []string {
	var steps []string
	for line := range strings.SplitSeq(workflow, "\n") {
		if name, ok := strings.CutPrefix(line, "      - name: "); ok {
			steps = append(steps, name)
		}
	}
	return steps
}

// A review on a Linux runner refuses without bubblewrap, whichever agent runs,
// so every host's file prepares it before the first step that costs anything.
func TestEveryRenderedWorkflowPreparesTheSandbox(t *testing.T) {
	t.Parallel()
	for _, ci := range ProviderNames() {
		for _, agent := range []string{"claude", "codex", "opencode", "amp"} {
			requireSandboxBeforeFetch(t, ci, agent)
		}
	}
}

func requireSandboxBeforeFetch(t *testing.T, ci, agent string) {
	t.Helper()
	body, ref := RenderWorkflow(ci, agent, "MODEL_KEY")
	if ref != nil {
		t.Fatalf("render %s for %s: %s", ci, agent, ref.Message)
	}
	install := bytes.Index(body, []byte("$sudo apt-get install -y -qq bubblewrap "))
	check := bytes.Index(body, []byte("if ! sandbox_works; then\n"))
	fetch := bytes.Index(body, []byte("verdict fetch "))
	if install < 0 || check < install || fetch < check {
		t.Errorf("%s for %s: bubblewrap at %d, the check at %d, fetch at %d; want them in that order",
			ci, agent, install, check, fetch)
	}
	if bytes.Contains(body, []byte("sysctl")) {
		t.Errorf("%s for %s changes a kernel setting of the runner", ci, agent)
	}
}

// The option refuses an agent whose cost verdict cannot read.
func TestWorkflowNamesTheCostLimitWhereItWorks(t *testing.T) {
	t.Parallel()
	for _, ci := range ProviderNames() {
		for agent, want := range map[string]bool{"claude": true, "opencode": true, "gemini": false} {
			t.Run(ci+" for "+agent, func(t *testing.T) { checkCostComment(t, ci, agent, want) })
		}
	}
}

func checkCostComment(t *testing.T, ci, agent string, limitable bool) {
	t.Helper()
	raw, ref := RenderWorkflowSpec(WorkflowSpec{CI: ci, Agent: agent, KeySecret: "REVIEW_KEY"})
	if ref != nil {
		t.Fatal(ref)
	}
	for says, want := range map[string]bool{
		"--max-cost-usd <usd>": limitable, "Set one on the key, at your provider.": true, core.CICostURL: true,
	} {
		if got := strings.Contains(string(raw), says); got != want {
			t.Errorf("it says %q: %t, want %t", says, got, want)
		}
	}
}
