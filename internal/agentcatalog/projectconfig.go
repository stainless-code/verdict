package agentcatalog

import "slices"

// ProjectConfig is what one CLI loads from the directory it starts in and its
// parents: Paths are slash-form and relative to that directory, a `*` in the
// last name standing for any run of characters, and Citation names the doc or
// source that states them.
type ProjectConfig struct {
	Citation string
	Paths    []string
}

const (
	configAgents  = ".agents"
	configAgent   = ".agent"
	configClaude  = ".claude"
	configCodex   = ".codex"
	configCursor  = ".cursor"
	configGemini  = ".gemini"
	configEnv     = ".env"
	configMCP     = ".mcp.json"
	configVSCode  = ".vscode/mcp.json"
	configKilo    = ".kilo"
	configQoder   = ".qoder"
	configOCDir   = ".opencode"
	configOCJSON  = "opencode.json"
	configOCJSONC = "opencode.jsonc"
	fileSkill     = "SKILL.md"
	configMinimax = ".minimax"
	configQwen    = ".qwen"
)

// sharedProjectConfig are conventions more than one CLI reads, and what acts
// before or beside any CLI in its working directory:
//
//   - the dotenv files Bun binaries and dotenv loaders read, whichever mode
//     names them (https://bun.com/docs/runtime/environment-variables), and
//     Bun's preload config (https://bun.com/docs/runtime/bunfig);
//   - the settings and installed packages of the package runners an agent's
//     own servers start through
//     (https://docs.npmjs.com/cli/configuring-npm/npmrc,
//     https://yarnpkg.com/configuration/yarnrc,
//     https://docs.astral.sh/uv/concepts/configuration-files/,
//     https://docs.astral.sh/uv/concepts/projects/layout/,
//     https://doc.rust-lang.org/cargo/reference/config.html);
//   - what decides which binary a shim runs
//     (https://mise.jdx.dev/configuration.html, whose environment-named files
//     load for whatever MISE_ENV or a .miserc.toml says,
//     https://asdf-vm.com/manage/configuration.html,
//     https://rust-lang.github.io/rustup/overrides.html,
//     https://github.com/pyenv/pyenv#choosing-the-python-version,
//     https://github.com/rbenv/rbenv#choosing-the-ruby-version,
//     https://github.com/nodenv/nodenv#choosing-the-node-version).
var sharedProjectConfig = []string{
	configAgents, configAgent, configClaude, configMCP, configVSCode,
	configEnv, ".env.*", "bunfig.toml",
	".npmrc", ".yarnrc", ".yarnrc.yml", "uv.toml", ".cargo/config", ".cargo/config.toml",
	"node_modules", ".venv", "venv/bin", "venv/Scripts",
	".tool-versions", ".node-version", ".python-version", ".ruby-version", "rust-toolchain", "rust-toolchain.toml",
	"mise/config.toml", "mise/config.*.toml", "mise/conf.d", ".mise", "mise.toml", ".mise.toml", "mise.*.toml", ".mise.*.toml",
	".config/mise", ".config/mise.toml", ".config/mise.*.toml",
	".miserc.toml", ".miserc.local.toml", ".config/miserc.toml", ".config/miserc.local.toml",
}

// ProjectConfigPaths is every path a review launch's copy of the tree leaves
// out: the shared conventions and every row's own, sorted, without repeats.
func ProjectConfigPaths() []string {
	all := slices.Clone(sharedProjectConfig)
	for i := range catalog {
		if row := catalog[i].Launch; row != nil {
			all = append(all, row.Project.Paths...)
		}
	}
	slices.Sort(all)
	return slices.Compact(all)
}
