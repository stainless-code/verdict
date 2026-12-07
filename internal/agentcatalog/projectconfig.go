package agentcatalog

import "slices"

// Nothing in a reviewed tree may change how the review agent runs (STA-583):
// no plugin, hook, MCP server, command, agent, tool, skill, or setting. A
// review launch's copy of the tree therefore holds none of the paths below,
// at any depth. Every launch drops the whole union, whatever its row: CLIs
// read one another's directories, and an agent defined in settings declares
// no paths of its own.
//
// Instruction files (AGENTS.md, CLAUDE.md, GEMINI.md and the like) are text
// the model reads and start nothing, so they stay in the copy.

// ProjectConfig is what one CLI loads from the directory it starts in and its
// parents: Paths are slash-form and relative to that directory, and Citation
// names the doc or source that states them.
type ProjectConfig struct {
	Citation string
	Paths    []string
}

// The names several rows read.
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
)

// sharedProjectConfig are conventions more than one CLI reads, and what acts
// before or beside any CLI in its working directory: the dotenv files Bun
// binaries and dotenv loaders read
// (https://bun.com/docs/runtime/environment-variables),
// Bun's preload config (https://bun.com/docs/runtime/bunfig), the package
// runners an agent's own MCP servers start through
// (https://docs.npmjs.com/cli/configuring-npm/npmrc,
// https://yarnpkg.com/configuration/yarnrc,
// https://docs.astral.sh/uv/concepts/configuration-files/), installed
// packages those runners prefer, and the version managers that decide which
// binary a shim runs (https://mise.jdx.dev/configuration.html,
// https://asdf-vm.com/manage/configuration.html). It is also all that covers
// a row that declares no project path because its docs name none.
var sharedProjectConfig = []string{
	configAgents, configAgent, configClaude, configMCP, configVSCode,
	configEnv, ".env.local", ".env.development", ".env.development.local",
	".env.production", ".env.production.local", ".env.test", ".env.test.local",
	"bunfig.toml", ".npmrc", ".yarnrc", ".yarnrc.yml", "uv.toml", "node_modules",
	".tool-versions", "mise.toml", ".mise.toml", "mise.local.toml", ".mise.local.toml", ".mise",
	".config/mise", ".config/mise.toml",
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
