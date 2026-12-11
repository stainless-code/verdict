// Package agentcatalog owns the capabilities of shipped agents.
package agentcatalog

import (
	"path"
	"slices"
	"strings"
	"unicode"
)

// Home-relative roots, and the names below them, that rows share.
const (
	rootLocalShare  = ".local/share"
	rootClaude      = ".claude"
	rootConfig      = ".config"
	rootPiAgent     = ".pi/agent"
	fileKode        = ".kode.json"
	nameConfig      = "config"
	envXDGData      = "XDG_DATA_HOME"
	envXDGConfig    = "XDG_CONFIG_HOME"
	flagAgentName   = "--agent"
	flagServer      = "--server"
	envClaudeConfig = "CLAUDE_CONFIG_DIR"
	envPiAgentDir   = "PI_CODING_AGENT_DIR"
)

// Agent has optional capabilities; absence keeps it out of that verb.
type Agent struct {
	Launch *Launch
	Skills *Skills
	MCP    *MCP
	// Logins is where the row keeps credentials in files.
	Logins  *Logins
	Name    string
	Aliases []string
}

// Skills describes the user skills directory and its environment override.
type Skills struct {
	Base, Env, Citation string
	Parts               []string
	Order               int
}

// MCP describes the config scope, path, and renderer.
type MCP struct {
	Scope, Path, Format, Citation string
	PrintOnly                     bool
}

// ServerAttach is how verdict runs a row's loopback server itself. Serve
// then the port starts it bound to that port alone (a port another process
// holds on the same address fails the server rather than moving it), and its
// standard input stays open for as long as the launch runs it: `--stdio` ends
// a server that reads EOF at startup. The launch ends the server itself, with
// SIGTERM. The server prints the Ready line once it listens, and the client
// reaches it at URL through Flag. Each pattern's %d is the port.
type ServerAttach struct {
	// Ready is the whole line the server prints once it listens.
	Ready string
	// URL is where the client reaches the server, and Flag the client's flag
	// that takes it.
	URL, Flag string
	// Password is the variable the server and the client read the credential from.
	Password string
	// Citation is the source that states the rest.
	Citation string
	// Serve is the argv after the binary that starts the server, ending where
	// the port goes.
	Serve []string
	// OwnedFlags are the client spellings that choose another server or start
	// a private one: an operator's `--` argument spelling one leaves the
	// launch to its own transport, behind the profile's loopback denial.
	OwnedFlags []string
}

// Launch describes one non-interactive invocation.
type Launch struct {
	// Shell is what a review leaves the model able to run.
	Shell Shell
	// BoxedArgs replace SnapshotWriteArgs on a review inside verdict's
	// sandbox, to turn the CLI's own off: the two do not nest.
	BoxedArgs []string
	Usage     *Usage
	// Project is what the CLI loads from the directory it starts in; a review
	// launch's copy of the tree holds none of it, nor any other row's
	// ([ProjectConfigPaths]).
	Project ProjectConfig
	// Tooling is what the CLI starts by itself over the tree, and how a
	// review turns that off.
	Tooling Tooling
	// ProxySetting names the key of a file in the ephemeral home that the CLI
	// takes as its HTTPS proxy when the environment sets none.
	ProxySetting   *SeedKey
	KeyEnvCitation string
	Citation       string
	Name           string
	Binary         string
	Install        string
	ModelFlag      string
	// ModelAliasCitation is the doc that names ModelFlagAliases.
	ModelAliasCitation string
	PromptFlag         string
	Source             string
	PermissionHint     string
	KeyEnv             string
	// KeychainLoginEnv is, for a CLI whose saved macOS sign-in lives in the
	// login keychain, the variable that signs it in instead when verdict's
	// review sandbox keeps the keychain closed to it: a sandboxed macOS
	// review launch with the keychain closed and the variable unset warns
	// that the sign-in cannot be reached. The keychain opens only to a row
	// whose own login it is (a Library/Keychains state entry, claude's) and
	// only while its shell is denied: with the brokers open, a shell could
	// read every item `security` stored, gh's token among them, so under
	// --allow-shell it stays closed to claude too.
	KeychainLoginEnv   string
	PermissionCitation string
	// SandboxSignIn says whether this row's sign-in has been run live inside
	// verdict's review sandbox. Every other row's sign-in — a prefs-defined
	// agent's included — has not been run there, so a sandboxed review launch
	// that fails says the sandbox may hide the login: the row's auth error
	// names nothing verdict can act on, and no error text is matched to tell
	// one cause from another.
	SandboxSignIn     SignInVerification
	LaunchWarning     string
	ProbeMatch        string
	DiscoveryCitation string
	ResumeCitation    string
	// EditCitation is the doc that states EditArgs.
	EditCitation string
	// ReviewWriteCitation is the doc that states ReviewWriteArgs' rule syntax.
	ReviewWriteCitation string
	// SnapshotWriteCitation is the doc that states SnapshotWriteArgs.
	SnapshotWriteCitation string
	// Server, when set, is a row whose non-interactive run talks to a server
	// over loopback and would start a private one on a kernel-assigned port
	// (opencode's `run` without --server): no profile rule can name that port,
	// so a macOS review launch starts the server itself, on a port verdict
	// chose and the profile allows alone, and points the client at it.
	Server *ServerAttach
	// EgressHosts are the provider hosts, as `host:port`, a Linux review
	// launch may reach through verdict's proxy, the only way out of its
	// network namespace. A non-empty list also states that the CLI was run
	// there and reached its API through the proxy variables: a row with none
	// refuses on Linux. Never add one to a row nobody ran.
	EgressHosts []string
	// EgressEnv are set on those launches, to stop traffic the review does
	// not need from being refused and warned about.
	EgressEnv []string
	// EgressCitation says how those hosts and that run were established.
	EgressCitation string
	// ReviewArgsCitation is the doc that states ReviewArgs and
	// ReviewOwnedFlags.
	ReviewArgsCitation string
	ProbeArgs          []string
	DiscoveryArgs      []string
	// DiscoveryOwnedFlags are the spellings of the flag the restriction
	// itself uses (DiscoveryArgs is that flag and its value). A later
	// spelling may replace verdict's, and one the agent does not parse drops
	// it, so on a review launch verdict owns the flag: an operator spelling
	// after `--`, in any form, refuses unless --allow-shell is set.
	DiscoveryOwnedFlags []string
	ResumeArgs          []string
	// DiscoveryOverrideFlags are the flags that decide the agent's whole tool
	// set. They never drop the shell denial — only --allow-shell does — but
	// they decide the review write grant's question, so they drop the grant.
	DiscoveryOverrideFlags []string
	// ModelFlagAliases are other documented spellings of ModelFlag (codex's
	// -m); the self-review loop's `--` allowlist accepts them beside it.
	ModelFlagAliases []string
	Args             []string
	// EditArgs is the documented flag set that lets the CLI edit files in its
	// working directory non-interactively, with the narrowest shell scope its
	// docs allow and no permission checks skipped. Only `verdict loop` applies
	// it, to its fix spawn — whose contract is editing the working tree; the
	// loop's verify step runs the tests, so the fix needs no shell where the
	// row can deny it. A row with no equally scoped flag leaves it and
	// EditCitation empty: an approval bypass is never an edit grant.
	EditArgs []string
	// PermissionFlags are the row's documented flags that decide what the
	// agent may write or run (permission modes, sandboxes, allow lists, extra
	// writable directories, approval bypasses). An operator spelling of one
	// after `--` owns the review grant's question, so run drops the grant;
	// loop refuses them outright, since its `--` reaches the review of
	// untrusted content. PermissionCitation names the doc.
	PermissionFlags []string
	// ModelConfigFlags are the row's config-override flags, and
	// ModelConfigKeys the settings (a `*` segment is one table name) such an
	// override may set without deciding the agent's permissions: model,
	// provider, and connection settings alone, none that starts, runs, or
	// widens anything. Every other override stays a PermissionFlags spelling.
	ModelConfigFlags []string
	ModelConfigKeys  []string
	// ReviewWriteArgs is the documented grant that lets a review launch write
	// its artifacts without a prompt, scoped to the launch's own output
	// directory: [ReviewDir] in each argument is replaced by that directory as
	// the CLI's rule path. verdict run adds it to every review launch unless
	// the operator's `--` arguments already decide tool permissions (a
	// PermissionFlags or DiscoveryOverrideFlags spelling). A row without an
	// equally scoped option leaves both it and ReviewWriteCitation empty.
	ReviewWriteArgs []string
	// SnapshotWriteArgs is the documented flag set that lets a review launch
	// write in its working directory, for a row whose only write path is
	// that broad. It is sound only because every review launch runs in a
	// disposable snapshot whose expected artifacts alone are copied back:
	// verdict run adds it to real review launches, never to a --print
	// render (that command runs wherever the operator runs it), and drops it
	// like ReviewWriteArgs when the operator's `--` arguments decide
	// permissions.
	SnapshotWriteArgs []string
	// ReviewArgs are the documented flags every review launch carries,
	// --allow-shell or not, and every render prints: they keep the reviewed
	// tree's own agent configuration (settings, hooks, MCP servers) from
	// loading, since that tree is untrusted content.
	ReviewArgs []string
	// ReviewEnv are `NAME=value` variables set on every review launch where
	// the CLI documents one that turns its project configuration off: a second
	// layer behind the copy that leaves it out. ReviewEnvCitation names it.
	ReviewEnv         []string
	ReviewEnvCitation string
	// ReviewOmits are files of the tree this row alone acts on, left out of
	// its review copy beside the ones every row loses (ProjectConfigPaths).
	ReviewOmits ProjectConfig
	// ReviewOwnedFlags are the flags that would undo ReviewArgs or point the
	// agent at configuration or directories outside its review snapshot. An
	// operator spelling of one after `--` refuses on a review launch, as a
	// DiscoveryOwnedFlags spelling does, unless --allow-shell is set: then the
	// operator owns the agent's tool set and its configuration.
	ReviewOwnedFlags []string
	// StateWritable are the home-relative paths, in slash form, where the
	// CLI keeps its own data — sessions, logs, caches, its login's token
	// refresh — the only paths besides its review snapshot a review launch in
	// verdict's OS sandbox may write. They may be read even where the
	// credential table hides a path (claude's macOS login keychain). An entry
	// is a directory (created before a Linux launch so bwrap can bind it), or,
	// ending in `*`, a name prefix for files: one file beside its atomic-write
	// siblings. StateCitation names where each was read or observed.
	StateWritable []string
	// StateReadOnly are the CLI's own config and code under the same roots —
	// settings, plugins, extensions, hooks, agent definitions, MCP config —
	// which a later run outside verdict loads: readable in the sandbox, never
	// writable, so a prompt-injected review cannot persist past it. No
	// StateWritable entry may sit inside one or name one as a prefix. One
	// inside a writable directory names a directory, made before every
	// sandboxed launch so the agent cannot make it its own, and stays
	// read-only over it. A `*` segment matches any one directory
	// (`.claude/projects/*/memory`).
	StateReadOnly []string
	// StateDirs are directories under read-only state the CLI makes at
	// startup and fails without; each is made, empty, before every sandboxed
	// launch, and stays read-only.
	StateDirs []string
	// StateEphemeral are the variables every review launch points at a
	// throwaway directory in its wrapper instead of the CLI's real one —
	// for state a later session would trust — each seeded with no-follow
	// copies of the files Seed names below the real one (its login).
	StateEphemeral []EphemeralVar
	// ProjectState is the per-working-directory state the CLI keeps under
	// one root; a sandboxed review launch may write only its own, made
	// before the launch and removed after.
	ProjectState  *ProjectState
	StateCitation string
	// Confinement is how the CLI confines its own review launch without
	// verdict's OS sandbox, "" for not at all. [OwnSandbox]: its
	// SnapshotWriteArgs start the CLI's own OS sandbox, which verdict's would
	// nest — a nested Seatbelt profile fails on macOS (sandbox_apply:
	// Operation not permitted) — so while those args apply its launch skips
	// verdict's wrapper. [OwnWrites]: its shell is denied and its write grant
	// scoped to the bundle. A host with no OS sandbox refuses every launch unless
	// the operator opts out, [OwnSandbox] rows aside, which run in their own
	// sandbox, warned that their reads are not confined. ConfinementCitation
	// names the doc.
	Confinement         string
	ConfinementCitation string
	// TempEnv are the variables that move the CLI's own scratch directory
	// off a hardcoded host temp root; every review launch points them at its
	// private TMPDIR, since the sandbox closes the host temp roots.
	TempEnv []string
	// StateEnv are the variables that relocate the state: an absolute value
	// replaces its Root, so every StateWritable entry at or below Root moves
	// under the value instead.
	StateEnv []StateVar
}

// SignInVerification is what a row's catalog entry says about its sign-in
// inside verdict's review sandbox.
type SignInVerification string

// SignInVerified is a sign-in run live inside verdict's review sandbox; the
// zero value says nobody has run it.
const SignInVerified SignInVerification = "verified"

// The Confinement values.
const (
	// OwnSandbox is a CLI whose review launch runs its own OS sandbox.
	OwnSandbox = "own-sandbox"
	// OwnWrites is a CLI whose review launch confines its own writes.
	OwnWrites = "own-writes"
)

// StateVar is one environment variable that relocates an agent's state: its
// value stands in for the home-relative Root.
type StateVar struct {
	Name string
	Root string
}

// EphemeralVar is one variable a review launch points at a throwaway
// directory: Root is its home-relative default, Seed the files below the real
// directory copied in first, and SeedKeys, for a JSON seed, the top-level
// keys its copy keeps (every other key dropped).
type EphemeralVar struct {
	SeedKeys map[string][]string
	LoginDB  *LoginDB
	Name     string
	Root     string
	Seed     []string
}

// SeedKey names one top-level key of a JSON file.
type SeedKey struct{ File, Key string }

// LoginDB is a login the CLI keeps in its SQLite database rather than a
// file, as opencode's credential table: a review launch reads the table's
// provider logins read-only from the real database — Path below the real
// directory, or Env's absolute value — and writes them over the seeded copy
// of Into, the login file a fresh database imports when it starts; Env then
// names the throwaway copy's database, so the launch never opens the real
// one.
type LoginDB struct {
	Path string
	Env  string
	Into string
}

// ProjectState is per-working-directory state: Root is the home-relative
// directory (relocated like the row's state) holding one directory per
// working directory, named by the working directory's real path with every
// character but an ASCII letter or digit a dash; MaxSlug is the longest name
// the CLI uses as is (a longer one it shortens unpredictably, so the launch
// gets none); ReadOnly are the subdirectories of it a later session loads.
type ProjectState struct {
	Root     string
	ReadOnly []string
	MaxSlug  int
}

// ReviewDir is the placeholder ReviewWriteArgs carries for the launch's
// output directory.
const ReviewDir = "{review-dir}"

// claude's two restriction flags also keep its language servers off: the
// denial covers the tool that starts one on request, and the grant covers
// only the JSON files a review writes, since an edit starts the server that
// covers the file. Both are the joined `=` form: `--disallowedTools` takes
// `<tools...>`, and the separated form would swallow the directive.
const (
	claudeShellDenial = "--disallowedTools=Bash,PowerShell,LSP"
	claudeReviewGrant = "--allowedTools=Edit(" + ReviewDir + "/**/*.json)"
)

// Usage describes one CLI's structured output that carries its run's cost or
// token usage. Args request it (the first one is the flag an operator's own
// spelling after `--` overrides); Format names the parser that reads it from
// the captured stdout; Citation is the doc that states the output shape.
type Usage struct {
	Format   string
	Citation string
	Args     []string
}

// The structured-output formats verdict parses. Each names one CLI's own
// documented shape; a parse that does not match it measures nothing.
const (
	// UsageClaudeJSON is `claude -p --output-format json`: one result object
	// carrying total_cost_usd and the final text in result.
	UsageClaudeJSON = "claude-json"
	// UsageCodexJSONL is `codex exec --json`: a JSONL event stream whose
	// turn.completed events carry token usage, priced from the operator's
	// settings prices.
	UsageCodexJSONL = "codex-jsonl"
	// UsageOpenCodeJSONL is `opencode run --format json`: a JSONL event stream
	// whose step_finish events carry each step's cost.
	UsageOpenCodeJSONL = "opencode-jsonl"
	// UsagePiJSON is `pi --mode json`: a JSONL event stream whose message_end
	// records carry each message's cost.
	UsagePiJSON = "pi-json"
)

// The provider hosts a Linux review launch may reach.
const (
	hostAnthropic    = "api.anthropic.com:443"
	hostClaudeSignIn = "platform.claude.com:443"
	hostOpenAI       = "api.openai.com:443"
	hostChatGPT      = "chatgpt.com:443"
	hostOpenAISignIn = "auth.openai.com:443"
	// The API hosts were dialed through verdict's proxy; the sign-in hosts
	// are the token endpoints the CLI's own code names.
	egressVerifiedLive = "verified empirically against the agent's CLI"
)

// modelFlag is the argument every shipped row takes a model name on; a row
// whose binary spells it differently carries its own value.
const modelFlag = "--model"

const filePiSettings = "settings.json"

// The docs each row cites for its CLI facts, shared by the launch citation and
// the permission or continuation claim beside it.
const (
	docBobShell  = "https://bob.ibm.com/docs/shell/getting-started/start-bobshell-non-interactive"
	docClaudeCLI = "https://code.claude.com/docs/en/cli-reference.md"
	// docClaudePermissions states the Edit rule syntax: Edit rules cover every
	// built-in file-editing tool, `./path` is relative to the working
	// directory, `//path` is absolute (a Windows path in its /c/... form),
	// and `**` crosses directories — read 2026-11-26.
	docClaudePermissions = "https://code.claude.com/docs/en/permissions"
	// docClaudeHeadless states the json output's result object, including
	// total_cost_usd and the final text in result — read 2026-11-25.
	docClaudeHeadless = "https://code.claude.com/docs/en/headless"
	// docCodexExecJSON states `codex exec --json` and its event stream;
	// codex-rs/exec/src/exec_events.rs holds turn.completed's usage struct —
	// read 2026-11-25.
	docCodexExecJSON = "https://learn.chatgpt.com/docs/non-interactive-mode"
	// docOpenCodeRun states `opencode run --format json`; the event shape
	// (step_finish's part.cost and tokens, text deltas) is in
	// anomalyco/opencode packages/cli/src/run/noninteractive.ts — read
	// 2026-11-25.
	docOpenCodeRun = "https://opencode.ai/docs/cli/commands"
	docCodexReadme = "https://github.com/openai/codex/blob/main/README.md"
	// docCodexConfig documents the sandbox_workspace_write table
	// (writable_roots, exclude_tmpdir_env_var, exclude_slash_tmp).
	docCodexConfig = "https://github.com/openai/codex/blob/main/docs/config.md"
	// docCodexCLIRef lists codex's and codex exec's flags, `--model, -m`
	// among them — read 2026-11-27.
	docCodexCLIRef  = "https://learn.chatgpt.com/docs/developer-commands?surface=cli"
	docOpenCodeCLI  = "https://opencode.ai/docs/cli/"
	docPiCLI        = "https://github.com/badlogic/pi-mono/blob/main/packages/coding-agent/docs/cli.md"
	docPiQuickstart = "https://github.com/badlogic/pi-mono/blob/main/packages/coding-agent/docs/quickstart.md"
	// docPiJSON states `pi --mode json` and its session-event stream, whose
	// message_end records carry the usage (cost included) of one message.
	docPiJSON = "https://github.com/badlogic/pi-mono/blob/main/packages/coding-agent/docs/json.md"
	// docClaudeSettings names ~/.claude/settings.json and ~/.claude.json,
	// and CLAUDE_CONFIG_DIR — read 2026-11-27.
	docClaudeSettings = "https://code.claude.com/docs/en/settings"
	// docClaudeIAM states that macOS keeps Claude Code's credentials in the
	// encrypted macOS Keychain — read 2026-11-27.
	docClaudeIAM = "https://code.claude.com/docs/en/iam"
	// docCodexSandbox states workspace-write's Seatbelt and Landlock
	// sandboxes and what they let the agent write — read 2026-11-27.
	docCodexSandbox = "https://developers.openai.com/codex/security"
	// docAgy is Antigravity CLI's repository — read 2026-11-17.
	docAgy = "https://github.com/google-antigravity/antigravity-cli"
	// docOpenCodeStorage names opencode's data directory
	// (~/.local/share/opencode: auth, sessions, logs), its config directory
	// and its cache (~/.cache/opencode) — read 2026-11-27.
	docOpenCodeStorage = "https://opencode.ai/docs/troubleshooting/"
	// docPiConfig is getAgentDir: PI_CODING_AGENT_DIR, else ~/.pi/agent —
	// read 2026-11-27.
	docPiConfig = "https://github.com/badlogic/pi-mono/blob/main/packages/coding-agent/src/config.ts"
)

const (
	nameClaude   = "claude"
	nameCodex    = "codex"
	nameOpenCode = "opencode"
	argsRun      = "run"
	argsExec     = "exec"
	argsAsk      = "ask"
	argsHelp     = "--help"
)

// The spellings several denials share.
const (
	flagTools           = "--tools"
	flagDisallowedTools = "--disallowed-tools"
	flagExcludeTools    = "--exclude-tools"
	toolBash            = "Bash"
	docKimchiHeadless   = "https://docs.kimchi.dev/docs/coding-headless.md"
	docZCodeCLI         = "https://github.com/zai-org/ZCode/blob/main/apps/zcode-cli/docs/usage/02-cli-reference.md"
)

// flagDisableToolGroups is Bob's tool-group switch, spelled once for the row's
// probe match, its discovery restriction, and the operator spelling that
// replaces it.
const flagDisableToolGroups = "--disable-tool-groups"

// flagPermissionMode is claude's permission-mode flag, spelled once for its
// edit grant, its permission flags, and the mode a review pins.
const flagPermissionMode = "--permission-mode"

// flagSandbox and valueWorkspaceWrite are codex's sandbox flag and the mode
// that writes its working directory.
const (
	flagSandbox         = "--sandbox"
	valueWorkspaceWrite = "workspace-write"
)

// agyLaunchWarning flags Antigravity CLI's headless write soft-denial before
// launch: outside trustedWorkspaces, `agy -p` auto-denies file edits and exits
// 0 with no artifact, while approval flags stay with the operator after `--`.
const agyLaunchWarning = "agy print mode (-p) soft-denies file edits outside trusted workspaces, " +
	"and a review runs in a fresh copy outside them, so review.json may never be written; " +
	"review with claude instead, or opt into a trade-off the manual names " +
	"(a global agy write rule, or -- --dangerously-skip-permissions, your approval bypass)"

const valueHome = "home"

const valueSkills = "skills"

const valueCwd = "cwd"

const valueJSON = "json"

const valueGoose = "goose"

var catalog = []Agent{
	// --agent 'adal' is Sylph's product slug.
	// https://docs.sylph.ai/integration/headless.md — read 2026-11-17
	{
		Name: "adal",
		Logins: &Logins{
			Citation: "https://adal.sylph.ai/install.sh",
			Files:    []string{".adal/adal_oauth_creds.json", ".adal/mcp_oauth"},
		},
		Launch: &Launch{
			Shell:    openShell("https://docs.sylph.ai/llms.txt"),
			Tooling:  closedSource("https://docs.sylph.ai/llms.txt"),
			Project:  ProjectConfig{Paths: []string{".adal"}, Citation: "https://docs.sylph.ai/customize/plugins-and-skills.md"},
			Citation: "https://docs.sylph.ai/integration/headless.md",
			Binary:   "adal", ModelFlag: modelFlag, PromptFlag: "-q",
			Install: "curl -fsSL https://adal.sylph.ai/install.sh | bash",
		},
	},
	// https://github.com/google-antigravity/antigravity-cli — read 2026-11-17
	{
		Name: "agy",
		Logins: &Logins{
			Citation: docAgy,
			Files:    []string{".gemini/antigravity-cli", ".gemini/antigravity"},
		},
		Launch: &Launch{
			Shell:              openShell(docAgy),
			Tooling:            closedSource("https://github.com/google-antigravity/antigravity-cli"),
			Project:            ProjectConfig{Paths: []string{configGemini, configAgents, configAgent}, Citation: docAgy},
			Citation:           docAgy,
			PermissionHint:     "--dangerously-skip-permissions",
			PermissionCitation: "https://github.com/google-antigravity/antigravity-cli",
			Binary:             "agy", ModelFlag: modelFlag, PromptFlag: "-p",
			LaunchWarning: agyLaunchWarning,
			Install:       "curl -fsSL https://antigravity.google/cli/install.sh | bash",
			// ~/.gemini holds its settings, MCP config, plugins and skills,
			// and the conversations, memories, and summaries a later session
			// loads; a review reaches its API with all of it read-only —
			// verified empirically against the agent's CLI.
			StateReadOnly: []string{".gemini"},
			StateCitation: docAgy,
			// Its saved macOS sign-in is a login-keychain item it reads
			// through `security`, and GEMINI_API_KEY connects it instead of a
			// saved sign-in (`agy changelog`) — verified empirically against
			// the agent's CLI.
			KeychainLoginEnv: "GEMINI_API_KEY",
		},
	},
	// https://ampcode.com/docs/markdown/cli/execute-mode — read 2026-11-17
	{
		Name: "amp",
		Logins: &Logins{
			Citation: "https://www.npmjs.com/package/@ampcode/cli",
			Files:    []string{".local/share/amp/secrets.json"},
			Moved:    []LoginVar{{Name: envXDGData, Root: rootLocalShare}},
		},
		Launch: &Launch{
			Shell:   openShell("https://ampcode.com/docs/markdown/cli/settings"),
			Tooling: closedSource("https://ampcode.com/docs/markdown/cli/settings"),
			Project: ProjectConfig{
				Paths:    []string{".amp", configAgents, configClaude},
				Citation: "https://ampcode.com/docs/markdown/cli/settings",
			},
			Citation: "https://ampcode.com/docs/markdown/cli/execute-mode",
			Binary:   "amp", ModelFlag: modelFlag, PromptFlag: "-x",
			Install: "npm install -g @ampcode/cli",
		},
	},
	// --agent 'auggie' is the CLI name for Augment.
	// https://docs.augmentcode.com/cli/reference.md — read 2026-11-17
	{
		Name: "auggie",
		Logins: &Logins{
			Citation: "https://www.npmjs.com/package/@augmentcode/auggie",
			Files:    []string{".augment/session.json"},
			Moved:    []LoginVar{{Name: "AUGMENT_CACHE_DIR", Root: ".augment"}},
		},
		Launch: &Launch{
			// Stated limit: nothing read says --tools caps its subagents, which are
			// built in, carry their own tool lists, and can be defined by you
			// (https://docs.augmentcode.com/cli/subagents.md), so the row counts
			// as having a shell.
			Shell: openShell("https://docs.augmentcode.com/cli/subagents.md"),
			// An allowlist of built-in tools without its shell, and no extension to
			// add one back.
			DiscoveryArgs:       []string{flagTools, "read,edit,write,grep,find,ls", "--no-extensions"},
			DiscoveryCitation:   "https://docs.augmentcode.com/cli/reference.md",
			DiscoveryOwnedFlags: []string{flagTools, "--no-extensions", "--extension", "-e"},
			Tooling:             closedSource("https://docs.augmentcode.com/llms.txt"),
			// .augmentignore: https://docs.augmentcode.com/cli/setup-auggie/workspace-indexing.md
			Project: ProjectConfig{
				Paths:    []string{".augment", ".augmentignore"},
				Citation: "https://docs.augmentcode.com/cli/hooks.md",
			},
			Citation: "https://docs.augmentcode.com/cli/reference.md",
			Binary:   "auggie", ModelFlag: modelFlag,
			Args:    []string{"--print"},
			Install: "npm install -g @augmentcode/auggie@prerelease",
		},
	},
	// --agent 'autohand' is the CLI name for Autohand Code.
	// https://github.com/autohandai/code-cli/blob/main/src/index.ts — read 2026-11-17
	{
		Name: "autohand",
		Logins: &Logins{
			Citation: "https://github.com/autohandai/code-cli/blob/main/src/constants.ts",
			Files: []string{
				".autohand/config.json", ".autohand/config.toml", ".autohand/config.yaml", ".autohand/config.yml",
			},
			Moved: []LoginVar{
				{Name: "AUTOHAND_HOME", Root: ".autohand"},
				{Name: "AUTOHAND_CONFIG", Root: ".autohand/config.json"},
			},
		},
		Launch: &Launch{
			Shell: openShell("https://github.com/autohandai/code-cli/blob/main/src/index.ts"),
			// Its other tools can still start processes, so the row stays unrestricted.
			DiscoveryArgs:       []string{flagDisallowedTools, "run_command"},
			DiscoveryCitation:   "https://github.com/autohandai/code-cli/blob/main/src/index.ts",
			DiscoveryOwnedFlags: []string{flagDisallowedTools},
			Tooling: startsUnstoppably("https://github.com/autohandai/code-cli/blob/main/src/core/EnvironmentBootstrap.ts ; "+
				"https://github.com/autohandai/code-cli/blob/main/src/core/CodeQualityPipeline.ts",
				"dependency installs, linters, type checks, and tests of its own"),
			Project: ProjectConfig{
				Paths:    []string{".autohand"},
				Citation: "https://github.com/autohandai/code-cli/blob/main/README.md",
			},
			// Its command mode manages the project's dependencies and checks from
			// these.
			// It takes skills from a bare skills/ directory and from other tools'
			// own, each one a SKILL.md. Sources:
			// https://github.com/autohandai/code-cli/blob/main/src/constants.ts
			// https://github.com/autohandai/code-cli/blob/main/src/skills/SkillsRegistry.ts
			ReviewOmits: ProjectConfig{
				Paths: []string{
					"package.json", "package-lock.json", "yarn.lock", "pnpm-lock.yaml", "bun.lock", "bun.lockb",
					"Cargo.lock", "go.sum", "poetry.lock", "requirements.txt", fileSkill,
				},
				Citation: "https://github.com/autohandai/code-cli/blob/main/src/core/EnvironmentBootstrap.ts",
			},
			Citation: "https://github.com/autohandai/code-cli/blob/main/src/index.ts",
			Binary:   "autohand", ModelFlag: modelFlag,
			Install: "curl -fsSL https://autohand.ai/install.sh | bash",
		},
	},
	// brew info bob: neovim version manager; brew search --formula /^bob$/ -> bob (clash).
	// `--disable-tool-groups <groups>` "Disable specific tool groups (comma-separated, for example execute,mcp)"
	// https://bob.ibm.com/docs/shell/getting-started/start-bobshell-non-interactive — read 2026-11-17
	{
		Name: "bob",
		Logins: &Logins{
			Citation: "https://bob.ibm.com/docs/shell/configuration/configuring",
			Files:    []string{".bob/settings/auth-secrets.json"},
		},
		Launch: &Launch{
			Shell:   noShell(docBobShell),
			Tooling: closedSource("https://bob.ibm.com/docs/shell/getting-started/start-bobshell-non-interactive"),
			// .bobignore: https://bob.ibm.com/docs/shell/configuration/configuring
			Project: ProjectConfig{
				Paths:    []string{".bob", ".bobignore"},
				Citation: "https://bob.ibm.com/docs/shell/configuration/mcp/mcp-bobshell",
			},
			Citation:  docBobShell,
			Binary:    "bob",
			Args:      []string{argsRun},
			ProbeArgs: []string{argsRun, argsHelp}, ProbeMatch: flagDisableToolGroups,
			// The execute group is the shell; the write path stays open.
			DiscoveryArgs:       []string{flagDisableToolGroups, "execute,mcp"},
			DiscoveryCitation:   docBobShell,
			DiscoveryOwnedFlags: []string{flagDisableToolGroups},
			Install:             "curl -fsSL https://bob.ibm.com/download/bobshell.sh | bash",
		},
	},
	// https://code.claude.com/docs/en/cli-reference.md — read 2026-11-17
	{
		Name: "claude",
		Logins: &Logins{
			Citation: docClaudeIAM,
			Files:    []string{".claude/.credentials.json", ".claude.json", ".claude/backups"},
			Moved:    []LoginVar{{Name: envClaudeConfig, Root: rootClaude}, {Name: envClaudeConfig}},
		},
		Launch: &Launch{
			Shell: noShell(docClaudeCLI + " ; https://code.claude.com/docs/en/tools-reference.md"),
			Tooling: Tooling{
				Citation: "https://code.claude.com/docs/en/tools-reference.md#lsp-tool-behavior" +
					" ; https://code.claude.com/docs/en/plugins/code-intelligence.md",
				Off:  "language servers, which it starts on its LSP tool or on an edit of a file one covers",
				Args: []string{claudeShellDenial, claudeReviewGrant},
			},
			Project:            ProjectConfig{Paths: []string{configClaude, configMCP}, Citation: docClaudeSettings},
			Citation:           docClaudeCLI,
			PermissionHint:     "--permission-mode acceptEdits",
			PermissionCitation: docClaudeCLI,
			// acceptEdits also auto-approves filesystem shell commands (mkdir,
			// rm, mv, sed), so the fix keeps the review's shell denial.
			EditArgs:     []string{flagPermissionMode, "acceptEdits", "--disallowedTools=Bash,PowerShell"},
			EditCitation: docClaudePermissions,
			PermissionFlags: []string{
				flagPermissionMode, "--dangerously-skip-permissions", "--allow-dangerously-skip-permissions",
				"--allowedTools", "--allowed-tools", "--add-dir",
			},
			ReviewWriteArgs:     []string{claudeReviewGrant},
			ReviewWriteCitation: docClaudePermissions,
			KeyEnv:              "ANTHROPIC_API_KEY",
			KeyEnvCitation:      docClaudeCLI,
			Binary:              nameClaude, ModelFlag: modelFlag,
			// The API, and the token endpoint its saved sign-in refreshes at.
			// Its update and telemetry hosts are not provider hosts, and its
			// own switch keeps it from dialing them on every review.
			EgressHosts:    []string{hostAnthropic, hostClaudeSignIn},
			EgressEnv:      []string{"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1"},
			EgressCitation: egressVerifiedLive,
			Args:           []string{"-p"},
			ResumeArgs:     []string{"-c"},
			ResumeCitation: docClaudeCLI,
			// Bash and PowerShell are both denied — a Windows Claude Code reaches
			// the shell through either — and LSP with them, which leaves
			// Read/Glob/Grep/Write for review.json.
			DiscoveryArgs:     []string{claudeShellDenial},
			DiscoveryCitation: docClaudeCLI,
			// `--setting-sources=user` loads the operator's own settings only:
			// the reviewed tree's .claude/settings*.json can carry hooks (shell
			// commands) and allow rules for paths outside the review snapshot.
			// `--strict-mcp-config` loads no MCP server but --mcp-config's, so
			// the tree's .mcp.json starts none. The flags that would undo them
			// or load other configuration are verdict's on a review launch.
			// `--permission-mode default` outranks a settings defaultMode
			// (acceptEdits, bypassPermissions) that would widen its writes —
			// verified empirically against the agent's CLI.
			ReviewArgs:         []string{"--setting-sources=user", "--strict-mcp-config", flagPermissionMode, "default"},
			ReviewArgsCitation: docClaudeCLI,
			ReviewOwnedFlags: []string{
				"--settings", "--setting-sources", "--plugin-dir", "--mcp-config", "--strict-mcp-config",
			},
			// The shell denial is never dropped for an operator flag; a deny rule
			// beats any allow. --tools decides the tool set, so it drops the
			// review write grant.
			DiscoveryOverrideFlags: []string{flagTools},
			Usage: &Usage{
				Format: UsageClaudeJSON, Citation: docClaudeHeadless,
				Args: []string{"--output-format", "json"},
			},
			Install: "curl -fsSL https://claude.ai/install.sh | bash",
			// ~/.claude holds settings, plugins, skills, agents, commands,
			// hooks and output styles beside its session data, and
			// ~/.claude.json holds mcpServers beside its counters, per the
			// settings doc; CLAUDE_CONFIG_DIR relocates ~/.claude. The macOS
			// login lives in the login keychain, which the Security framework
			// reads and writes in-process (token refresh). The data
			// directories and ~/Library/Caches/claude-cli-nodejs, and that it
			// reaches its API with nothing under ~/.claude writable but its
			// debug log and its launch's project directory, were verified
			// empirically against the agent's CLI.
			// Read-only, because a later session loads them as instructions
			// or code: shell-snapshots and session-env (sourced scripts),
			// sessions, todos and file-history (a resumed session's state and
			// the files /rewind restores), backups (a corrupt ~/.claude.json
			// is restored from them), cache and statsig (cached configuration
			// and feature gates). .credentials.json is the Linux login.
			StateWritable: []string{
				".claude/debug", ".claude/.credentials.json*", "Library/Caches/claude-cli-nodejs", "Library/Keychains",
			},
			StateReadOnly: []string{
				".claude.json", ".claude/settings.json", ".claude/settings.local.json", ".claude/plugins",
				".claude/skills", ".claude/agents", ".claude/commands", ".claude/hooks", ".claude/output-styles",
				".claude/CLAUDE.md", ".claude/shell-snapshots", ".claude/session-env", ".claude/sessions",
				".claude/todos", ".claude/file-history", ".claude/backups", ".claude/cache", ".claude/statsig",
			},
			// Its transcript goes to projects/<slug of the working directory's
			// real path, every non-alphanumeric character a dash>, a longer
			// slug than 200 characters ending in a hash it alone computes;
			// memory there holds instructions every later session there
			// loads — verified empirically against the agent's CLI.
			ProjectState: &ProjectState{Root: ".claude/projects", ReadOnly: []string{"memory"}, MaxSlug: 200},
			StateEnv:     []StateVar{{Name: envClaudeConfig, Root: rootClaude}},
			// claude makes /tmp/claude-<uid> whatever TMPDIR says;
			// CLAUDE_CODE_TMPDIR moves it (named in its own disk-quota
			// message) — verified empirically against the agent's CLI.
			TempEnv:       []string{"CLAUDE_CODE_TMPDIR"},
			StateCitation: docClaudeSettings + " ; " + docClaudeIAM,
			// Its keychain sign-in is closed under --allow-shell, which gives
			// it a shell; the API key signs it in instead.
			KeychainLoginEnv: "ANTHROPIC_API_KEY",
			SandboxSignIn:    SignInVerified,
			// Bash and PowerShell denied (DiscoveryArgs) and Edit allowed only
			// under the bundle (ReviewWriteArgs): Write/Edit outside an allow
			// rule are denied in print mode.
			Confinement:         OwnWrites,
			ConfinementCitation: docClaudePermissions,
		},
		Skills: &Skills{
			Base:     valueHome,
			Env:      envClaudeConfig,
			Parts:    []string{rootClaude, valueSkills},
			Order:    1,
			Citation: "https://code.claude.com/docs/en/skills",
		},
		MCP: &MCP{
			Scope:     valueCwd,
			Path:      ".mcp.json",
			Format:    valueJSON,
			PrintOnly: false,
			Citation:  "https://code.claude.com/docs/en/mcp",
		},
	},
	// One-shot: `cline "your prompt"` runs a single turn in yolo mode and exits.
	// https://github.com/cline/cline/blob/main/apps/cli/README.md — read 2026-11-17
	{
		Name: "cline",
		Logins: &Logins{
			Citation: "https://github.com/cline/cline/blob/main/sdk/packages/shared/src/storage/paths.ts",
			Files: []string{
				".cline/data/secrets.json", ".cline/data/settings/providers.json",
				".cline/data/settings/cline_mcp_settings.json",
			},
			Moved: []LoginVar{
				{Name: "CLINE_DIR", Root: ".cline"},
				{Name: "CLINE_DATA_DIR", Root: ".cline/data"},
				{Name: "CLINE_PROVIDER_SETTINGS_PATH", Root: ".cline/data/settings/providers.json"},
				{Name: "CLINE_MCP_SETTINGS_PATH", Root: ".cline/data/settings/cline_mcp_settings.json"},
			},
		},
		Launch: &Launch{
			Shell:   openShell("https://github.com/cline/cline/blob/main/apps/cli/README.md"),
			Tooling: startsNone("https://github.com/cline/cline"),
			// .clineignore:
			// https://github.com/cline/cline/blob/main/apps/vscode/src/core/ignore/ClineIgnoreController.ts
			Project: ProjectConfig{
				Paths:    []string{".cline", ".clinerules", ".clineignore", configClaude, configAgents},
				Citation: "https://github.com/cline/cline/blob/main/sdk/packages/shared/src/storage/paths.ts",
			},
			Citation: "https://github.com/cline/cline/blob/main/apps/cli/README.md",
			Binary:   "cline", ModelFlag: modelFlag,
			Install: "npm install -g cline",
		},
	},
	// --agent 'codearts' is the CLI name for CodeArts Agent.
	// https://support.huaweicloud.com/usermanual-cli/codeartsagent_cli_0034.html — read 2026-11-17
	{
		Name: "codearts",
		Logins: &Logins{
			Citation: "https://cnnorth4-cloudide-marketplace.obs.cn-north-4.myhuaweicloud.com/" +
				"codearts/cli_tui/install_script/install.sh",
			Files: []string{".codeartsdoer/cli-data"},
		},
		Launch: &Launch{
			Shell: openShell("https://support.huaweicloud.com/usermanual-cli/codeartsagent_cli_0034.html"),
			Tooling: Tooling{
				Citation:   "https://support.huaweicloud.com/usermanual-cli/codeartsagent_cli_0034.html",
				Unverified: "its source is closed, and its only language-server toggle changes your own settings",
			},
			Project: ProjectConfig{
				Paths:    []string{".codeartsdoer"},
				Citation: "https://support.huaweicloud.com/usermanual-cli/codeartsagent_cli_0010.html",
			},
			Citation: "https://support.huaweicloud.com/usermanual-cli/codeartsagent_cli_0034.html",
			Binary:   "codearts", ModelFlag: modelFlag,
			Args: []string{argsRun},
			Install: "sh -c \"$(curl -L https://cnnorth4-cloudide-marketplace.obs.cn-north-4.myhuaweicloud.com/" +
				"codearts/cli_tui/install_script/install.sh)\"",
		},
	},
	// https://www.codebuddy.ai/docs/cli/headless — read 2026-11-17
	{
		Name: "codebuddy",
		Logins: &Logins{
			Citation: "https://www.npmjs.com/package/@tencent-ai/codebuddy-code",
			Files: []string{
				".codebuddy/.credentials.json", ".local/share/CodeBuddyExtension/Data/Public/auth",
				"Library/Application Support/CodeBuddyExtension/Data/Public/auth",
			},
			Moved: []LoginVar{{Name: "CODEBUDDY_CONFIG_DIR", Root: ".codebuddy"}},
		},
		Launch: &Launch{
			Shell: noShell("https://www.codebuddy.ai/docs/cli/cli-reference"),
			// An allowlist of built-in tools: no Bash, PowerShell, or subagent.
			DiscoveryArgs:       []string{"--tools=Read,Glob,Grep,Edit,Write"},
			DiscoveryCitation:   "https://www.codebuddy.ai/docs/cli/cli-reference",
			DiscoveryOwnedFlags: []string{flagTools},
			Tooling:             closedSource("https://www.codebuddy.ai/docs/llms.txt"),
			Project: ProjectConfig{
				Paths:    []string{".codebuddy", configMCP},
				Citation: "https://www.codebuddy.ai/docs/cli/settings",
			},
			Citation: "https://www.codebuddy.ai/docs/cli/headless",
			Binary:   "codebuddy", ModelFlag: modelFlag,
			Args:    []string{"-p"},
			Install: "npm install -g @tencent-ai/codebuddy-code",
		},
	},
	// https://github.com/openai/codex/blob/main/README.md — read 2026-11-17
	{
		Name: "codex",
		Logins: &Logins{
			Citation: "https://github.com/openai/codex/blob/main/codex-rs/secrets/src/local.rs",
			Files:    []string{".codex/auth.json", ".codex/.credentials.json", ".codex/secrets", ".codex/.env"},
			Moved:    []LoginVar{{Name: envCodexHome, Root: dirCodex}},
		},
		Launch: &Launch{
			Shell:              boundedShell(docCodexSandbox),
			Tooling:            startsNone("https://github.com/openai/codex/tree/main/codex-rs"),
			Project:            ProjectConfig{Paths: []string{configCodex, configAgents}, Citation: docCodexConfig},
			Citation:           docCodexReadme,
			PermissionHint:     "--sandbox workspace-write",
			PermissionCitation: docCodexReadme,
			EditArgs:           []string{flagSandbox, valueWorkspaceWrite},
			EditCitation:       docCodexReadme,
			// `codex exec` defaults to the read-only sandbox, so a review could
			// only hand its review.json back through stdout salvage; inside the
			// review snapshot the workspace sandbox writes the copy, and only
			// the expected artifacts come back. Its writable roots also hold
			// /tmp unless excluded; TMPDIR is the review's private one.
			SnapshotWriteArgs: []string{
				flagSandbox, valueWorkspaceWrite, "-c", "sandbox_workspace_write.exclude_slash_tmp=true",
				// A writable root in the operator's config.toml would widen the
				// sandbox past the snapshot; the override empties the list.
				"-c", "sandbox_workspace_write.writable_roots=[]",
			},
			SnapshotWriteCitation: docCodexConfig,
			// Inside verdict's sandbox, on Linux, codex's own sandbox is off:
			// verdict's confines it, with the credential files hidden and the
			// kernel keyrings closed, which codex's own leaves open.
			BoxedArgs: []string{flagSandbox, "danger-full-access"},
			// A working directory, a managed worktree, an approval reviewer,
			// or trusted repository hooks would each take the review out of
			// its snapshot or run the tree's own code.
			// --ephemeral persists no session: verdict resumes none, and a
			// later `codex resume` would load one as its context.
			ReviewArgs: []string{"--ephemeral"},
			ReviewOwnedFlags: []string{
				"-C", "--cd", "--worktree", "--approve-for-me", "--dangerously-bypass-hook-trust", "--ephemeral",
				"--ignore-user-config",
			},
			ReviewArgsCitation: docCodexCLIRef,
			// `--model, -m` per the codex CLI reference.
			ModelFlagAliases:   []string{"-m"},
			ModelAliasCitation: docCodexCLIRef,
			// workspace-write also runs shell commands, sandboxed to the
			// workspace; codex documents no edit-only mode.
			PermissionFlags: []string{
				flagSandbox, "-s", "--ask-for-approval", "-a", "--full-auto",
				"--dangerously-bypass-approvals-and-sandbox", "--add-dir",
				// A config override or profile can set sandbox_mode itself, a
				// feature toggle is a config override, --remote runs the agent
				// in an app server outside any sandbox verdict starts, --trust
				// persists trust (MCP commands outside the sandbox included),
				// and -o writes a file wherever it names.
				"-c", "--config", "-p", "--profile", "--enable", "--disable", "--remote",
				"--remote-auth-token-env", "--trust", "-o", "--output-last-message",
			},
			ModelConfigFlags: []string{"-c", "--config"},
			ModelConfigKeys:  codexModelKeys(),
			KeyEnv:           "OPENAI_API_KEY",
			KeyEnvCitation:   docCodexReadme,
			Binary:           nameCodex, ModelFlag: modelFlag,
			// The API-key endpoint, and the ChatGPT sign-in's API and token
			// endpoints.
			EgressHosts:    []string{hostOpenAI, hostChatGPT, hostOpenAISignIn},
			EgressCitation: egressVerifiedLive,
			Args:           []string{argsExec},
			ResumeArgs:     []string{"resume"},
			ResumeCitation: docCodexReadme,
			Usage:          &Usage{Format: UsageCodexJSONL, Citation: docCodexExecJSON, Args: []string{"--json"}},
			Install:        "npm install -g @openai/codex",
			// CODEX_HOME, ~/.codex by default, holds config.toml, AGENTS.md,
			// rules, prompts, skills and plugins beside auth.json, sessions,
			// history and logs — and its cache (MCP tool schemas, the plugin
			// catalog), scratch (plugin and git staging) and tmp/arg0* (the
			// PATH shims of running sessions), which later sessions load or
			// run. So every review launch, its own sandbox or verdict's, gets
			// a throwaway CODEX_HOME in its wrapper seeded with its login and
			// config, and the real one is read-only; with --ephemeral it
			// starts and reaches its API there — verified empirically against
			// the agent's CLI.
			StateReadOnly: []string{dirCodex},
			StateEphemeral: []EphemeralVar{
				{
					Name: envCodexHome, Root: dirCodex, Seed: []string{"auth.json", fileCodexConfig},
					SeedKeys: map[string][]string{fileCodexConfig: codexModelKeys()},
				},
			},
			StateEnv:      []StateVar{{Name: envCodexHome, Root: dirCodex}},
			StateCitation: docCodexReadme,
			SandboxSignIn: SignInVerified,
			// workspace-write runs codex's own Seatbelt (macOS) or
			// Landlock/seccomp (Linux) sandbox, which confines its writes —
			// shell included — to the working directory and temp roots.
			Confinement:         OwnSandbox,
			ConfinementCitation: docCodexSandbox,
		},
		Skills: &Skills{
			Base:     valueHome,
			Env:      envCodexHome,
			Parts:    []string{dirCodex, valueSkills},
			Order:    2,
			Citation: "https://developers.openai.com/codex/skills",
		},
		MCP: &MCP{
			Scope:     "codex",
			Path:      "config.toml",
			Format:    "toml",
			PrintOnly: false,
			Citation:  "https://developers.openai.com/codex/mcp",
		},
	},
	// https://commandcode.ai/docs/headless — read 2026-11-17
	{
		Name: "commandcode",
		Logins: &Logins{
			Citation: "https://www.npmjs.com/package/command-code",
			Files:    []string{".commandcode/auth.json", ".commandcode/credentials.json"},
		},
		Launch: &Launch{
			Shell:   openShell("https://commandcode.ai/llms.txt"),
			Tooling: closedSource("https://commandcode.ai/llms.txt"),
			Project: ProjectConfig{
				Paths: []string{".commandcode", configAgents, configMCP}, Citation: "https://commandcode.ai/docs/hooks",
			},
			Citation: "https://commandcode.ai/docs/headless",
			Binary:   "commandcode", ModelFlag: modelFlag, PromptFlag: "-p",
			Install: "npm i -g command-code@latest",
		},
	},
	// --agent 'continue' is Continue's product slug; the binary is cn.
	// https://github.com/continuedev/continue/blob/main/docs/cli/quickstart.mdx — read 2026-11-17
	{
		Name: "continue",
		Logins: &Logins{
			Citation: "https://github.com/continuedev/continue/blob/main/extensions/cli/src/auth/authEnv.ts",
			Files:    []string{".continue/auth.json", ".continue/.env", ".continue/config.yaml"},
			Moved:    []LoginVar{{Name: "CONTINUE_GLOBAL_DIR", Root: ".continue"}},
		},
		Launch: &Launch{
			Shell: noShell("https://github.com/continuedev/continue/tree/main/extensions/cli/src"),
			// --auto restores every excluded tool, and the subagent tool has a
			// tool set of its own, so both are verdict's.
			DiscoveryArgs:       []string{"--exclude", toolBash},
			DiscoveryCitation:   "https://github.com/continuedev/continue/tree/main/extensions/cli/src",
			DiscoveryOwnedFlags: []string{"--exclude", "--auto", "--beta-subagent-tool"},
			Tooling:             startsNone("https://github.com/continuedev/continue/tree/main/extensions/cli/src"),
			// .continuerc.json and .continueignore:
			// https://github.com/continuedev/continue/blob/main/core/config/json/loadRcConfigs.ts
			// https://github.com/continuedev/continue/blob/main/core/indexing/walkDir.ts
			Project: ProjectConfig{
				Paths:    []string{".continue", ".continuerc.json", ".continueignore", configClaude},
				Citation: "https://github.com/continuedev/continue/blob/main/extensions/cli/src/hooks/hookConfig.ts",
			},
			Citation: "https://github.com/continuedev/continue/blob/main/docs/cli/quickstart.mdx",
			Binary:   "cn", ModelFlag: modelFlag,
			Args:    []string{"-p"},
			Install: "npm i -g @continuedev/cli",
		},
	},
	// https://docs.github.com/en/copilot/how-tos/copilot-cli/automate-copilot-cli/run-cli-programmatically — read 2026-11-17
	{
		Name: "copilot",
		Logins: &Logins{
			Citation: "https://docs.github.com/en/copilot/reference/copilot-cli-reference/cli-config-dir-reference",
			Files: []string{
				".config/github-copilot", ".copilot/config.json", ".copilot/providers.json",
				".copilot/mcp-oauth-config", ".copilot/mcp-secrets",
			},
			Moved: []LoginVar{{Name: envXDGConfig, Root: rootConfig}, {Name: "COPILOT_HOME", Root: ".copilot"}},
		},
		Launch: &Launch{
			Shell: noShell("https://docs.github.com/en/copilot/reference/copilot-cli-reference/cli-command-reference"),
			// An allowlist: excluding the shell by name leaves other tools that run
			// commands. It holds under --allow-all, verified against the agent's CLI.
			DiscoveryArgs:       []string{"--available-tools=view,create,edit,apply_patch,grep,glob"},
			DiscoveryCitation:   "https://docs.github.com/en/copilot/reference/copilot-cli-reference/cli-command-reference",
			DiscoveryOwnedFlags: []string{"--available-tools"},
			Tooling: startsUnstoppably("https://docs.github.com/en/copilot/concepts/agents/copilot-cli/lsp-servers",
				"the language servers you or its plugins configure"),
			Project: ProjectConfig{
				Paths: []string{
					".github/copilot", ".github/hooks", ".github/mcp.json", ".github/lsp.json", ".github/agents",
					".github/skills", ".github/extensions", configVSCode, configMCP, configClaude, configAgents,
				},
				Citation: "https://docs.github.com/en/copilot/reference/copilot-cli-reference/cli-config-dir-reference",
			},
			Citation: "https://docs.github.com/en/copilot/how-tos/copilot-cli/automate-copilot-cli/run-cli-programmatically",
			Binary:   "copilot", ModelFlag: modelFlag, PromptFlag: "-p",
			ReviewEnv: []string{"GITHUB_COPILOT_PROMPT_MODE_REPO_HOOKS=false"},
			ReviewEnvCitation: "https://docs.github.com/en/copilot/reference/copilot-cli-reference/" +
				"cli-command-reference",
			Install: "npm install -g @github/copilot",
		},
		Skills: &Skills{
			Base:     valueHome,
			Env:      "",
			Parts:    []string{".copilot", valueSkills},
			Order:    5,
			Citation: "https://docs.github.com/en/copilot/concepts/agents/about-agent-skills",
		},
		MCP: &MCP{
			Scope:     valueCwd,
			Path:      ".vscode/mcp.json",
			Format:    valueJSON,
			PrintOnly: true,
			Citation:  "https://code.visualstudio.com/docs/copilot/customization/mcp-servers",
		},
	},
	// brew info cortex: Prometheus long-term storage; brew search --formula /^cortex$/ -> cortex (clash).
	// `--bypass, --dangerously-allow-all-tool-calls` "Enable bypass mode, automatically approving all tool calls"
	// https://docs.snowflake.com/en/user-guide/cortex-code/cli-reference — read 2026-11-17
	{
		Name: "cortex",
		Logins: &Logins{
			Citation: "https://docs.snowflake.com/en/user-guide/cortex-code/settings",
			Files:    []string{".snowflake/connections.toml", ".snowflake/config.toml"},
			Moved:    []LoginVar{{Name: "SNOWFLAKE_HOME", Root: ".snowflake"}},
		},
		Launch: &Launch{
			Shell: openShell("https://docs.snowflake.com/en/user-guide/cortex-code/cli-reference"),
			// Removes Bash only; the row stays unrestricted.
			DiscoveryArgs:       []string{flagDisallowedTools, toolBash},
			DiscoveryCitation:   "https://docs.snowflake.com/en/user-guide/cortex-code/cli-reference",
			DiscoveryOwnedFlags: []string{flagDisallowedTools},
			Tooling:             closedSource("https://docs.snowflake.com/en/user-guide/cortex-code/settings"),
			Project: ProjectConfig{
				Paths:    []string{".cortex", ".snowflake", configClaude},
				Citation: "https://docs.snowflake.com/en/user-guide/cortex-code/extensibility",
			},
			Citation: "https://docs.snowflake.com/en/user-guide/cortex-code/cli-reference",
			Binary:   "cortex", ModelFlag: modelFlag, PromptFlag: "-p",
			ProbeArgs: []string{argsHelp}, ProbeMatch: "--dangerously-allow-all-tool-calls",
			Install: "curl -qLsS https://ai.snowflake.com/static/cc-scripts/install.sh | sh",
		},
	},
	// https://github.com/charmbracelet/crush/blob/main/internal/cmd/run.go — read 2026-11-17
	{
		Name: "crush",
		Logins: &Logins{
			Citation: "https://github.com/charmbracelet/crush/blob/main/internal/config/load.go",
			Files:    []string{".local/share/crush/crush.json"},
			Moved: []LoginVar{
				{Name: envXDGData, Root: rootLocalShare},
				{Name: "CRUSH_GLOBAL_DATA", Root: ".local/share/crush"},
			},
		},
		Launch: &Launch{
			Shell: openShell("https://github.com/charmbracelet/crush/blob/main/internal/cmd/run.go"),
			Tooling: startsUnstoppably("https://github.com/charmbracelet/crush/blob/main/internal/lsp/manager.go",
				"the language servers you configure, when it reads a file one covers"),
			// .crushignore: https://github.com/charmbracelet/crush/blob/main/internal/fsext/ls.go
			Project: ProjectConfig{
				Paths: []string{
					"crush.json", ".crush.json", "crushrc", ".crushrc", ".crush", ".crushignore", configAgents, configClaude, configCursor,
				},
				Citation: "https://github.com/charmbracelet/crush/blob/main/internal/config/load.go",
			},
			Citation: "https://github.com/charmbracelet/crush/blob/main/internal/cmd/run.go",
			Binary:   "crush", ModelFlag: modelFlag,
			Args:    []string{argsRun},
			Install: "brew install charmbracelet/tap/crush",
		},
	},
	// https://cursor.com/docs/cli/headless — read 2026-11-17
	{
		Name: "cursor",
		Logins: &Logins{
			Citation: "https://cursor.com/install",
			Files:    []string{".cursor/auth.json", ".cursor/projects", ".config/cursor/auth.json"},
			Moved:    []LoginVar{{Name: envXDGConfig, Root: rootConfig}, {Name: "CURSOR_DATA_DIR", Root: ".cursor"}},
		},
		Launch: &Launch{
			Shell:   openShell("https://cursor.com/docs/cli/reference/permissions.md"),
			Tooling: closedSource("https://cursor.com/llms.txt"),
			// The ignore files: https://cursor.com/docs/context/ignore-files
			Project: ProjectConfig{
				Paths:    []string{configCursor, ".cursorignore", ".cursorindexingignore", configClaude, configCodex, configAgents},
				Citation: "https://cursor.com/docs/context/mcp",
			},
			Citation: "https://cursor.com/docs/cli/headless",
			Binary:   "cursor-agent", ModelFlag: modelFlag,
			Args:    []string{"-p"},
			Install: "curl https://cursor.com/install -fsS | bash",
		},
		Skills: &Skills{
			Base:     valueHome,
			Env:      "",
			Parts:    []string{".cursor", valueSkills},
			Order:    3,
			Citation: "https://cursor.com/docs/context/skills",
		},
		MCP: &MCP{
			Scope:     valueCwd,
			Path:      ".cursor/mcp.json",
			Format:    valueJSON,
			PrintOnly: false,
			Citation:  "https://cursor.com/docs/context/mcp",
		},
	},
	// --agent 'dcode' is the CLI name for Deep Agents.
	// https://github.com/langchain-ai/deepagents/blob/main/libs/code/deepagents_code/main.py — read 2026-11-17
	{
		Name: "dcode",
		Logins: &Logins{
			Citation: "https://github.com/langchain-ai/deepagents/blob/main/libs/code/deepagents_code/_paths.py",
			Files:    []string{".deepagents/.env", ".deepagents/.state/auth.json", ".deepagents/.state/mcp-tokens"},
			Moved:    []LoginVar{{Name: "DEEPAGENTS_HOME", Root: ".deepagents"}},
		},
		Launch: &Launch{
			Shell:   openShell("https://github.com/langchain-ai/deepagents/blob/main/libs/code/deepagents_code/main.py"),
			Tooling: startsNone("https://github.com/langchain-ai/deepagents/blob/main/libs/code/deepagents_code/local_context.py"),
			Project: ProjectConfig{
				Paths:    []string{".deepagents", configAgents, configMCP},
				Citation: "https://github.com/langchain-ai/deepagents/blob/main/libs/code/deepagents_code/project_utils.py",
			},
			Citation: "https://github.com/langchain-ai/deepagents/blob/main/libs/code/deepagents_code/main.py",
			Binary:   "dcode", ModelFlag: modelFlag, PromptFlag: "-n",
			Install: "curl -LsSf https://langch.in/dcode | bash",
		},
	},
	// --agent 'devin' is the product slug for Devin for Terminal.
	// https://docs.devin.ai/cli/reference/commands.md — read 2026-11-17
	{
		Name: "devin",
		Logins: &Logins{
			Citation: "https://docs.devin.ai/cli/enterprise/devin-auth.md",
			Files:    []string{".local/share/devin/credentials.toml"},
			Moved:    []LoginVar{{Name: envXDGData, Root: rootLocalShare}},
		},
		Launch: &Launch{
			Shell:   openShell("https://docs.devin.ai/cli/reference/commands.md"),
			Tooling: closedSource("https://docs.devin.ai/llms.txt"),
			// Plugins of the repository: https://docs.devin.ai/cli/extensibility/plugins/overview.md
			// The ignore files: https://docs.devin.ai/desktop/context-awareness/devin-ignore
			Project: ProjectConfig{
				Paths: []string{
					".devin", ".devin-plugin", ".claude-plugin", ".devinignore", ".codeiumignore", ".windsurfignore", configClaude,
				},
				Citation: "https://docs.devin.ai/cli/extensibility/hooks.md",
			},
			Citation: "https://docs.devin.ai/cli/reference/commands.md",
			Binary:   "devin", ModelFlag: modelFlag, PromptFlag: "-p",
			Install: "curl -fsSL https://cli.devin.ai/install.sh | bash",
		},
	},
	// https://github.com/truffle-ai/dexto/blob/main/packages/cli/src/cli/commands/run/register.ts — read 2026-11-17
	{
		Name: "dexto",
		Logins: &Logins{
			Citation: "https://github.com/truffle-ai/dexto/blob/main/packages/agent-management/src/utils/path.ts",
			Files:    []string{".dexto/auth.json", ".dexto/.env"},
		},
		Launch: &Launch{
			Shell:    openShell("https://github.com/truffle-ai/dexto/blob/main/packages/cli/src/cli/commands/run/register.ts"),
			Tooling:  startsNone("https://github.com/truffle-ai/dexto/blob/main/packages/agent-management/src/plugins/validate-plugin.ts"),
			Project:  ProjectConfig{Paths: []string{".dexto"}, Citation: "https://github.com/truffle-ai/dexto/blob/main/README.md"},
			Citation: "https://github.com/truffle-ai/dexto/blob/main/packages/cli/src/cli/commands/run/register.ts",
			Binary:   "dexto", ModelFlag: modelFlag,
			Args:    []string{argsRun},
			Install: "npm install -g dexto",
		},
	},
	// https://docs.factory.com/droid-cli/cli-reference.md — read 2026-11-17
	{
		Name: "droid",
		Logins: &Logins{
			Citation: "https://app.factory.ai/cli",
			Files: []string{
				".factory/auth.v2.file", ".factory/auth.v2.key", ".factory/auth.v2.keyring",
				".factory/auth.v2.loginkeychain", ".factory/auth.encrypted", ".factory/auth.json",
				".factory/config.json", ".factory/computer-identity", ".factory/prem-auth",
				".factory/mcp-oauth.v2.file", ".factory/mcp-oauth.v2.key",
			},
			Moved: []LoginVar{{Name: "FACTORY_HOME_OVERRIDE"}},
		},
		Launch: &Launch{
			Shell: noShell("https://docs.factory.com/droid-cli/cli-reference.md"),
			// An allowlist without Execute, which exec mode otherwise allows.
			DiscoveryArgs:       []string{"--only-tools=Read,LS,Grep,Glob,Create,Edit"},
			DiscoveryCitation:   "https://docs.factory.com/droid-cli/cli-reference.md",
			DiscoveryOwnedFlags: []string{"--only-tools", "--add-tools"},
			Tooling:             closedSource("https://docs.factory.com/llms.txt"),
			// Its settings, hooks, MCP servers, droids, commands and skills all sit
			// under .factory, and it reads the vendor-neutral directories too.
			Project: ProjectConfig{
				Paths:    []string{".factory", configAgent, configAgents, configClaude},
				Citation: "https://docs.factory.com/droid-cli/settings.md",
			},
			Citation: "https://docs.factory.com/droid-cli/cli-reference.md",
			Binary:   "droid", ModelFlag: modelFlag,
			Args:    []string{argsExec},
			Install: "curl -fsSL https://app.factory.ai/cli | sh",
		},
	},
	// brew info forge: ArrayFire visualization; brew search --formula /^forge$/ -> forge (clash).
	// `#[arg(long, alias = "cid")] pub conversation_id: Option<ConversationId>,`
	// https://github.com/tailcallhq/forgecode/blob/main/crates/forge_main/src/cli.rs — read 2026-11-17
	{
		Name: "forge",
		Logins: &Logins{
			Citation: "https://github.com/tailcallhq/forgecode/blob/main/crates/forge_config/src/reader.rs",
			Files: []string{
				".forge/.credentials.json", ".forge/.mcp-credentials.json", "forge/.credentials.json",
				"forge/.mcp-credentials.json",
			},
			Moved: []LoginVar{{Name: "FORGE_CONFIG", Root: ".forge"}},
		},
		Launch: &Launch{
			Shell:   openShell("https://github.com/tailcallhq/forgecode/blob/main/crates/forge_main/src/cli.rs"),
			Tooling: startsNone("https://github.com/tailcallhq/forgecode/tree/main/crates"),
			Project: ProjectConfig{
				Paths:    []string{".forge", "forge.yaml", ".forge.toml", configMCP},
				Citation: "https://github.com/tailcallhq/forgecode/blob/main/README.md",
			},
			Citation: "https://github.com/tailcallhq/forgecode/blob/main/crates/forge_main/src/cli.rs",
			Binary:   "forge", PromptFlag: "-p",
			ProbeArgs: []string{argsHelp}, ProbeMatch: "--conversation-id",
			Install: "curl -fsSL https://forgecode.dev/cli | sh",
		},
	},
	// brew info fx: terminal JSON viewer; brew search --formula /^fx$/ -> fx (clash).
	// `fx ask` documents `--model`, `--effort`, `--fast`, `--ultrafast` per request
	// https://fx.sh/docs/using-fx/fx-ask — read 2026-11-17
	{
		Name: "fx",
		Logins: &Logins{
			Citation: "https://fx.sh/docs/getting-started/authentication",
			Files: []string{
				".fx/auth.json", ".fx/chatgpt-auth.json", ".fx/google-auth.json", ".fx/grok-auth.json",
				".fx/api-key", ".fx/gemini-api-key", ".fx/mcp-credentials", ".fx/slack/installation.json",
			},
		},
		Launch: &Launch{
			Shell:   openShell("https://fx.sh/llms-full.txt"),
			Tooling: closedSource("https://fx.sh/llms-full.txt"),
			// Its settings, agents and MCP servers, and the other CLIs' directories
			// it takes skills from.
			Project: ProjectConfig{
				Paths: []string{
					".fx", ".fx.json", ".claw", configCodex, configClaude, configAgents, configOCDir, configMCP,
				},
				Citation: "https://fx.sh/llms-full.txt",
			},
			// It also takes skills from a bare skills/ directory, which in other
			// repositories is ordinary code: only the file that makes one goes.
			ReviewOmits: ProjectConfig{Paths: []string{fileSkill}, Citation: "https://fx.sh/llms-full.txt"},
			Citation:    "https://fx.sh/docs/using-fx/fx-ask",
			Binary:      "fx", ModelFlag: modelFlag,
			Args:      []string{argsAsk},
			ProbeArgs: []string{argsAsk, argsHelp}, ProbeMatch: "--ultrafast",
			Install: "curl -fsSL https://fx.sh/setup.sh | bash",
		},
	},
	// https://github.com/google-gemini/gemini-cli/blob/main/README.md — read 2026-11-17
	{
		Name: "gemini",
		Logins: &Logins{
			Citation: "https://github.com/google-gemini/gemini-cli/blob/main/packages/core/src/config/storage.ts",
			Files: []string{
				".gemini/oauth_creds.json", ".gemini/gemini-credentials.json", ".gemini/mcp-oauth-tokens.json",
				".gemini/a2a-oauth-tokens.json", ".gemini/.env", ".env",
			},
			Moved: []LoginVar{{Name: "GEMINI_CLI_HOME"}},
		},
		Launch: &Launch{
			Shell:   openShell("https://github.com/google-gemini/gemini-cli/tree/main/packages/core/src/policy"),
			Tooling: startsNone("https://github.com/google-gemini/gemini-cli/tree/main/packages/core/src/tools"),
			// .geminiignore:
			// https://github.com/google-gemini/gemini-cli/blob/main/packages/core/src/config/constants.ts
			Project: ProjectConfig{
				Paths:    []string{configGemini, ".geminiignore", configEnv, configAgents},
				Citation: "https://github.com/google-gemini/gemini-cli/blob/main/docs/reference/configuration.md",
			},
			Citation: "https://github.com/google-gemini/gemini-cli/blob/main/README.md",
			Binary:   "gemini", ModelFlag: modelFlag, PromptFlag: "-p",
			Install: "npm install -g @google/gemini-cli",
		},
		Skills: &Skills{
			Base:     valueHome,
			Env:      "",
			Parts:    []string{".gemini", valueSkills},
			Order:    6,
			Citation: "https://geminicli.com/docs/cli/skills/",
		},
		MCP: &MCP{
			Scope:     valueHome,
			Path:      ".gemini/settings.json",
			Format:    valueJSON,
			PrintOnly: false,
			Citation:  "https://geminicli.com/docs/tools/mcp-server/",
		},
	},
	// https://github.com/aaif-goose/goose/blob/main/documentation/docs/guides/running-tasks.md — read 2026-11-17
	{
		Name: valueGoose,
		Logins: &Logins{
			Citation: "https://github.com/aaif-goose/goose/blob/main/crates/goose/src/config/base.rs",
			Files: []string{
				".config/goose/secrets.yaml", ".config/goose/chatgpt_codex/tokens.json",
				".config/goose/gemini_oauth/tokens.json", ".config/goose/githubcopilot/info.json",
				".config/goose/kimicode/token.json", ".config/goose/muse_code/token.json",
				".config/goose/xai_oauth/tokens.json", ".config/goose/databricks/oauth", ".config/goose/tls",
			},
			Moved: []LoginVar{
				{Name: envXDGConfig, Root: rootConfig},
				{Name: "GOOSE_PATH_ROOT", Root: ".config/goose", To: nameConfig},
			},
		},
		Launch: &Launch{
			Shell:   openShell("https://github.com/aaif-goose/goose/blob/main/documentation/docs/guides/running-tasks.md"),
			Tooling: startsNone("https://github.com/aaif-goose/goose/tree/main/crates/goose/src"),
			Project: ProjectConfig{
				Paths:    []string{".goose", configAgents},
				Citation: "https://github.com/aaif-goose/goose/blob/main/documentation/docs/guides/context-engineering/plugins.md",
			},
			Citation: "https://github.com/aaif-goose/goose/blob/main/documentation/docs/guides/running-tasks.md",
			Binary:   valueGoose, ModelFlag: modelFlag, PromptFlag: "-t",
			Args:    []string{argsRun},
			Install: "brew install block-goose-cli",
		},
		Skills: &Skills{
			Base:     nameConfig,
			Env:      "",
			Parts:    []string{valueGoose, valueSkills},
			Order:    7,
			Citation: "https://block.github.io/goose/docs/guides/context-engineering/using-skills/",
		},
		MCP: &MCP{
			Scope:     valueHome,
			Path:      ".config/goose/config.yaml",
			Format:    "yaml",
			PrintOnly: true,
			Citation:  "https://block.github.io/goose/docs/getting-started/using-extensions/",
		},
	},
	// brew info grok: regex tool; brew search --formula /^grok$/ -> grok (clash).
	// headless flags list `--prompt-json <JSON>`
	// https://github.com/xai-org/grok-build/blob/main/crates/codegen/xai-grok-pager/docs/user-guide/14-headless-mode.md — read 2026-11-17
	{
		Name: "grok",
		Logins: &Logins{
			Citation: "https://github.com/xai-org/grok-build/blob/main/crates/codegen/xai-grok-mcp/src/credentials.rs",
			Files:    []string{".grok/auth.json", ".grok/mcp_credentials.json"},
			Moved:    []LoginVar{{Name: "GROK_HOME", Root: ".grok"}},
		},
		Launch: &Launch{
			Shell: noShell("https://github.com/xai-org/grok-build/blob/main/crates/codegen/xai-grok-tools/src/permission_access.rs"),
			// A deny rule wins in every permission mode, and Monitor is Bash access.
			// A bare Agent entry blocks every subagent (--no-subagents is not read
			// by a headless run):
			// https://github.com/xai-org/grok-build/blob/main/crates/codegen/xai-grok-pager/docs/user-guide/14-headless-mode.md
			DiscoveryArgs:       []string{"--deny=Bash", "--disallowed-tools=Agent"},
			DiscoveryCitation:   "https://github.com/xai-org/grok-build/blob/main/crates/codegen/xai-grok-tools/src/permission_access.rs",
			DiscoveryOwnedFlags: []string{"--deny", "--disallowed-tools"},
			Tooling: startsUnstoppably(
				"https://github.com/xai-org/grok-build/blob/main/crates/codegen/xai-grok-pager/docs/user-guide/05-configuration.md",
				"the language servers you or its trusted plugins configure"),
			// .envrc, which load_envrc puts into its shell:
			// https://docs.grok.com/build/settings/reference.md
			Project: ProjectConfig{
				Paths:    []string{".grok", ".envrc", configCursor, configClaude, configAgents, configMCP},
				Citation: "https://docs.grok.com/build/features/hooks.md",
			},
			Citation: "https://github.com/xai-org/grok-build/blob/main/crates/codegen/" +
				"xai-grok-pager/docs/user-guide/14-headless-mode.md",
			Binary: "grok", ModelFlag: modelFlag, PromptFlag: "-p",
			ProbeArgs: []string{argsHelp}, ProbeMatch: "--prompt-json",
			Install: "curl -fsSL https://x.ai/cli/install.sh | bash",
		},
	},
	// --agent 'hermes' is the CLI name for Hermes Agent.
	// https://github.com/NousResearch/hermes-agent/blob/main/hermes_cli/_parser.py — read 2026-11-17
	{
		Name: "hermes",
		Logins: &Logins{
			Citation: "https://github.com/NousResearch/hermes-agent/blob/main/agent/file_safety.py",
			Files: []string{
				".hermes/auth.json", ".hermes/auth.json.corrupt", ".hermes/.env", ".hermes/.op.env",
				".hermes/.anthropic_oauth.json", ".hermes/auth/google_oauth.json", ".hermes/google_token.json",
				".hermes/google_client_secret.json", ".hermes/google_oauth_pending.json",
				".hermes/webhook_subscriptions.json", ".hermes/bws_cache.json", ".hermes/bws_cache.enc.json",
				".hermes/op_cache.json", ".hermes/photon-sidecar.json", ".hermes/mcp-tokens", ".hermes/vault",
				".hermes/pairing", ".hermes/platforms/pairing", ".hermes/whatsapp/session",
				".hermes/platforms/whatsapp/session", ".hermes/matrix/store", ".hermes/platforms/matrix/store",
				".hermes/backend_migration", ".hermes/browser-profile", ".hermes/webapp", ".hermes/profiles",
			},
			Moved: []LoginVar{{Name: "HERMES_HOME", Root: ".hermes"}},
		},
		Launch: &Launch{
			Shell: openShell("https://github.com/NousResearch/hermes-agent/blob/main/hermes_cli/_parser.py"),
			Tooling: startsUnstoppably("https://github.com/NousResearch/hermes-agent/blob/main/hermes_cli/config_defaults.py ; "+
				"https://github.com/NousResearch/hermes-agent/blob/main/tools/file_operations_lint.py",
				"language servers and per-file linters over what it writes"),
			Project: ProjectConfig{
				Paths: []string{".hermes"}, Citation: "https://github.com/NousResearch/hermes-agent/blob/main/hermes_cli/plugins.py",
			},
			Citation: "https://github.com/NousResearch/hermes-agent/blob/main/hermes_cli/_parser.py",
			Binary:   "hermes", ModelFlag: modelFlag, PromptFlag: "-z",
			ReviewEnv:         []string{"HERMES_ENABLE_PROJECT_PLUGINS=0"},
			ReviewEnvCitation: "https://github.com/NousResearch/hermes-agent/blob/main/hermes_cli/plugins.py",
			Install:           "curl -fsSL https://hermes-agent.nousresearch.com/install.sh | bash",
		},
	},
	// brew info jazz: no formula; brew search --formula /^jazz$/ -> none (no known clash, no probe).
	// jazz run needs --agent <id>; pass it after '--'.
	// https://github.com/lvndry/jazz/blob/main/docs/commands.md — read 2026-11-17
	{
		Name: "jazz",
		Logins: &Logins{
			Citation: "https://github.com/lvndry/jazz/blob/main/packages/adapters/src/secrets/keyring.ts",
			Files:    []string{".jazz/secrets.json"},
			Moved:    []LoginVar{{Name: "JAZZ_HOME", Root: ".jazz"}},
		},
		Launch: &Launch{
			Shell:   openShell("https://github.com/lvndry/jazz/blob/main/docs/commands.md"),
			Tooling: startsNone("https://github.com/lvndry/jazz/blob/main/packages/cli/src/ui/text/syntax-spans.ts"),
			Project: ProjectConfig{
				Paths:    []string{".jazz", configAgents},
				Citation: "https://github.com/lvndry/jazz/blob/main/docs/commands.md",
			},
			Citation: "https://github.com/lvndry/jazz/blob/main/docs/commands.md",
			Binary:   "jazz",
			Args:     []string{argsRun},
			Install:  "curl -fsSL https://github.com/lvndry/jazz/releases/latest/download/install.sh | bash",
		},
	},
	// --model is confirmed in the Junie CLI reference (parameters.html, read 2026-11-17).
	// https://junie.jetbrains.com/docs/junie-headless.html — read 2026-11-17
	{
		Name: "junie",
		Logins: &Logins{
			Citation: "https://github.com/JetBrains/junie/releases",
			Files:    []string{".junie/secure_credentials.json"},
			Moved:    []LoginVar{{Name: "JUNIE_HOME", Root: ".junie"}},
		},
		Launch: &Launch{
			Shell:    openShell("https://junie.jetbrains.com/docs/junie-cli-parameters.html"),
			Tooling:  closedSource("https://junie.jetbrains.com/docs/junie-headless.html"),
			Project:  ProjectConfig{Paths: []string{".junie"}, Citation: "https://junie.jetbrains.com/docs/junie-cli-hooks.html"},
			Citation: "https://junie.jetbrains.com/docs/junie-headless.html",
			Binary:   "junie", ModelFlag: modelFlag,
			Install: "curl -fsSL https://junie.jetbrains.com/install.sh | bash",
		},
	},
	// brew info kilo: no formula; brew search --formula /^kilo$/ -> none; antirez/kilo is a text editor (clash).
	// `.option("cloud-fork", { … describe: "fetch session from cloud and continue locally (use with --session)"`
	// https://github.com/Kilo-Org/kilocode/blob/main/packages/opencode/src/cli/cmd/run.ts — read 2026-11-17
	{
		Name: "kilo",
		Logins: &Logins{
			Citation: "https://github.com/Kilo-Org/kilocode/blob/main/packages/core/src/credential.ts",
			Files:    []string{".local/share/kilo"},
			Moved: []LoginVar{
				{Name: envXDGData, Root: rootLocalShare},
				{Name: "KILO_DB", Root: ".local/share/kilo/kilo.db", Database: true},
			},
		},
		Launch: &Launch{
			Shell: kiloShell(),
			// The denial is an agent's in this process, so choosing another agent,
			// or another server, is verdict's.
			DiscoveryOwnedFlags: []string{flagAgentName, "--attach"},
			Tooling: Tooling{
				Citation: "https://github.com/Kilo-Org/kilocode/blob/main/packages/opencode/src/config/config.ts" +
					" ; https://github.com/Kilo-Org/kilocode/blob/main/packages/opencode/src/lsp/lsp.ts" +
					" ; https://github.com/Kilo-Org/kilocode/blob/main/packages/opencode/src/format/index.ts",
				Off:         offFormattersAndServers,
				ConfigVar:   "KILO_CONFIG_CONTENT",
				ConfigFalse: formattersAndServers,
			},
			// .kilocodemodes and .kilocodeignore, below https://github.com/Kilo-Org/kilocode/blob/main/packages:
			// opencode/src/kilocode/modes-migrator.ts, kilo-indexing/src/indexing/shared/load-ignore.ts
			Project: ProjectConfig{
				Paths: []string{
					configKilo, ".kilocode", configOCDir, "kilo.json", "kilo.jsonc", ".kilocodemodes", ".kilocodeignore",
					configOCJSON, configOCJSONC,
				},
				Citation: "https://github.com/Kilo-Org/kilocode/blob/main/packages/opencode/src/config/config.ts",
			},
			Citation: "https://github.com/Kilo-Org/kilocode/blob/main/packages/opencode/src/cli/cmd/run.ts",
			Binary:   "kilo", ModelFlag: modelFlag,
			Args:      []string{argsRun},
			ProbeArgs: []string{argsRun, argsHelp}, ProbeMatch: "--cloud-fork",
			// KILO_NO_DAEMON: `run` hands the review to a running daemon, which
			// read none of this launch's environment:
			// https://github.com/Kilo-Org/kilocode/blob/main/packages/opencode/src/kilocode/daemon/client.ts
			ReviewEnv:         []string{"KILO_DISABLE_PROJECT_CONFIG=1", "KILO_NO_DAEMON=1"},
			ReviewEnvCitation: "https://github.com/Kilo-Org/kilocode/blob/main/packages/core/src/flag/flag.ts",
			Install:           "npm install -g @kilocode/cli",
		},
	},
	// --agent 'kimchi' is the product slug.
	// https://docs.kimchi.dev/docs/coding-headless.md — read 2026-11-17
	{
		Name: "kimchi",
		Logins: &Logins{
			Citation: "https://github.com/getkimchi/kimchi/releases",
			Files:    []string{".config/kimchi/config.json", ".config/kimchi/harness/auth.json"},
			Moved:    []LoginVar{{Name: "KIMCHI_CODING_AGENT_DIR", Root: ".config/kimchi/harness"}},
		},
		Launch: &Launch{
			Shell: openShell(docKimchiHeadless),
			// Denies the bash tool only; the row stays unrestricted.
			DiscoveryArgs:       []string{"--deny-tool", "bash"},
			DiscoveryCitation:   docKimchiHeadless,
			DiscoveryOwnedFlags: []string{"--deny-tool"},
			Tooling: startsUnstoppably("https://github.com/getkimchi/kimchi/blob/main/src/extensions/lsp.ts",
				"the language servers it detects in the tree, when it edits a file"),
			Project:  ProjectConfig{Paths: []string{".kimchi"}, Citation: docKimchiHeadless},
			Citation: docKimchiHeadless,
			Binary:   "kimchi", ModelFlag: modelFlag, PromptFlag: "-p",
			Install: "curl -fsSL https://github.com/getkimchi/kimchi/releases/latest/download/install.sh | bash",
		},
	},
	// --agent 'kimi' is the CLI name for Kimi Code.
	// https://github.com/MoonshotAI/kimi-code/blob/main/docs/en/reference/kimi-command.md — read 2026-11-17
	{
		Name: "kimi",
		Logins: &Logins{
			Citation: "https://github.com/MoonshotAI/kimi-code/blob/main/packages/oauth/src/toolkit.ts",
			Files: []string{
				".kimi-code/credentials", ".kimi-code/config.toml", ".kimi/credentials", ".kimi/config.toml",
			},
			Moved: []LoginVar{{Name: "KIMI_CODE_HOME", Root: ".kimi-code"}, {Name: "KIMI_SHARE_DIR", Root: ".kimi"}},
		},
		Launch: &Launch{
			Shell:   openShell("https://github.com/MoonshotAI/kimi-code/blob/main/docs/en/configuration/config-files.md"),
			Tooling: startsNone("https://github.com/MoonshotAI/kimi-code/tree/main/packages"),
			Project: ProjectConfig{
				Paths:    []string{".kimi-code", ".kimi", configAgents},
				Citation: "https://github.com/MoonshotAI/kimi-code/blob/main/docs/en/configuration/config-files.md",
			},
			Citation: "https://github.com/MoonshotAI/kimi-code/blob/main/docs/en/reference/kimi-command.md",
			Binary:   "kimi", ModelFlag: modelFlag, PromptFlag: "-p",
			Install: "curl -fsSL https://code.kimi.com/kimi-code/install.sh | bash",
		},
	},
	// https://kiro.dev/docs/cli/headless.md — read 2026-11-17
	{
		Name: "kiro",
		Logins: &Logins{
			Citation: "https://cli.kiro.dev/install",
			Files:    []string{".local/share/kiro-cli", "Library/Application Support/kiro-cli"},
			Moved:    []LoginVar{{Name: envXDGData, Root: rootLocalShare}},
		},
		Launch: &Launch{
			Shell:   openShell("https://kiro.dev/docs/cli/headless.md"),
			Tooling: startsNone("https://kiro.dev/docs/tools/code-intelligence.md"),
			// .kiroignore: https://kiro.dev/docs/kiroignore.md
			// .amazonq, the project configuration of its predecessor:
			// https://kiro.dev/docs/cli/v3/upgrade-agent.md
			Project: ProjectConfig{
				Paths:    []string{".kiro", ".kiroignore", ".amazonq"},
				Citation: "https://kiro.dev/docs/hooks.md",
			},
			Citation: "https://kiro.dev/docs/cli/headless.md",
			Binary:   "kiro-cli", ModelFlag: modelFlag,
			Args:    []string{"chat", "--no-interactive"},
			Install: "curl -fsSL https://cli.kiro.dev/install | bash",
		},
	},
	// --agent 'kode' is the product slug.
	// https://github.com/shareAI-lab/Kode-CLI/blob/main/apps/cli/src/entrypoints/cli/cliParser/program.tsx — read 2026-11-17
	{
		Name: "kode",
		Logins: &Logins{
			Citation: "https://github.com/shareAI-lab/Kode-CLI/blob/main/packages/config/src/paths.ts",
			Files:    []string{fileKode},
			Moved: []LoginVar{
				{Name: "KODE_CONFIG_DIR", Root: fileKode, To: "config.json"},
				{Name: "ANYKODE_CONFIG_DIR", Root: fileKode, To: "config.json"},
			},
		},
		Launch: &Launch{
			Shell: noShell("https://github.com/shareAI-lab/Kode-CLI/blob/main/apps/cli/src/entrypoints/cli/print/runPrintMode.ts"),
			// An allowlist, which holds when permissions are skipped.
			DiscoveryArgs:       []string{"--tools=Read,Glob,Grep,Edit,Write"},
			DiscoveryCitation:   "https://github.com/shareAI-lab/Kode-CLI/blob/main/apps/cli/src/entrypoints/cli/print/runPrintMode.ts",
			DiscoveryOwnedFlags: []string{flagTools},
			Tooling: startsNone(
				"https://github.com/shareAI-lab/Kode-CLI/blob/main/packages/tools/src/tools/system/LspTool/call.ts"),
			// .mcprc:
			// https://github.com/shareAI-lab/Kode-CLI/blob/main/packages/core/src/mcp/client/config.ts
			Project: ProjectConfig{
				Paths:    []string{".kode", ".mcprc", configClaude, configMCP},
				Citation: "https://github.com/shareAI-lab/Kode-CLI/blob/main/README.md",
			},
			Citation: "https://github.com/shareAI-lab/Kode-CLI/blob/main/apps/cli/src/entrypoints/cli/cliParser/program.tsx",
			Binary:   "kode", ModelFlag: modelFlag,
			Args:    []string{"-p"},
			Install: "npm install -g @shareai-lab/kode",
		},
	},
	// --agent 'mcode' is the CLI name for MiniMax Code.
	// https://github.com/MiniMax-AI/minimax-code/blob/main/packages/tui/src/cli/contract.ts — read 2026-11-17
	{
		Name: "mcode",
		Logins: &Logins{
			Citation: "https://github.com/MiniMax-AI/minimax-code/blob/main/packages/oauth-core/src/namespace.ts",
			Files:    []string{".minimax/auth", ".minimax/credentials", ".mavis/auth", ".mavis/credentials"},
			Moved: []LoginVar{
				{Name: "MINIMAX_DATA_DIR", Root: ".minimax"},
				{Name: "MAVIS_DATA_DIR", Root: ".minimax"},
			},
		},
		Launch: &Launch{
			Shell:   openShell("https://github.com/MiniMax-AI/minimax-code/blob/main/packages/tui/src/cli/contract.ts"),
			Tooling: startsNone("https://github.com/MiniMax-AI/minimax-code/tree/main/packages"),
			// .mcode:
			// https://github.com/MiniMax-AI/minimax-code/blob/main/third_party/sandbox-runtime/src/sandbox/sandbox-utils.ts
			Project: ProjectConfig{
				Paths:    []string{configMinimax, ".mcode"},
				Citation: "https://github.com/MiniMax-AI/minimax-code/blob/main/README.md",
			},
			Citation: "https://github.com/MiniMax-AI/minimax-code/blob/main/packages/tui/src/cli/contract.ts",
			Binary:   "mcode", ModelFlag: modelFlag,
			Args:    []string{argsExec},
			Install: "curl -fsSL https://filecdn.minimax.chat/public/install.sh | bash",
		},
	},
	// https://github.com/neovateai/neovate-code/blob/master/src/index.ts — read 2026-11-17
	{
		Name: "neovate",
		Logins: &Logins{
			Citation: "https://github.com/neovateai/neovate-code/blob/master/src/config.ts",
			Files:    []string{".neovate/config.json"},
		},
		Launch: &Launch{
			Shell: noShell("https://github.com/neovateai/neovate-code/blob/master/src/tool.ts"),
			// Turns off its shell tools, in yolo mode too.
			DiscoveryArgs:       []string{`--tools={"bash":false,"bash_output":false,"kill_bash":false}`},
			DiscoveryCitation:   "https://github.com/neovateai/neovate-code/blob/master/src/tool.ts",
			DiscoveryOwnedFlags: []string{flagTools},
			Tooling:             startsNone("https://github.com/neovateai/neovate-code/tree/master/src"),
			Project: ProjectConfig{
				Paths: []string{".neovate"}, Citation: "https://github.com/neovateai/neovate-code/blob/master/src/paths.ts",
			},
			Citation: "https://github.com/neovateai/neovate-code/blob/master/src/index.ts",
			Binary:   "neovate", ModelFlag: modelFlag,
			Args:    []string{"-q"},
			Install: "npm install -g @neovate/code",
		},
	},
	// --agent 'openclaw' is the product slug.
	// https://github.com/openclaw/openclaw/blob/main/docs/cli/agent.md — read 2026-11-17
	{
		Name: "openclaw",
		Logins: &Logins{
			Citation: "https://github.com/openclaw/openclaw/blob/main/src/config/paths.ts",
			Files: []string{
				".openclaw/openclaw.json", ".openclaw/.env", ".openclaw/credentials", ".openclaw/agents",
				".openclaw/state", ".openclaw/identity", ".openclaw/devices",
			},
			Moved: []LoginVar{
				{Name: "OPENCLAW_HOME"},
				{Name: "OPENCLAW_STATE_DIR", Root: ".openclaw"},
				{Name: "OPENCLAW_OAUTH_DIR", Root: ".openclaw/credentials"},
				{Name: "OPENCLAW_CONFIG_PATH", Root: ".openclaw/openclaw.json"},
				{Name: "OPENCLAW_AGENT_DIR", Root: ".openclaw/agents"},
			},
		},
		Launch: &Launch{
			Shell: openShell("https://github.com/openclaw/openclaw/blob/main/docs/cli/agent.md"),
			// Denies exec only; the row stays unrestricted.
			DiscoveryArgs:       []string{"--config-override", `{"tools":{"deny":["exec"]}}`},
			DiscoveryCitation:   "https://github.com/openclaw/openclaw/blob/main/docs/cli/agent.md",
			DiscoveryOwnedFlags: []string{"--config-override"},
			Tooling: startsUnstoppably(
				"https://github.com/openclaw/openclaw/blob/main/src/agents/embedded-agent-runner/run/attempt-bundle-tools.ts",
				"the language servers its installed plugin bundles declare"),
			Project: ProjectConfig{
				Paths:    []string{".openclaw", configAgents},
				Citation: "https://github.com/openclaw/openclaw/blob/main/docs/tools/skills.md",
			},
			// Its exec workspace is the directory it starts in, whose bare skills/
			// it reads: only the file that makes one goes.
			ReviewOmits: ProjectConfig{
				Paths:    []string{fileSkill},
				Citation: "https://github.com/openclaw/openclaw/blob/main/docs/tools/skills.md",
			},
			Citation: "https://github.com/openclaw/openclaw/blob/main/docs/cli/agent.md",
			Binary:   "openclaw", ModelFlag: modelFlag,
			Args:    []string{"agent", argsExec},
			Install: "curl -fsSL https://openclaw.ai/install.sh | bash",
		},
	},
	// https://opencode.ai/docs/cli/ — read 2026-11-17
	{
		Name: "opencode",
		Logins: &Logins{
			Citation: docOpenCodeStorage,
			Files: []string{
				".local/share/opencode/auth.json", ".local/share/opencode/mcp-auth.json", ".local/share/opencode",
			},
			Moved: []LoginVar{{Name: envXDGData, Root: rootLocalShare}},
		},
		Launch: &Launch{
			Shell: noShellAgent("https://github.com/anomalyco/opencode/blob/v2.4.5/packages/core/src/config.ts",
				"OPENCODE_CONFIG_CONTENT", `{"bash":"deny","task":"deny"}`),
			// The denial is an agent's in this process, so choosing another agent,
			// or another server, is verdict's.
			DiscoveryOwnedFlags: []string{flagAgentName, flagServer},
			Tooling: Tooling{
				Citation: "https://github.com/anomalyco/opencode/blob/v2.4.5/packages/core/src/config.ts" +
					" ; https://github.com/anomalyco/opencode/blob/v2.4.5/packages/core/src/config/plugin/formatter.ts" +
					" ; https://github.com/anomalyco/opencode/blob/v2.4.5/packages/schema/src/config/lsp.ts" +
					" ; https://github.com/anomalyco/opencode/blob/v1.19.6/packages/opencode/src/lsp/lsp.ts",
				Off:         offFormattersAndServers,
				ConfigVar:   "OPENCODE_CONFIG_CONTENT",
				ConfigFalse: formattersAndServers,
			},
			// Its project walk goes from the start directory to the filesystem root.
			Project: ProjectConfig{
				Paths:    []string{configOCDir, configOCJSON, configOCJSONC, configClaude, configAgents},
				Citation: "https://github.com/anomalyco/opencode/blob/v2.4.5/packages/core/src/config/discovery.ts",
			},
			Citation: docOpenCodeCLI,
			Binary:   nameOpenCode, ModelFlag: modelFlag,
			// Any of many providers: its own gateway and model catalog, and
			// Anthropic and OpenAI. Another provider is the operator's
			// sandbox.egress_hosts to name.
			EgressHosts: []string{
				"opencode.ai:443", "models.opencode.ai:443",
				hostAnthropic, hostClaudeSignIn, hostOpenAI, hostChatGPT, hostOpenAISignIn,
			},
			EgressCitation: egressVerifiedLive,
			Args:           []string{argsRun},
			ResumeArgs:     []string{"-c", "-s", "--fork"},
			// No project walk at all. The first spelling outranks the second,
			// so both are set over whatever the operator's environment holds.
			ReviewEnv: []string{"OPENCODE_CONFIG_PROJECT_DISABLE=1", "OPENCODE_DISABLE_PROJECT_CONFIG=1"},
			ReviewEnvCitation: "https://github.com/anomalyco/opencode/blob/v2.4.5/" +
				"packages/cli/src/server-process.ts",
			// `run` resolves a server before it sends the prompt: the shared
			// background service, or a private child it starts as
			// `serve --stdio --port 0`, whose URL it learns from the child's
			// readiness line. The port is kernel-assigned and nothing sets it
			// (no flag, variable or setting), so no profile rule can name it
			// and the client's first request is a loopback connection. A review
			// launch under macOS's profile therefore starts the server itself,
			// bound to a port verdict chose, and `run --server` attaches to it:
			// the profile allows that port alone. An explicit port that is
			// taken on 127.0.0.1 fails the server (it never moves to another),
			// and it prints its readiness line only once it listens. Measured
			// on 2.5.1 in an offline sandbox under the loopback denial: `run
			// --standalone` fails `Transport: EPERM`, while `serve --stdio
			// --hostname 127.0.0.1 --port N` and `run --server
			// http://127.0.0.1:N` reach each other when the profile allows
			// `localhost:N`; the server answers 401 without its credential and
			// 200 with it, from its first request after the readiness line; it
			// keeps running after its stdin writer closes (`--stdio` reads EOF
			// only at startup), so a launch ends it with SIGTERM, which takes
			// about 70 ms.
			Server: &ServerAttach{
				Serve:      []string{"serve", "--stdio", "--hostname", "127.0.0.1", "--port"},
				Ready:      `{"url":"http://127.0.0.1:%d"}`,
				URL:        "http://127.0.0.1:%d",
				Flag:       flagServer,
				Password:   "OPENCODE_PASSWORD",
				OwnedFlags: []string{flagServer, "--standalone"},
				Citation: "https://github.com/anomalyco/opencode/blob/v2.4.5/packages/cli/src/services/standalone.ts" +
					" ; https://github.com/anomalyco/opencode/blob/v2.4.5/packages/cli/src/services/server-connection.ts" +
					" ; https://github.com/anomalyco/opencode/blob/v2.4.5/packages/cli/src/server-process.ts" +
					" ; https://github.com/anomalyco/opencode/blob/v2.4.5/packages/server/src/process.ts",
			},
			ResumeCitation: docOpenCodeCLI,
			Usage: &Usage{
				Format: UsageOpenCodeJSONL, Citation: docOpenCodeRun,
				Args: []string{"--format", "json"},
			},
			Install: "npm install -g @opencode/cli",
			// The XDG data directory holds auth, sessions (opencode.db),
			// logs, snapshots and tool output; the config directory holds
			// opencode.json, plugins, agents, commands and skills, and the
			// cache directory the provider and plugin packages it installs.
			// ~/.local/state/opencode (model, kv, locks, prompt history) was
			// verified empirically against the agent's CLI.
			// Its data directory also holds what a later session trusts — the
			// shadow git repositories of snapshot and repos (a planted
			// core.fsmonitor runs on the next session), managed tools, LSP
			// binaries and packages — so a review launch gets a throwaway data
			// and state home in its wrapper, seeded with copies of its logins,
			// and the real ones stay read-only. It makes the cache's bin at
			// startup. Its current releases keep the logins in the database's
			// credential table instead (OPENCODE_DB relocates the database),
			// and a fresh database imports auth.json when it starts, so the
			// seeded auth.json carries the table's provider logins. Verified
			// empirically against the agent's CLI.
			StateReadOnly: []string{
				".config/opencode", ".cache/opencode", ".local/share/opencode", ".local/state/opencode",
			},
			StateDirs: []string{".cache/opencode/bin"},
			StateEphemeral: []EphemeralVar{
				{
					Name: envXDGData, Root: rootLocalShare, Seed: []string{"opencode/auth.json", "opencode/mcp-auth.json"},
					LoginDB: &LoginDB{Path: "opencode/opencode.db", Env: "OPENCODE_DB", Into: "opencode/auth.json"},
				},
				{Name: "XDG_STATE_HOME", Root: ".local/state"},
			},
			StateEnv: []StateVar{
				{Name: envXDGData, Root: rootLocalShare},
				{Name: "XDG_STATE_HOME", Root: ".local/state"},
				{Name: "XDG_CACHE_HOME", Root: ".cache"},
				{Name: envXDGConfig, Root: rootConfig},
			},
			StateCitation: docOpenCodeStorage,
			SandboxSignIn: SignInVerified,
		},
		Skills: &Skills{
			Base:     nameConfig,
			Env:      "",
			Parts:    []string{"opencode", valueSkills},
			Order:    4,
			Citation: "https://opencode.ai/docs/skills/",
		},
		MCP: &MCP{
			Scope:     valueCwd,
			Path:      "opencode.json",
			Format:    valueJSON,
			PrintOnly: true,
			Citation:  "https://opencode.ai/docs/mcp-servers/",
		},
	},
	// --agent 'pa' is the CLI name for Posit Assistant.
	// https://assistant.posit.co/docs/reference/tui/ — read 2026-11-17
	{
		Name: "pa",
		Logins: &Logins{
			Citation: "https://assistant.posit.co/builds/install-tui.sh",
			Files:    []string{".posit/assistant", ".posit/ai", ".positai"},
		},
		Launch: &Launch{
			Shell:    openShell("https://assistant.posit.co/docs/reference/tui/"),
			Tooling:  closedSource("https://assistant.posit.co/docs/reference/tui/"),
			Project:  ProjectConfig{Paths: []string{".positai", ".posit"}, Citation: "https://assistant.posit.co/docs/reference/tui/"},
			Citation: "https://assistant.posit.co/docs/reference/tui/",
			Binary:   "pa", ModelFlag: modelFlag,
			Install: "curl -fsSL https://assistant.posit.co/builds/install-tui.sh | bash",
		},
	},
	// https://github.com/badlogic/pi-mono/blob/main/packages/coding-agent/docs/quickstart.md — read 2026-11-17
	{
		Name: "pi",
		Logins: &Logins{
			Citation: docPiConfig,
			Files:    []string{".pi/agent/auth.json"},
			Moved:    []LoginVar{{Name: envPiAgentDir, Root: rootPiAgent}},
		},
		Launch: &Launch{
			Shell:    noShell(docPiCLI),
			Tooling:  startsNone("https://github.com/badlogic/pi-mono/tree/main/packages/coding-agent/src"),
			Project:  ProjectConfig{Paths: []string{".pi", configAgents}, Citation: docPiCLI},
			Citation: docPiQuickstart,
			Binary:   "pi", ModelFlag: modelFlag,
			// Any of many providers: Anthropic and OpenAI. Another provider is
			// the operator's sandbox.egress_hosts to name.
			EgressHosts:    []string{hostAnthropic, hostClaudeSignIn, hostOpenAI, hostChatGPT, hostOpenAISignIn},
			EgressCitation: egressVerifiedLive,
			Args:           []string{"-p"},
			ResumeArgs:     []string{"-c", "--fork"},
			ResumeCitation: docPiQuickstart,
			// A denylist, so read/edit/write stay and only the two shell tools
			// go: `bash` on Unix, `powershell` on Windows.
			DiscoveryArgs:     []string{flagExcludeTools, "bash,powershell"},
			DiscoveryCitation: docPiCLI,
			// --no-approve ignores the reviewed tree's project-local files
			// (extensions, settings, MCP servers) without asking, and so
			// without the trust lock it would otherwise take in its agent
			// directory.
			// --no-session saves no session: verdict resumes none, and a later
			// `pi -c` in a directory would load one as its context.
			ReviewArgs:         []string{"--no-approve", "--no-session"},
			ReviewArgsCitation: docPiCLI,
			ReviewOwnedFlags: []string{
				"--approve", "-a", "--no-approve", "-na", "--mcp-project-servers", "--no-session", "--session-dir",
			},
			DiscoveryOwnedFlags: []string{flagExcludeTools, "-xt"},
			DiscoveryOverrideFlags: []string{
				flagTools, "-t", "--no-builtin-tools", "-nbt", "--no-tools", "-nt",
			},
			Usage:   &Usage{Format: UsagePiJSON, Citation: docPiJSON, Args: []string{"--mode", valueJSON}},
			Install: "curl -fsSL https://pi.dev/install.sh | sh",
			// The agent directory (~/.pi/agent) holds auth.json and sessions
			// beside settings.json, models.json, extensions, skills, prompts,
			// themes, AGENTS.md and the managed install (bin, install, npm)
			// — per its docs, verified empirically against the agent's CLI.
			// auth.json is executable config (a `!command` value runs), so no
			// review writes it: every review launch gets a throwaway agent
			// directory in its wrapper seeded with its login, its models, and
			// the model and network keys of its settings — never extensions,
			// packages, skills, prompts, themes, or a command or path setting,
			// third-party code a review does not need.
			StateReadOnly: []string{".pi"},
			StateEphemeral: []EphemeralVar{{
				Name: envPiAgentDir, Root: rootPiAgent, Seed: []string{"auth.json", "models.json", filePiSettings},
				SeedKeys: map[string][]string{filePiSettings: {
					"defaultProvider", "defaultModel", "defaultThinkingLevel", "modelThinkingLevels", "enabledModels",
					"thinkingBudgets", "transport", "retry", "httpProxy", "httpIdleTimeoutMs",
					"websocketConnectTimeoutMs", "websockets", "cacheWarming", "compaction",
				}},
			}},
			// Applied only where HTTPS_PROXY is unset, per its docs and its
			// CLI's source; Linux reviews set it to verdict's relay.
			ProxySetting:  &SeedKey{File: filePiSettings, Key: "httpProxy"},
			StateEnv:      []StateVar{{Name: envPiAgentDir, Root: rootPiAgent}},
			StateCitation: docPiConfig,
			SandboxSignIn: SignInVerified,
		},
	},
	// --agent 'qoder' is the product slug.
	// https://docs.qoder.com/cli/run-in-scripts.md — read 2026-11-17
	{
		Name: "qoder",
		Logins: &Logins{
			Citation: "https://www.npmjs.com/package/@qoder-ai/qodercli",
			Files: []string{
				".qoder/.auth", ".qoder/oauth_creds.json", ".qoder/mcp-oauth-tokens.json",
				".qoder/subscription_credentials.json",
			},
			Moved: []LoginVar{{Name: "QODER_CONFIG_DIR", Root: ".qoder"}, {Name: "QODER_CLI_HOME"}},
		},
		Launch: &Launch{
			Shell:    openShell("https://docs.qoder.com/cli/reference.md"),
			Tooling:  closedSource("https://docs.qoder.com/llms.txt"),
			Project:  ProjectConfig{Paths: []string{configQoder, configMCP}, Citation: "https://docs.qoder.com/cli/hooks.md"},
			Citation: "https://docs.qoder.com/cli/run-in-scripts.md",
			Binary:   "qoder", ModelFlag: modelFlag,
			Args:    []string{"-p"},
			Install: "curl -fsSL https://qoder.com/install | bash",
		},
	},
	// --agent 'qodercn' is the CLI name for Qoder CN.
	// https://docs.qoder.cn/cli/run-in-scripts.md — read 2026-11-17
	{
		Name: "qodercn",
		Logins: &Logins{
			Citation: "https://www.npmjs.com/package/@qodercn-ai/qoderclicn",
			Files: []string{
				".qoder-cn/.auth", ".qoder-cn/oauth_creds.json", ".qoder-cn/mcp-oauth-tokens.json",
				".qoder-cn/subscription_credentials.json",
			},
			Moved: []LoginVar{{Name: "QODERCN_CONFIG_DIR", Root: ".qoder-cn"}, {Name: "QODERCN_CLI_HOME"}},
		},
		Launch: &Launch{
			Shell:    openShell("https://docs.qoder.com/cli/reference.md"),
			Tooling:  closedSource("https://www.npmjs.com/package/@qodercn-ai/qoderclicn"),
			Project:  ProjectConfig{Paths: []string{configQoder}, Citation: "https://docs.qoder.com/cli/hooks.md"},
			Citation: "https://docs.qoder.cn/cli/run-in-scripts.md",
			Binary:   "qodercn", ModelFlag: modelFlag,
			Args:    []string{"-p"},
			Install: "curl -fsSL https://static.qoder.com.cn/qoder-cli-cn/install.sh | bash",
		},
	},
	// https://github.com/QwenLM/qwen-code/blob/main/packages/cli/src/config/top-level-options.ts — read 2026-11-17
	{
		Name: "qwen",
		Logins: &Logins{
			Citation: "https://github.com/QwenLM/qwen-code/blob/main/packages/core/src/config/storage.ts",
			Files: []string{
				".qwen/oauth_creds.json", ".qwen/mcp-oauth-tokens.json", ".qwen/mcp-oauth-tokens-v2.json",
				".qwen/subscription_credentials.json", ".qwen/.env", ".env",
			},
			Moved: []LoginVar{{Name: "QWEN_HOME", Root: ".qwen"}},
		},
		Launch: &Launch{
			Shell: noShell("https://github.com/QwenLM/qwen-code/blob/main/packages/cli/src/config/config.ts"),
			// An exclusion beats the operator's allow rules and --yolo. The option
			// takes a list, so another option has to follow it, or it reads the prompt.
			DiscoveryArgs:       []string{"--exclude-tools=run_shell_command,monitor", "--input-format=text"},
			DiscoveryCitation:   "https://github.com/QwenLM/qwen-code/blob/main/packages/cli/src/config/config.ts",
			DiscoveryOwnedFlags: []string{flagExcludeTools},
			Tooling: Tooling{
				Citation: "https://github.com/QwenLM/qwen-code/blob/main/packages/cli/src/config/lsp-opt-in.ts",
				Off:      "language servers",
				Env:      []string{"QWEN_CODE_DISABLE_LSP=1"},
			},
			// The ignore files and .lsp.json, below https://github.com/QwenLM/qwen-code/blob/main/packages/core/src:
			// utils/qwenIgnoreParser.ts, lsp/LspConfigLoader.ts
			Project: ProjectConfig{
				Paths:    []string{configQwen, ".qwenignore", ".agentignore", ".aiignore", ".lsp.json", configEnv, configAgents},
				Citation: "https://github.com/QwenLM/qwen-code/blob/main/docs/users/configuration/settings.md",
			},
			Citation: "https://github.com/QwenLM/qwen-code/blob/main/packages/cli/src/config/top-level-options.ts",
			Binary:   "qwen", ModelFlag: modelFlag,
			Install: "npm install -g @qwen-code/qwen-code@latest",
		},
		Skills: &Skills{
			Base:     valueHome,
			Env:      "",
			Parts:    []string{".qwen", valueSkills},
			Order:    8,
			Citation: "https://qwenlm.github.io/qwen-code-docs/en/users/features/skills/",
		},
		MCP: &MCP{
			Scope:     valueHome,
			Path:      ".qwen/settings.json",
			Format:    valueJSON,
			PrintOnly: false,
			Citation:  "https://qwenlm.github.io/qwen-code-docs/en/users/features/mcp/",
		},
	},
	// --agent 'rovodev' is the product slug; the binary is acli.
	// https://support.atlassian.com/rovo/docs/rovo-dev-cli-commands/ — read 2026-11-17
	{
		Name:   "rovodev",
		Logins: &Logins{Unverified: "Atlassian publishes no source for it, and its docs name no credential file"},
		Launch: &Launch{
			Shell:   openShell("https://support.atlassian.com/rovo/docs/rovo-dev-cli-commands/"),
			Tooling: closedSource("https://support.atlassian.com/rovo/docs/rovo-dev-cli-commands/"),
			Project: ProjectConfig{
				Paths:    []string{".rovodev"},
				Citation: "https://support.atlassian.com/rovo/docs/connect-to-an-mcp-server-in-rovo-dev-cli/",
			},
			Citation: "https://support.atlassian.com/rovo/docs/rovo-dev-cli-commands/",
			Binary:   "acli",
			Args:     []string{"rovodev", argsRun},
			Install:  "install Atlassian CLI (acli)",
		},
	},
	// --agent 'vibe' is the CLI name for Mistral Vibe.
	// https://github.com/mistralai/mistral-vibe/blob/main/docs/programmatic-mode.md — read 2026-11-17
	{
		Name: "vibe",
		Logins: &Logins{
			Citation: "https://github.com/mistralai/mistral-vibe/blob/main/vibe/core/paths/_vibe_home.py",
			Files:    []string{".vibe/.env", ".vibe/oidc_tokens.json", ".vibe/mcp_oauth_tokens.json"},
			Moved:    []LoginVar{{Name: "VIBE_HOME", Root: ".vibe"}},
		},
		Launch: &Launch{
			Shell: noShell("https://github.com/mistralai/mistral-vibe/blob/main/docs/programmatic-mode.md"),
			// In programmatic mode this allowlist disables every other tool.
			DiscoveryArgs: []string{
				"--enabled-tools=read_file", "--enabled-tools=grep", "--enabled-tools=write_file", "--enabled-tools=edit",
			},
			DiscoveryCitation:   "https://github.com/mistralai/mistral-vibe/blob/main/docs/programmatic-mode.md",
			DiscoveryOwnedFlags: []string{"--enabled-tools"},
			Tooling:             startsNone("https://github.com/mistralai/mistral-vibe/tree/main/vibe/core/tools"),
			// .vibeignore: https://github.com/mistralai/mistral-vibe/blob/main/vibe/core/tools/builtins/grep.py
			Project: ProjectConfig{
				Paths:    []string{".vibe", ".vibeignore", configAgents},
				Citation: "https://github.com/mistralai/mistral-vibe/blob/main/vibe/core/paths/_local_config_files.py",
			},
			Citation: "https://github.com/mistralai/mistral-vibe/blob/main/docs/programmatic-mode.md",
			Binary:   "vibe", ModelFlag: modelFlag, PromptFlag: "--prompt",
			Install: "curl -LsSf https://mistral.ai/vibe/install.sh | bash",
		},
	},
	// --agent 'zcode' is the product slug.
	// https://github.com/zai-org/ZCode/blob/main/apps/zcode-cli/docs/usage/02-cli-reference.md — read 2026-11-17
	{
		Name: "zcode",
		Logins: &Logins{
			Citation: "https://github.com/zai-org/ZCode/blob/main/apps/zcode-cli/packages/adapters/src/auth/shared-credentials.ts",
			Files:    []string{".zcode/v2/credentials.json"},
			Moved: []LoginVar{
				{Name: "ZCODE_DATA_BASE_DIR"},
				{Name: "ZCODE_CREDENTIALS_FILE", Root: ".zcode/v2/credentials.json"},
			},
		},
		Launch: &Launch{
			Shell: openShell(docZCodeCLI),
			// Removes Bash only; the row stays unrestricted.
			DiscoveryArgs:       []string{flagDisallowedTools, toolBash},
			DiscoveryCitation:   docZCodeCLI,
			DiscoveryOwnedFlags: []string{flagDisallowedTools, "--disallowedTools"},
			Tooling: startsNone(
				"https://github.com/zai-org/ZCode/blob/main/apps/zcode-cli/packages/adapters/src/plugins/index.ts"),
			// .zcodeignore:
			// https://github.com/zai-org/ZCode/blob/main/packages/services/src/file/workspaceFileMentionFilter.ts
			Project: ProjectConfig{
				Paths:    []string{".zcode", ".zcodeignore"},
				Citation: docZCodeCLI,
			},
			Citation: docZCodeCLI,
			Binary:   "zcode", PromptFlag: "-p",
			Install: "build @zcode/cli from https://github.com/zai-org/ZCode",
		},
	},
	{
		Name:   "agents",
		Logins: &Logins{None: "a shared skills directory, not an agent that signs in"},
		Skills: &Skills{
			Base:     valueHome,
			Env:      "",
			Parts:    []string{".agents", valueSkills},
			Order:    0,
			Citation: "https://agentskills.io/client-implementation",
		},
	},
	{
		Name:   "windsurf",
		Logins: &Logins{Unverified: "an editor verdict never launches; its docs name no credential file"},
		Skills: &Skills{
			Base:     valueHome,
			Env:      "",
			Parts:    []string{".codeium", "windsurf", valueSkills},
			Order:    9,
			Citation: "https://docs.windsurf.com/windsurf/cascade/skills",
		},
		MCP: &MCP{
			Scope:     valueHome,
			Path:      ".codeium/windsurf/mcp_config.json",
			Format:    valueJSON,
			PrintOnly: false,
			Citation:  "https://docs.windsurf.com/windsurf/cascade/mcp",
		},
	},
}

// dirCodex is codex's home directory below HOME, envCodexHome the variable
// that relocates it, and fileCodexConfig its configuration file there.
const (
	dirCodex        = ".codex"
	envCodexHome    = "CODEX_HOME"
	fileCodexConfig = "config.toml"
)

// codexModelKeys are codex's model, provider, and connection settings: the
// keys its review's copy of config.toml keeps, and the only ones an
// operator's override may set without deciding its permissions. An MCP
// server, a notify or hook command, a profile, a feature, project trust, or a
// sandbox setting would start or widen something outside every sandbox (codex
// merges `-c` overrides, so none can clear a seeded one), so none belongs
// here. The connection and provider keys are safe to forward because they
// start nothing and leave codex's sandbox as it is, and verdict takes them
// only from the operator's `--` tail and own config.toml. Their values can
// still carry credentials (a URL, header, or query parameter) and choose
// where codex sends one, so a render refuses them and a launch record redacts
// them.
func codexModelKeys() []string {
	return []string{
		"model", "model_provider", "model_reasoning_effort", "model_reasoning_summary",
		"model_verbosity", "model_context_window", "model_max_output_tokens",
		"forced_login_method", "chatgpt_base_url",
		"model_providers.*.name", "model_providers.*.base_url", "model_providers.*.env_key",
		"model_providers.*.env_key_instructions", "model_providers.*.wire_api",
		"model_providers.*.query_params", "model_providers.*.http_headers",
		"model_providers.*.env_http_headers", "model_providers.*.request_max_retries",
		"model_providers.*.stream_max_retries", "model_providers.*.stream_idle_timeout_ms",
		"model_providers.*.requires_openai_auth",
	}
}

// cloneEphemeral copies the ephemeral variables and their seeds.
func cloneEphemeral(in []EphemeralVar) []EphemeralVar {
	out := slices.Clone(in)
	for i := range out {
		out[i].Seed = slices.Clone(out[i].Seed)
		keys := make(map[string][]string, len(out[i].SeedKeys))
		for seed, allowed := range out[i].SeedKeys {
			keys[seed] = slices.Clone(allowed)
		}
		out[i].SeedKeys = keys
		if out[i].LoginDB != nil {
			login := *out[i].LoginDB
			out[i].LoginDB = &login
		}
	}
	return out
}

// cloneProject copies the project state and its read-only list.
func cloneProject(in *ProjectState) *ProjectState {
	if in == nil {
		return nil
	}
	p := *in
	p.ReadOnly = slices.Clone(p.ReadOnly)
	return &p
}

// clone is the server contract with its own slices, nil for none.
func (s *ServerAttach) clone() *ServerAttach {
	if s == nil {
		return nil
	}
	v := *s
	v.Serve = slices.Clone(v.Serve)
	v.OwnedFlags = slices.Clone(v.OwnedFlags)
	return &v
}

// All returns independent data to prevent mutation of the catalog.
func All() []Agent {
	out := slices.Clone(catalog)
	for i := range out {
		a := &out[i]
		a.Aliases = slices.Clone(a.Aliases)
		a.Logins = cloneLogins(a.Logins)
		if a.Launch != nil {
			v := *a.Launch
			v.Name = a.Name
			v.Project.Paths = slices.Clone(v.Project.Paths)
			v.Tooling = v.Tooling.clone()
			v.ReviewOmits.Paths = slices.Clone(v.ReviewOmits.Paths)
			v.Args = slices.Clone(v.Args)
			v.ProbeArgs = slices.Clone(v.ProbeArgs)
			v.EgressHosts = slices.Clone(v.EgressHosts)
			v.EgressEnv = slices.Clone(v.EgressEnv)
			v.DiscoveryArgs = slices.Clone(v.DiscoveryArgs)
			v.DiscoveryOverrideFlags = slices.Clone(v.DiscoveryOverrideFlags)
			v.DiscoveryOwnedFlags = slices.Clone(v.DiscoveryOwnedFlags)
			v.ModelFlagAliases = slices.Clone(v.ModelFlagAliases)
			v.EditArgs = slices.Clone(v.EditArgs)
			v.PermissionFlags = slices.Clone(v.PermissionFlags)
			v.ModelConfigFlags = slices.Clone(v.ModelConfigFlags)
			v.ModelConfigKeys = slices.Clone(v.ModelConfigKeys)
			v.ReviewWriteArgs = slices.Clone(v.ReviewWriteArgs)
			v.SnapshotWriteArgs = slices.Clone(v.SnapshotWriteArgs)
			v.BoxedArgs = slices.Clone(v.BoxedArgs)
			v.StateWritable = slices.Clone(v.StateWritable)
			v.StateReadOnly = slices.Clone(v.StateReadOnly)
			v.StateDirs = slices.Clone(v.StateDirs)
			v.StateEphemeral = cloneEphemeral(v.StateEphemeral)
			v.ProjectState = cloneProject(v.ProjectState)
			v.TempEnv = slices.Clone(v.TempEnv)
			v.StateEnv = slices.Clone(v.StateEnv)
			v.ReviewArgs = slices.Clone(v.ReviewArgs)
			v.ReviewEnv = slices.Clone(v.ReviewEnv)
			v.ReviewOwnedFlags = slices.Clone(v.ReviewOwnedFlags)
			v.Server = v.Server.clone()
			a.Launch = &v
		}
		if a.Skills != nil {
			v := *a.Skills
			v.Parts = slices.Clone(v.Parts)
			a.Skills = &v
		}
		if a.MCP != nil {
			v := *a.MCP
			a.MCP = &v
		}
	}
	return out
}

// Lookup resolves a canonical name; verbs select their own capabilities.
func Lookup(name string) (Agent, bool) {
	for _, a := range All() {
		if a.Name == name {
			return a, true
		}
	}
	return Agent{}, false
}

// maxModelNameBytes bounds a price-table key: the name is matched exactly
// against what an agent CLI reports, and no CLI reports one this long.
const maxModelNameBytes = 128

// ModelNameShape says why a price-table key cannot name a model, "" when it
// can: the key is matched exactly against what an agent CLI reports, so a
// blank, edge-padded, control-bearing, or over-long key prices nothing and is
// refused instead of stored. Interior spaces are kept as written.
func ModelNameShape(model string) string {
	switch {
	case strings.TrimSpace(model) == "":
		return "is blank"
	case len(model) > maxModelNameBytes:
		return "is longer than 128 bytes"
	case strings.ContainsFunc(model, unicode.IsControl):
		return "contains a control character"
	case strings.TrimSpace(model) != model:
		return "has leading or trailing space"
	}
	return ""
}

// StatePathShape checks one home-relative state entry, its trailing `*`
// removed: a clean, relative, slash-form path strictly below HOME. It says
// what is wrong, "" for a sound entry. The catalog's rows and an operator's
// prefs entries share it.
func StatePathShape(rel string) string {
	switch {
	case rel == "" || rel == ".":
		return "names HOME itself"
	case strings.HasPrefix(rel, "/") || strings.Contains(rel, `\`) || (len(rel) > 1 && rel[1] == ':'):
		return "must be relative to HOME, in slash form"
	case path.Clean(rel) != rel || rel == ".." || strings.HasPrefix(rel, "../"):
		return "must be a clean path below HOME"
	}
	return ""
}
