package initcore

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
)

func generated(t *testing.T, spec WorkflowSpec) string {
	t.Helper()
	body, ref := RenderWorkflowSpec(spec)
	if ref != nil {
		t.Fatal(ref)
	}
	return string(body)
}

func TestReadOldChoicesReadsWhatThisVersionWrites(t *testing.T) {
	t.Parallel()
	for _, want := range []struct {
		key  string
		spec WorkflowSpec
	}{
		{"ANTHROPIC_API_KEY", WorkflowSpec{Agent: "claude"}},
		{"REVIEW_KEY", WorkflowSpec{Agent: "codex", KeySecret: "REVIEW_KEY"}},
		{"OPENROUTER_API_KEY", WorkflowSpec{Agent: "opencode", KeySecret: "OPENROUTER_API_KEY"}},
	} {
		for _, ci := range []string{"github", "forgejo", "gitlab"} {
			want.spec.CI = ci
			requireOld(t, ci+" "+want.spec.Agent, ci, generated(t, want.spec), &oldChoices{agent: want.spec.Agent, key: want.key})
		}
	}
}

// requireOld compares what the file says, not which names its step reads.
func requireOld(t *testing.T, what, ci, body string, want *oldChoices) {
	t.Helper()
	got := readOldChoices(ci, body)
	if got.agent != want.agent || got.key != want.key || got.trigger != want.trigger || got.unclear != want.unclear {
		t.Errorf("%s reads as %+v, want %+v", what, got, *want)
	}
}

func TestReadOldChoicesReadsHandEdits(t *testing.T) {
	t.Parallel()
	body := generated(t, WorkflowSpec{CI: "github", Agent: "codex", KeySecret: "REVIEW_KEY", CommentTrigger: true})
	want := &oldChoices{agent: "codex", key: "REVIEW_KEY", trigger: true}
	for name, edited := range map[string]string{
		"a comment behind the agent":  strings.ReplaceAll(body, "VERDICT_AGENT: codex", "VERDICT_AGENT: codex # our pick"),
		"double quotes":               strings.ReplaceAll(body, "VERDICT_AGENT: codex", `VERDICT_AGENT: "codex"`),
		"single quotes":               strings.ReplaceAll(body, "VERDICT_AGENT: codex", `VERDICT_AGENT: 'codex'`),
		"windows line ends":           strings.ReplaceAll(body, "\n", "\r\n"),
		"a comment behind the event":  strings.Replace(body, "  issue_comment:\n", "  issue_comment: # re-run\n", 1),
		"a comment behind the secret": strings.ReplaceAll(body, "${{ secrets.REVIEW_KEY }}", "${{ secrets.REVIEW_KEY }} # ours"),
		"no spaces in the secret":     strings.ReplaceAll(body, "${{ secrets.REVIEW_KEY }}", "${{secrets.REVIEW_KEY}}"),
	} {
		if edited == body {
			t.Fatalf("%s edits nothing", name)
		}
		requireOld(t, name, "github", edited, want)
	}
}

// A name is printed only when the agent's step and the head of the file agree
// on one secret. The next person runs that command, so a wrong name hands the
// agent a secret that is none of its business.
func TestReadOldChoicesNeverNamesAnotherSecret(t *testing.T) {
	t.Parallel()
	const (
		key     = "          OPENROUTER_API_KEY: ${{ secrets.OPENROUTER_API_KEY }}\n"
		renamed = "          OPENROUTER_API_KEY: ${{ secrets.TEAM_ROUTER_KEY }}\n"
		other   = "          NPM_TOKEN: ${{ secrets.NPM_TOKEN }}\n"
		step    = "      - name: Private packages\n        env:\n" + other + "        run: npm ci\n\n"
		install = "      - name: Install verdict\n"
		head    = "#   verdict init --ci "
	)
	for _, ci := range []string{"github", "forgejo"} {
		body := generated(t, WorkflowSpec{CI: ci, Agent: "opencode", KeySecret: "OPENROUTER_API_KEY"})
		requireOld(t, ci+": a step above", ci, edit(t, body, install, step+install), &oldChoices{agent: "opencode", key: "OPENROUTER_API_KEY"})
		for name, put := range map[string]string{
			"no key in the step":      "",
			"another key":             renamed,
			"another key and a token": renamed + other,
			"without spaces":          strings.NewReplacer("{{ ", "{{", " }}", "}}").Replace(renamed + other),
			"with a fallback":         "          OPENROUTER_API_KEY: ${{ secrets.OPENROUTER_API_KEY || secrets.NPM_TOKEN }}\n",
			"in brackets":             key + "          NPM_TOKEN: ${{ secrets['NPM_TOKEN'] }}\n",
			"all secrets":             key + "          ALL: ${{ toJSON(secrets) }}\n",
			"a token beside the key":  other + key,
			"only a token":            other,
		} {
			requireOld(t, ci+": "+name, ci, edit(t, body, key, put), &oldChoices{agent: "opencode", unclear: whyDiffers})
		}
		requireOld(t, ci+": two agent steps", ci, body+"\n      - run: |\n          verdict run acme/app 1\n",
			&oldChoices{agent: "opencode", unclear: whyNoStep})
		requireOld(t, ci+": no command in the head", ci, edit(t, body, head, "#   run "+head[2:]),
			&oldChoices{agent: "opencode", unclear: whyNoCommand})
	}
}

func TestReadOldChoicesReadsOnlyTheReviewJobOfGitLab(t *testing.T) {
	t.Parallel()
	const agent, ownJob = "    VERDICT_AGENT: codex\n", "\npublish:\n  variables:\n    NPM_TOKEN: $NPM_TOKEN\n  script:\n    - npm publish\n"
	body := generated(t, WorkflowSpec{CI: "gitlab", Agent: "codex", KeySecret: "REVIEW_KEY"})
	requireOld(t, "another job", "gitlab", body+ownJob, &oldChoices{agent: "codex", key: "REVIEW_KEY"})
	for name, edited := range map[string]string{
		"another job sets the key": body + strings.Replace(ownJob, "NPM_TOKEN:", "OPENAI_API_KEY:", 1),
		"the key renamed":          edit(t, body, "$REVIEW_KEY", "$TEAM_KEY"),
		"a token in the job":       edit(t, body, agent, agent+"    NPM_TOKEN: ${NPM_TOKEN}\n"),
	} {
		requireOld(t, name, "gitlab", edited, &oldChoices{agent: "codex", unclear: whyDiffers})
	}
}

func edit(t *testing.T, body, old, replacement string) string {
	t.Helper()
	if !strings.Contains(body, old) {
		t.Fatalf("the file has no %q", old)
	}
	return strings.Replace(body, old, replacement, 1)
}

func TestReadOldChoicesSaysWhatItCannotRead(t *testing.T) {
	t.Parallel()
	body := generated(t, WorkflowSpec{CI: "github", Agent: "codex"})
	for name, edited := range map[string]string{
		"a variable":     strings.ReplaceAll(body, "VERDICT_AGENT: codex", "VERDICT_AGENT: ${{ vars.AGENT }}"),
		"two agents":     strings.Replace(body, "VERDICT_AGENT: codex", "VERDICT_AGENT: claude", 1),
		"no agent line":  strings.ReplaceAll(body, "VERDICT_AGENT: codex", "OTHER: codex"),
		"no known agent": strings.ReplaceAll(body, "VERDICT_AGENT: codex", "VERDICT_AGENT: ours"),
	} {
		if got := readOldChoices("github", edited); got.agent != "" || got.key != "" {
			t.Errorf("%s: %+v, want no agent and no key", name, got)
		}
	}
}

type hintCase struct {
	now             Request
	name, old, want string
}

func TestKeepHintNamesOnlyWhatDiffers(t *testing.T) {
	t.Parallel()
	const lead = "to keep what .github/workflows/verdict-review.yml runs now: verdict init --ci github"
	codex := WorkflowSpec{CI: "github", Agent: "codex", KeySecret: "REVIEW_KEY"}
	twoSecrets := strings.Replace(generated(t, WorkflowSpec{CI: "github", Agent: "opencode", KeySecret: "OPENROUTER_API_KEY"}),
		"          OPENROUTER_API_KEY: ", "          NPM_TOKEN: ${{ secrets.NPM_TOKEN }}\n          OPENROUTER_API_KEY: ", 1)
	for _, tc := range []hintCase{
		{name: "the same", old: generated(t, WorkflowSpec{CI: "github", Agent: "claude"})},
		{
			name: "the same from a version without the command in the head",
			old:  strings.Replace(generated(t, WorkflowSpec{CI: "github", Agent: "claude"}), "#   verdict init", "#   run verdict init", 1),
		},
		{name: "nothing named", old: generated(t, codex), want: lead + " --agent codex --key-secret REVIEW_KEY --force"},
		{name: "a switch on purpose", old: generated(t, codex), now: Request{Agent: "claude"}},
		{name: "another key on purpose", old: generated(t, codex), now: Request{Agent: "codex", KeySecret: "OTHER"}},
		{
			name: "a switch keeps the trigger",
			old:  generated(t, WorkflowSpec{CI: "github", Agent: "codex", CommentTrigger: true}),
			now:  Request{Agent: "claude"}, want: lead + " --comment-trigger --force",
		},
		{
			name: "an unclear key", old: twoSecrets, want: lead + " --agent opencode --key-secret <NAME> --force, " +
				"with the name of the secret its agent step reads (init cannot tell: " + whyDiffers + ")",
		},
		{
			name: "somebody's own file", old: "on: push\n", want: "init cannot read which agent " +
				".github/workflows/verdict-review.yml runs now, so name it yourself: " +
				"verdict init --ci github --agent <name> --key-secret <NAME> --force",
		},
		{name: "somebody's own file, agent named", old: "on: push\n", now: Request{Agent: "codex"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ci, _ := LookupCI("github")
			tc.now.RepoRoot = t.TempDir()
			writeAt(t, filepath.Join(tc.now.RepoRoot, filepath.FromSlash(ci.path())), tc.old)
			if got := (&state{ci: ci, req: &tc.now}).keepHint(); got != tc.want {
				t.Errorf("hint = %q\nwant   %q", got, tc.want)
			}
		})
	}
}

func writeAt(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestForceAsksOnATerminal(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, ci, path string }{
		{"the CI file", "github", ".github/workflows/verdict-review.yml"},
		{"the settings", "", ".verdict/config.json"},
	} {
		for _, answer := range []string{"", "y"} {
			t.Run(tc.name+" answered "+answer, func(t *testing.T) {
				t.Parallel()
				requireAsked(t, tc.ci, tc.path, answer)
			})
		}
	}
}

func requireAsked(t *testing.T, ci, name, answer string) {
	t.Helper()
	const old = "{\"schema_version\":\"1\"}\n"
	req := &Request{Preset: "standard", CI: ci, Force: true, Interactive: true}
	req.Runtime, req.RepoRoot = &core.Runtime{}, t.TempDir()
	path := filepath.Join(req.RepoRoot, filepath.FromSlash(name))
	writeAt(t, path, old)
	asked := 0
	req.ReadAnswer = func() string { asked++; return answer }
	if _, ref := Run(t.Context(), req); ref != nil {
		t.Fatal(ref)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if kept := string(raw) == old; asked != 1 || kept != (answer == "") {
		t.Errorf("asked %d time(s), kept the file: %v", asked, kept)
	}
}
