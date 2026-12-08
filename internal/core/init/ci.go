package initcore

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/core"
)

const (
	// workflowBase is the committed workflow's file name inside a provider's
	// workflow directory.
	workflowBase = "verdict-review.yml"
	// workflowMode is the committed workflow's mode: nothing executes the file.
	workflowMode = 0o644
	// defaultModelFlag is the argument an agent takes a model name on when its
	// catalog row names none.
	defaultModelFlag = "--model"
	// defaultAgent is the agent a --ci run wires when --agent names none.
	defaultAgent = "claude"
	// sharedSkillAgent is the skills directory every agent without one of its
	// own installs into: `verdict skill install --agent agents` is the only
	// name the installer accepts for those rows.
	sharedSkillAgent = "agents"
	// The two script indents the templates use. A GitHub-family run body sits
	// ten spaces in, under `        run: |`; a GitLab script entry sits six
	// spaces in, under `    - |`.
	githubRunIndent = "          "
	gitlabRunIndent = "      "
	// gitlabVarIndent aligns a line inside GitLab's job-level variables block.
	gitlabVarIndent = "    "
)

// keySecretName is the shape of one repository secret name. The name reaches a
// YAML env entry and a shell assignment, so anything looser is injection.
var keySecretName = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)

// ciProvider is one CI provider `--ci` can write for: the workflow it lands,
// the directory components init pins and creates (parent first), the header
// naming the command, and the vocabulary its steps interpolate. Adding a
// provider is one table row.
type ciProvider struct { //nolint:govet // the registry's field order documents the design; alignment is irrelevant
	name string
	dirs []string
	base string
	vars *ciVars
	// subject is the host's name for a proposed change: "pull request" on
	// GitHub and Forgejo, "merge request" on GitLab. The header and the closing
	// instruction name it.
	subject string
	// versionStore names where an operator pins VERDICT_VERSION: a repository
	// variable on the Actions hosts, a CI/CD variable on GitLab.
	versionStore string
	// root, when non-nil, is a second file at the repository root this provider
	// plans: created only when absent, never overwritten.
	root *ciRoot
	// render selects the provider family's template. GitHub and Forgejo render
	// one pipeline shape; GitLab's YAML is one job with script entries and
	// rules, so it gets its own template rather than a shared one that would
	// have to lie about both shapes.
	render func(*ciProvider, *renderOptions) []byte
	// headerNote is one extra operator line the header carries: the opt-in
	// trigger's own instruction on the one provider that offers it.
	headerNote string
}

// ciRoot is the second planned file a provider writes at the repository root:
// the path, the include that makes its pipeline part of every job, and the
// generated body. init creates it for an operator who has no root pipeline yet
// and never touches one that already exists.
type ciRoot struct {
	body    func(*ciProvider) []byte
	name    string
	include string
}

// ciVars is one provider's vocabulary, rendered from literals in one place.
// Every fragment is pre-indented and newline-terminated so the template can
// drop it at a line start.
type ciVars struct {
	repository     string // the ${{ … }} expression naming the repository
	pr             string // the ${{ … }} expression naming the pull request
	forkGuard      string // the job-level if: value
	permissions    string // the top-level permissions block; "" where absent
	jobPermissions string // the job-level permissions block; "" where absent
	install        string // the whole "Install verdict" step
	hostEnv        string // env lines every host-calling step carries
	agentClear     string // env lines the agent step zeroes
	fetchFlag      string // "" | " --provider forgejo"
	readyStep      string // the readiness step; "" where the host cannot run it
	// concurrencyGroup is the workflow-level supersede key: the expression
	// every event of one pull request shares.
	concurrencyGroup string
	// events is the extra `on:` entries a provider opts into; "" keeps the
	// every-PR block alone.
	events string
	// concurrencyNote documents an overridden group above the group line; ""
	// leaves the default block comment-free.
	concurrencyNote string
}

// Name is the --ci value, also the envelope's data.ci. It is exported for the
// static archtest, which grades every provider the registry declares.
func (p *ciProvider) Name() string { return p.name }

// path is the committed workflow a provider writes, relative to the repository
// root.
func (p *ciProvider) path() string {
	return p.dirs[len(p.dirs)-1] + "/" + p.base
}

// header names the generator and its review obligation, and never the build's
// version, so the bytes are identical across builds. Both files one provider
// plans carry it: the operator reads the same obligation on the pipeline and on
// the root that includes it.
func (p *ciProvider) header() string {
	return "# Generated by `verdict init --ci " + p.name + "`. Review before committing.\n" +
		"#\n" +
		"# Commit this file: every " + p.prNoun() + " then runs verdict on your runner with\n" +
		"# your agent and your own model key. Regenerate after upgrading verdict.\n" +
		p.headerNote
}

// prNoun is the host's word for a proposed change.
func (p *ciProvider) prNoun() string { return firstNonEmpty(p.subject, "pull request") }

// variableStore is where an operator pins VERDICT_VERSION.
func (p *ciProvider) variableStore() string {
	return firstNonEmpty(p.versionStore, "repository variable")
}

// Providers returns every provider `--ci` accepts, in declaration order.
func Providers() []*ciProvider {
	return []*ciProvider{githubProvider(), forgejoProvider(), gitlabProvider()}
}

// LookupCI resolves one --ci value, reporting whether the provider exists.
func LookupCI(name string) (*ciProvider, bool) {
	for _, ci := range Providers() {
		if ci.name == name {
			return ci, true
		}
	}
	return nil, false
}

// ProviderNames lists every --ci value in declaration order: the one list the
// picker menu and the usage hints share.
func ProviderNames() []string {
	names := make([]string, 0, len(Providers()))
	for _, ci := range Providers() {
		names = append(names, ci.name)
	}
	return names
}

// CIValues is the enum every --ci hint and usage error prints.
func CIValues() string { return strings.Join(ProviderNames(), "|") }

// githubProvider is the GitHub Actions target: the shipped every-PR workflow,
// byte-identical to the one STA-465 established. The /verdict comment trigger
// is the opt-in variant withCommentTrigger builds from this row.
func githubProvider() *ciProvider {
	vars := &ciVars{
		repository:       "${{ github.repository }}",
		pr:               "${{ github.event.pull_request.number }}",
		forkGuard:        "github.event.pull_request.head.repo.full_name == github.repository",
		concurrencyGroup: "verdict-${{ github.event.pull_request.number }}",
		permissions:      "permissions:\n  contents: read\n\n",
		jobPermissions:   "    permissions:\n      contents: read\n      pull-requests: write\n",
		install: "      - name: Install verdict\n" +
			"        uses: stainless-code/verdict/setup-verdict@" + SetupVerdictPin +
			" # " + SetupVerdictVersion + "\n" +
			"        with:\n" +
			"          version: ${{ vars.VERDICT_VERSION }}\n",
		hostEnv:    "          GH_TOKEN: ${{ secrets.GITHUB_TOKEN }}\n",
		agentClear: "          GH_TOKEN: \"\"\n          GITHUB_TOKEN: \"\"\n",
	}
	vars.readyStep = readinessStep(vars)
	return &ciProvider{
		name:         "github",
		dirs:         []string{".github", ".github/workflows"},
		base:         workflowBase,
		vars:         vars,
		subject:      "pull request",
		versionStore: "repository variable",
		render:       renderWorkflow,
	}
}

// forgejoProvider is the Forgejo Actions target: the same pipeline, wired to
// verdict's native Forgejo provider.
func forgejoProvider() *ciProvider {
	return &ciProvider{
		name:         "forgejo",
		dirs:         []string{".forgejo", ".forgejo/workflows"},
		base:         workflowBase,
		subject:      "pull request",
		versionStore: "repository variable",
		render:       renderWorkflow,
		vars: &ciVars{
			repository:       "${{ github.repository }}",
			pr:               "${{ github.event.pull_request.number }}",
			forkGuard:        "github.event.pull_request.head.repo.full_name == github.repository",
			concurrencyGroup: "verdict-${{ github.event.pull_request.number }}",
			// Forgejo has no granular permission model, so both blocks would be
			// inert YAML.
			permissions:    "",
			jobPermissions: "",
			// A short-form action reference resolves through DEFAULT_ACTIONS_URL,
			// which does not mirror this repository. The URL form is explicit.
			install: "      - name: Install verdict\n" +
				"        uses: https://github.com/stainless-code/verdict/setup-verdict@" +
				SetupVerdictPin + " # " + SetupVerdictVersion + "\n" +
				"        with:\n" +
				"          version: ${{ vars.VERDICT_VERSION }}\n",
			hostEnv: "          FORGEJO_HOST: ${{ github.server_url }}\n" +
				"          FORGEJO_TOKEN: ${{ github.token }}\n",
			// Forgejo injects FORGEJO_TOKEN and GITHUB_TOKEN into every step.
			agentClear: "          GH_TOKEN: \"\"\n" +
				"          GITHUB_TOKEN: \"\"\n" +
				"          FORGEJO_TOKEN: \"\"\n",
			fetchFlag: " --provider forgejo",
			// ready --check refuses provider-unimplemented on a Forgejo bundle,
			// so the step would fail every pull request. The gate still blocks.
			readyStep: "",
		},
	}
}

// The opt-in `/verdict` re-run trigger (STA-485). One predicate decides both
// whether a comment run reviews at all and whether it may supersede a run in
// flight: a maintainer's comment on a pull request whose body is `/verdict`, or
// that command followed by a space and anything else. A comment that fails it
// is skipped by the job gate and lands in a run-unique concurrency group, so it
// can never cancel a review it is not replacing.
const (
	// commentTriggerAuthors names the associations GitHub trusts for a re-run.
	commentTriggerAuthors = `contains(fromJSON('["OWNER","MEMBER","COLLABORATOR"]'), ` +
		"github.event.comment.author_association)"
	// commentTriggerBodies is the accepted body shape: the exact command, or the
	// command followed by a space and more text. Everything else is not a
	// command, and `/verdicts` never matches.
	commentTriggerBodies = `(github.event.comment.body == '/verdict' || ` +
		`startsWith(github.event.comment.body, '/verdict '))`
	// commentTriggerMatches is the whole issue-comment predicate, shared so the
	// job gate and the concurrency key cannot drift apart.
	commentTriggerMatches = "github.event.issue.pull_request != null && " +
		commentTriggerAuthors + " && " + commentTriggerBodies
	// commentTriggerPR reads the pull request number from whichever event ran: a
	// pull_request payload carries it at the top, an issue_comment one under
	// issue. Both name the same pull request.
	commentTriggerPR = "${{ github.event.pull_request.number || github.event.issue.number }}"
)

// withCommentTrigger is the GitHub row with the opt-in `/verdict` re-run
// trigger: one extra event, the shared predicate behind the job gate, and a
// concurrency key a comment that is not a re-run cannot join. The checkout is
// still this repository only: an issue_comment event carries no pull request
// head to check out, so no untrusted code runs beside this repository's
// secrets, and `pull_request_target` never appears.
func (p *ciProvider) withCommentTrigger() *ciProvider {
	vars := *p.vars
	vars.events = "  issue_comment:\n    types: [created]\n"
	vars.pr = commentTriggerPR
	vars.forkGuard = commentTriggerGuard()
	vars.concurrencyGroup = commentTriggerGroup()
	vars.concurrencyNote = commentTriggerNote
	// readyStep was rendered from the provider's own vars at lookup, so the copy
	// re-renders it: it reads the pull request number, and the comment event
	// carries that under issue.
	if vars.readyStep != "" {
		vars.readyStep = readinessStep(&vars)
	}
	withTrigger := *p
	withTrigger.vars = &vars
	withTrigger.headerNote = "# Add a `/verdict` comment on a pull request to re-run the review.\n"
	return &withTrigger
}

// commentTriggerGuard is the job-level if: value for the trigger variant: the
// every-PR fork guard for a pull_request event, and the maintainer's command
// for an issue_comment event. The `|` block keeps the clauses readable; nothing
// here reaches a shell.
func commentTriggerGuard() string {
	return "|\n" +
		"      (github.event_name == 'pull_request' &&\n" +
		"       github.event.pull_request.head.repo.full_name == github.repository) ||\n" +
		"      (github.event_name == 'issue_comment' &&\n" +
		"       github.event.issue.pull_request != null &&\n" +
		"       " + commentTriggerAuthors + " &&\n" +
		"       " + commentTriggerBodies + ")"
}

// commentTriggerGroup is the concurrency key for the trigger variant, and it
// has three routes because a canceled run is not always a re-run. GitHub
// applies concurrency before any job-level if:, so a run the gate will skip
// still cancels whatever shares its group:
//
//   - a pull_request run keeps the pull request's own verdict-<number> group:
//     its check run reports against the head SHA branch protection requires,
//     so nothing a comment does may cancel it;
//   - a matching `/verdict` comment gets verdict-comment-<number>, a group of
//     its own: a second command supersedes the first comment run, and a comment
//     run reports against the default branch SHA, so it shares no key with the
//     required check it is refreshing;
//   - every other comment gets a run-unique group and cancels nothing.
//
// The predicate is the job gate's own, so a comment cannot cancel reviews it
// would not trigger: a non-maintainer's `/verdict` falls through to the no-op
// route.
func commentTriggerGroup() string {
	return "${{ (github.event_name == 'pull_request' && " +
		"format('verdict-{0}', github.event.pull_request.number)) || " +
		"((" + commentTriggerMatches + ") && " +
		"format('verdict-comment-{0}', github.event.issue.number)) || " +
		"format('verdict-noop-{0}', github.run_id) }}"
}

// commentTriggerNote documents the routing beside the key it renders: which
// comment supersedes which run, and why the required check keeps its own group.
const commentTriggerNote = "  # Three routes: a pull_request run keeps verdict-<number> (its check run is\n" +
	"  # the required one, pinned to the PR head SHA), a /verdict comment gets\n" +
	"  # verdict-comment-<number> (it supersedes older comment runs, never the\n" +
	"  # required check), and any other comment gets a run-unique no-op group.\n"

// gitlabInclude is the exact include that makes the standalone pipeline part of
// a project: it is the whole body of a root init creates, and the exact text it
// prints for an operator who already has one.
const gitlabInclude = "include:\n  - local: .gitlab/ci/verdict-review.yml\n"

// gitlabRootTemplate is the minimal root pipeline init creates when the project
// has none. It carries no workflow: rules: — a root that exists is the
// operator's file, and a generated opinion there would suppress their own
// branch and tag pipelines. The standalone job's rules: already select merge
// request pipelines.
const gitlabRootTemplate = `
# One include, so this file stays yours to edit. Delete the include to turn
# the automatic review off; .gitlab/ci/verdict-review.yml is the pipeline.

` + gitlabInclude

// gitlabProvider is the GitLab CI target: one job, one shell, and a merge
// request pipeline rule. It is also the only provider that plans a root file.
func gitlabProvider() *ciProvider {
	provider := &ciProvider{
		name:    "gitlab",
		dirs:    []string{".gitlab", ".gitlab/ci"},
		base:    workflowBase,
		subject: "merge request",
		// A project sets VERDICT_VERSION in Settings > CI/CD > Variables, not in
		// a repository-variable store.
		versionStore: "CI/CD variable",
		render:       renderGitLabWorkflow,
		vars: &ciVars{
			repository: "$CI_PROJECT_PATH",
			pr:         "$CI_MERGE_REQUEST_IID",
			fetchFlag:  " --provider gitlab",
		},
	}
	provider.root = &ciRoot{
		name:    ".gitlab-ci.yml",
		include: gitlabInclude,
		body: func(ci *ciProvider) []byte {
			return append([]byte(ci.header()), gitlabRootTemplate...)
		},
	}
	return provider
}

// RootFile reports a target's second planned file: its repo-relative path and
// exact bytes. ok is false for a single-file target.
func RootFile(ci string) (string, []byte, bool) {
	provider, ok := LookupCI(ci)
	if !ok || provider.root == nil {
		return "", nil, false
	}
	return provider.root.name, provider.root.body(provider), true
}

// IncludeSnippet is the exact text an operator must add to their own root
// pipeline when it already exists. It is "" for a single-file target.
func IncludeSnippet(ci string) string {
	provider, ok := LookupCI(ci)
	if !ok || provider.root == nil {
		return ""
	}
	return provider.root.include
}

// readinessStep renders the spend-saving pre-check for a provider that can run
// it, reusing the provider's own host env.
func readinessStep(vars *ciVars) string {
	return newlineStr + "      - name: Readiness pre-check (saves agent spend)" + newlineStr +
		"        env:" + newlineStr +
		"          VERDICT_REPOSITORY: " + vars.repository + newlineStr +
		"          VERDICT_PR: " + vars.pr + newlineStr +
		vars.hostEnv +
		"        shell: bash" + newlineStr +
		"        run: |" + newlineStr +
		"          verdict ready \"$VERDICT_REPOSITORY\" \"$VERDICT_PR\" --check" + newlineStr
}

// renderOptions is the generated pipeline's per-agent half. keyEnv and
// keySecret are two names: the agent reads the first, the repository stores the
// key under the second. So `--key-secret REVIEW_KEY` on `claude` renders
// `ANTHROPIC_API_KEY: ${{ secrets.REVIEW_KEY }}`, never a `REVIEW_KEY:`
// variable claude does not read.
type renderOptions struct {
	agent      string
	skillAgent string
	keyEnv     string
	keySecret  string
	modelFlag  string
	permission string
	// reviewGrant is the scoped review-write grant verdict run adds for this
	// agent itself, rendered for a PR bundle; "" when the row has none.
	reviewGrant string
	install     string
	// keyDocumented reports whether the catalog row names the variable the
	// agent reads. A row that names none reads the operator's secret name
	// directly, so a GitLab render records that name instead of inventing an
	// alias.
	keyDocumented bool
	// needsTooling and needsShell are set for a row whose review refuses
	// without that opt-in.
	needsTooling bool
	needsShell   bool
	// boxed is set for a row verdict's sandbox confines on a Linux runner in
	// place of its own.
	boxed bool
}

// workflowFor renders the workflow for the requested agent, or returns nil
// when the invocation is not a --ci run.
func (st *state) workflowFor() ([]byte, *core.RefusalError) {
	if st.req.CI == "" {
		return nil, nil
	}
	return RenderWorkflowSpec(WorkflowSpec{
		CI: st.ci.name,
		// The default agent is the service's, not one adapter's: a --ci run
		// that names none wires claude, so the CLI, the facade, and any later
		// adapter render the same bytes from the same request.
		Agent:          firstNonEmpty(st.req.Agent, defaultAgent),
		KeySecret:      st.req.KeySecret,
		CommentTrigger: st.req.CommentTrigger,
	})
}

// WorkflowSpec is one generated workflow's inputs: the provider, the shipped
// agent name whose key the run reads, the repository secret holding that key,
// and whether the opt-in `/verdict` comment trigger joins the pipeline.
type WorkflowSpec struct {
	CI             string
	Agent          string
	KeySecret      string
	CommentTrigger bool
}

// RenderWorkflow renders one provider's every-PR workflow for one shipped
// agent name, taking the key secret from the catalog row unless keySecret names
// one. It is the byte contract the init tests and internal/archtest grade. An
// unknown provider refuses naming the accepted values: the CLI rejects it as a
// usage error first, so this is the service-level defense.
func RenderWorkflow(ci, agent, keySecret string) ([]byte, *core.RefusalError) {
	return RenderWorkflowSpec(WorkflowSpec{CI: ci, Agent: agent, KeySecret: keySecret})
}

// RenderWorkflowSpec renders one workflow from a spec. The comment trigger is
// a GitHub Actions event — `issue_comment` on a pull request — so naming it for
// any other host refuses instead of rendering a file that host would ignore: a
// fail-closed answer, one code away from the operator's typo.
func RenderWorkflowSpec(spec WorkflowSpec) ([]byte, *core.RefusalError) {
	provider, ok := LookupCI(spec.CI)
	if !ok {
		return nil, &core.RefusalError{
			Code:    codeBadSettings,
			Message: core.Msgf("unknown --ci '%s' (want %s)", spec.CI, CIValues()),
		}
	}
	if spec.CommentTrigger {
		if provider.name != "github" {
			return nil, &core.RefusalError{
				Code: codeBadSettings,
				Message: "--comment-trigger needs --ci github: the /verdict trigger is a " +
					"GitHub issue comment",
			}
		}
		provider = provider.withCommentTrigger()
	}
	opts, ref := wiredOptions(spec.Agent, spec.KeySecret)
	if ref != nil {
		return nil, ref
	}
	return provider.render(provider, &opts), nil
}

// wiredOptions resolves one agent name and secret name into render inputs. The
// secret defaults to the catalog row's documented key variable; a row that
// documents none needs an explicit --key-secret.
func wiredOptions(agent, keySecret string) (renderOptions, *core.RefusalError) {
	if keySecret != "" && !keySecretName.MatchString(keySecret) {
		return renderOptions{}, &core.RefusalError{
			Code: codeBadSettings,
			Message: core.Msgf("invalid --key-secret '%s' "+
				"(want an env name like ANTHROPIC_API_KEY)", keySecret),
		}
	}
	row, ok := agentcatalog.Lookup(agent)
	if !ok || row.Launch == nil {
		return renderOptions{}, &core.RefusalError{
			Code:    codeUnknownAgent,
			Message: core.Msgf("unknown agent '%s' (known: %s)", agent, launchNames()),
		}
	}
	secret := firstNonEmpty(keySecret, row.Launch.KeyEnv)
	if secret == "" {
		return renderOptions{}, &core.RefusalError{
			Code: codeBadSettings,
			Message: core.Msgf("agent '%s' has no documented key variable; "+
				"pass --key-secret <NAME> naming the repository secret that holds its key", agent),
		}
	}
	return renderOptions{
		agent:         agent,
		skillAgent:    skillAgent(row),
		keyEnv:        firstNonEmpty(row.Launch.KeyEnv, secret),
		keySecret:     secret,
		keyDocumented: row.Launch.KeyEnv != "",
		modelFlag:     firstNonEmpty(row.Launch.ModelFlag, defaultModelFlag),
		permission:    row.Launch.PermissionHint,
		reviewGrant:   reviewGrant(row.Launch),
		needsTooling:  row.Launch.Tooling.Refusal() != "",
		needsShell:    row.Launch.Shell.Refusal() != "",
		boxed:         len(row.Launch.BoxedArgs) > 0,
		install:       row.Launch.Install,
	}, nil
}

// skillAgent is the name `verdict skill install` takes for this row: the agent
// itself when its catalog row declares a skills directory, else the shared
// agents directory. Most launchable rows declare none, and the installer
// refuses every name outside its own table with `unknown-agent`.
func skillAgent(row agentcatalog.Agent) string {
	if row.Skills != nil {
		return row.Name
	}
	return sharedSkillAgent
}

// skillEnv names the step variable carrying the skill-install agent. A row that
// installs into the shared directory gets its own variable: one workflow never
// spells VERDICT_AGENT twice with two different meanings.
func skillEnv(opts *renderOptions) string {
	if opts.skillAgent == opts.agent {
		return "VERDICT_AGENT"
	}
	return "VERDICT_SKILL_AGENT"
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

// launchNames lists the agents a generated workflow can launch, for the
// unknown-agent refusal.
func launchNames() string {
	var names []string
	for _, row := range agentcatalog.All() {
		if row.Launch != nil {
			names = append(names, row.Name)
		}
	}
	return strings.Join(names, ", ")
}

// optInHint says which opt-ins the row's review refuses without, and what
// each accepts. The workflow passes none of them itself.
func optInHint(opts *renderOptions, indent string) string {
	hint := fmt.Sprintf("%[1]s# %[2]s reviews only on your opt-in, so the line below refuses as written:\n",
		indent, opts.agent)
	if opts.needsTooling {
		hint += indent + "# --allow-agent-tooling lets its own tooling run code from the pull request\n" +
			indent + "# on this runner.\n"
	}
	if opts.needsShell {
		hint += indent + "# --allow-agent-shell lets the pull request talk its model into running\n" +
			indent + "# commands on this runner.\n"
	}
	return hint + indent + "# Or generate this file for an agent that needs no opt-in.\n"
}

// runnerHint opens the agent step with the prerequisite verdict cannot supply:
// the runner must already hold the agent's CLI, because the workflow installs
// verdict and never downloads a third-party agent. The catalog's install
// command rides along as a commented hint — pinning it, or replacing it with a
// runner image that ships the CLI, stays the operator's decision, and this
// generator executes no installer of its own.
func runnerHint(opts *renderOptions, indent string) string {
	hint := fmt.Sprintf("%[1]s# Install %[2]s on the runner before this step: verdict installs\n"+
		"%[1]s# itself and never downloads an agent CLI.\n", indent, opts.agent)
	if opts.needsTooling || opts.needsShell {
		hint = optInHint(opts, indent) + hint
	}
	if opts.install == "" {
		return hint
	}
	return hint + indent + "#   " + opts.install + "\n"
}

// permissionComment is the agent's documented permission flag as a comment:
// verdict never bakes a permission bypass into the agent's argv (STA-463).
// The one grant it does add, a write scoped to the review bundle, is named so
// the workflow reader sees every permission the step carries.
func permissionComment(opts *renderOptions, indent string) string {
	hint := opts.permission
	switch {
	case opts.boxed:
		return indent + "# On a Linux runner verdict's review sandbox confines this agent, so it needs no\n" +
			indent + "# permission flag; the runner needs bubblewrap, and where AppArmor restricts\n" +
			indent + "# unprivileged user namespaces (as on ubuntu-latest) the sysctl\n" +
			indent + "# kernel.apparmor_restrict_unprivileged_userns=0:\n" +
			indent + "# https://github.com/stainless-code/verdict/blob/main/docs/manual.md#review-sandbox\n"
	case opts.reviewGrant != "":
		return indent + "# verdict adds only a write scoped to the review bundle (" + opts.reviewGrant + ");\n" +
			indent + "# this agent's broader documented flag, " + hint + ", stays yours to append inside agent_args.\n"
	case hint == "":
		return indent + "# This agent has no documented permission flag.\n"
	}
	return indent + "# verdict never bakes a permission flag: this agent's documented one is " +
		hint + ",\n" + indent + "# appended by you inside agent_args when the run needs it.\n"
}

// reviewGrant renders the row's review-write grant for a PR bundle, as
// verdict run spells it from the repository root.
func reviewGrant(launch *agentcatalog.Launch) string {
	parts := make([]string, 0, len(launch.ReviewWriteArgs))
	for _, arg := range launch.ReviewWriteArgs {
		parts = append(parts, strings.ReplaceAll(arg, agentcatalog.ReviewDir, "./.verdict/state/<pr>"))
	}
	return strings.Join(parts, " ")
}

// renderWorkflow renders the every-PR workflow: pinned checkout and install
// steps, then the pipeline in the order the gate requires (post before gate).
func renderWorkflow(ci *ciProvider, opts *renderOptions) []byte {
	body := fmt.Appendf(nil, workflowTemplate,
		ci.vars.permissions, ci.vars.pr, ci.vars.jobPermissions, ci.vars.forkGuard,
		CheckoutPin, CheckoutVersion, ci.vars.install,
		skillEnv(opts), opts.skillAgent,
		ci.vars.repository, ci.vars.pr, ci.vars.hostEnv, ci.vars.fetchFlag,
		ci.vars.readyStep, opts.agent, ci.vars.agentClear, opts.keyEnv, opts.keySecret,
		runnerHint(opts, githubRunIndent), permissionComment(opts, githubRunIndent),
		opts.modelFlag, ci.vars.events, ci.vars.concurrencyGroup, ci.vars.concurrencyNote,
	)
	return append([]byte(ci.header()), body...)
}

// workflowTemplate's verbs, in order: the two permission blocks, the PR number
// expression, the job-level fork guard, the checkout pin and the release it
// names, the install step, the skill step's variable and value, the repository
// expression, the fetch flag and readiness step, the agent name, the cleared
// tokens, the agent's key variable and its repository secret, the runner
// prerequisite, the permission comment, the model flag, the extra `on:` events,
// the concurrency key, and that key's note.
const workflowTemplate = `
name: verdict review

on:
  pull_request:
    types: [opened, synchronize, reopened]
%[22]s
%[1]sconcurrency:
%[24]s  group: %[23]s
  cancel-in-progress: true

jobs:
  review:
    name: review + merge gate
    runs-on: ubuntu-latest
    timeout-minutes: 30
%[3]s    # Fork pull requests get no repository secrets and a read-only token, so
    # the agent step cannot start there. Remove this line only to opt in with
    # a token and key you control for untrusted code. A skipped job reads as a
    # pass to branch protection.
    if: %[4]s
    steps:
      - name: Checkout
        uses: actions/checkout@%[5]s # %[6]s
        with:
          # The review controls are read from the PR base commit
          # (git show <base>:<path>), so the checkout must hold it.
          fetch-depth: 0
          persist-credentials: false

%[7]s
      - name: Install the review skill
        env:
          %[8]s: %[9]s
        shell: bash
        run: |
          verdict skill install --agent "$%[8]s"

      - name: Fetch the PR bundle
        env:
          VERDICT_REPOSITORY: %[10]s
          VERDICT_PR: %[11]s
%[12]s        shell: bash
        run: |
          verdict fetch "$VERDICT_REPOSITORY" "$VERDICT_PR"%[13]s
%[14]s
      - name: Agent review (verdict run --agent, your agent + your key)
        env:
          VERDICT_REPOSITORY: %[10]s
          VERDICT_PR: %[11]s
          VERDICT_AGENT: %[15]s
          VERDICT_MODEL: ${{ vars.VERDICT_MODEL }}
%[16]s          %[17]s: ${{ secrets.%[18]s }}
        shell: bash
        run: |
%[19]s%[20]s          agent_args=()
          if [ -n "${VERDICT_MODEL:-}" ]; then agent_args=(-- %[21]s "$VERDICT_MODEL"); fi
          verdict run "$VERDICT_REPOSITORY" "$VERDICT_PR" --agent "$VERDICT_AGENT" "${agent_args[@]}"

      - name: Post the review
        env:
          VERDICT_REPOSITORY: %[10]s
          VERDICT_PR: %[11]s
%[12]s        shell: bash
        run: |
          verdict post "$VERDICT_REPOSITORY" "$VERDICT_PR"

      - name: Review summary (advisory, never gates)
        env:
          VERDICT_REPOSITORY: %[10]s
          VERDICT_PR: %[11]s
%[12]s        shell: bash
        run: |
          verdict report "$VERDICT_REPOSITORY" "$VERDICT_PR"

      - name: Merge gate (findings + freshness + coverage + live threads)
        env:
          VERDICT_REPOSITORY: %[10]s
          VERDICT_PR: %[11]s
%[12]s        shell: bash
        run: |
          verdict gate "$VERDICT_REPOSITORY" "$VERDICT_PR" \
            --max-severity critical --require-head --live auto
`

// renderGitLabWorkflow renders the merge-request pipeline: one job, one shell,
// and script entries in the order the gate requires (post before gate). There
// is no step env, because a GitLab job is a single shell with a single
// variables block.
func renderGitLabWorkflow(ci *ciProvider, opts *renderOptions) []byte {
	body := fmt.Appendf(nil, gitlabWorkflowTemplate,
		ci.vars.repository, ci.vars.pr, opts.agent, gitlabVariables(opts),
		SetupVerdictPin, skillEnv(opts), ci.vars.fetchFlag,
		runnerHint(opts, gitlabRunIndent), permissionComment(opts, gitlabRunIndent),
		opts.modelFlag,
	)
	return append([]byte(ci.header()), body...)
}

// gitlabVariables renders the variable lines a catalog row adds to the shared
// block: the skill-install agent when it differs from the review agent, and the
// model key. Each line is pre-indented and newline-terminated, or "".
func gitlabVariables(opts *renderOptions) string {
	lines := ""
	if opts.skillAgent != opts.agent {
		lines += gitlabVarIndent + "VERDICT_SKILL_AGENT: " + opts.skillAgent + newlineStr
	}
	return lines + gitlabKeyLines(opts)
}

// gitlabKeyLines renders the model-key binding. Two names can differ — the
// variable the agent reads and the CI/CD variable holding the key — and then
// the block aliases one to the other. When both names are the same the block
// carries no alias at all: the operator's masked project variable already
// reaches the job under the name the agent reads. A catalog row that documents
// no key variable reads the secret name itself, so the only useful thing the
// file can state is the name to create.
func gitlabKeyLines(opts *renderOptions) string {
	if opts.keyEnv != opts.keySecret {
		return gitlabVarIndent + opts.keyEnv + ": $" + opts.keySecret + newlineStr
	}
	if !opts.keyDocumented {
		return gitlabVarIndent + "# Set " + opts.keySecret + " as a masked project variable: this" + newlineStr +
			gitlabVarIndent + "# agent reads its key from that name unchanged." + newlineStr
	}
	return ""
}

// gitlabWorkflowTemplate's verbs, in order: the repository and merge request
// expressions, the review agent, the row's extra variables, the installer pin,
// the skill agent, the fetch provider flag, the runner prerequisite, the
// permission comment, and the model flag.
const gitlabWorkflowTemplate = `
verdict-review:
  stage: test
  # Merge request pipelines only. The second clause drops the one pipeline a
  # parent-project member can trigger for a merge request from a fork: there
  # GitLab runs this project's variables against the fork's code.
  rules:
    - if: '$CI_PIPELINE_SOURCE == "merge_request_event" && $CI_MERGE_REQUEST_SOURCE_PROJECT_PATH == $CI_PROJECT_PATH'
  variables:
    # The review controls are read from the merge request base commit
    # (git show <base>:<path>), so the clone must hold the history.
    GIT_DEPTH: "0"
    VERDICT_REPOSITORY: %[1]s
    VERDICT_PR: %[2]s
    VERDICT_AGENT: %[3]s
    GITLAB_HOST: $CI_SERVER_FQDN
%[4]s  interruptible: true
  timeout: 30 minutes
  script:
    # Install verdict from the installer pinned at the release this build
    # ships. VERDICT_VERSION is a CI/CD variable: a release tag, or unset for
    # latest.
    - |
      curl -fsSL "https://raw.githubusercontent.com/stainless-code/verdict/%[5]s/install.sh" \
        | VERDICT_NO_MODIFY_PATH=1 VERDICT_VERSION="${VERDICT_VERSION:-latest}" sh
      export PATH="$HOME/.verdict/bin:$PATH"
    # Install glab on the runner before this pipeline: verdict installs itself
    # and never downloads a host CLI.
    #   https://gitlab.com/gitlab-org/cli/-/releases
    - |
      verdict skill install --agent "$%[6]s"
    - |
      verdict fetch "$VERDICT_REPOSITORY" "$VERDICT_PR"%[7]s
    - |
      verdict ready "$VERDICT_REPOSITORY" "$VERDICT_PR" --check
    - |
%[8]s%[9]s      (
        unset GITLAB_TOKEN GLAB_TOKEN GITLAB_ACCESS_TOKEN OAUTH_TOKEN CI_JOB_TOKEN GLAB_ENABLE_CI_AUTOLOGIN GH_TOKEN GITHUB_TOKEN
        agent_args=()
        if [ -n "${VERDICT_MODEL:-}" ]; then agent_args=(-- %[10]s "$VERDICT_MODEL"); fi
        verdict run "$VERDICT_REPOSITORY" "$VERDICT_PR" --agent "$VERDICT_AGENT" "${agent_args[@]}"
      )
    - |
      verdict post "$VERDICT_REPOSITORY" "$VERDICT_PR"
    - |
      verdict report "$VERDICT_REPOSITORY" "$VERDICT_PR"
    - |
      verdict gate "$VERDICT_REPOSITORY" "$VERDICT_PR" \
        --max-severity critical --require-head --live auto
`
