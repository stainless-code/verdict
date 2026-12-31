package upgrade

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/shellquote"
)

// npmOwner is who put a copy below a node_modules folder there. Its commands
// are printed only for a folder whose manifest names verdict, or as a global
// one: npm run in a folder without a manifest removes everything beside it.
type npmOwner struct {
	upgrade string
	remove  string
	folder  string
	global  bool
	// inFolder is true where the commands are to be run in folder and do not
	// lead there themselves.
	inFolder bool
}

// at is a command for the reader of a message, after "run" or "remove it".
func (o *npmOwner) at(lead, command string) string {
	if o.inFolder {
		return "in the folder " + o.folder + ", " + lead + command
	}
	return lead + command
}

const windows = "windows"

// shellArg is path as one word of a printed command, where one can be written.
// On Windows cmd.exe and PowerShell both take double quotes, and each reads
// some signs in them.
func shellArg(goos, path string) (string, bool) {
	if goos != windows {
		return shellquote.Arg(path), true
	}
	if strings.ContainsAny(path, "\"%$`\u201c\u201d\u201e") || strings.HasSuffix(path, `\`) {
		return "", false
	}
	return `"` + path + `"`, true
}

const (
	manifestFile = "package.json"
	voltaImages  = "/tools/image/packages/"
	maxManifest  = 4 << 20
	cdCommand    = "cd "
)

// ownerOf reads the folder that holds the outermost node_modules. The packages
// further in are not asked: they have manifests of their own, and the one that
// brought verdict along would lose its other packages.
func ownerOf(goos, exe string) (npmOwner, bool) {
	outer, inside, ok := strings.Cut(filepath.ToSlash(exe), nodeModulesSeg)
	if !ok {
		return npmOwner{}, false
	}
	dir := filepath.FromSlash(outer)
	if owner, ok := globalOwner(goos, dir, inside); ok {
		return owner, true
	}
	return projectOwner(goos, dir)
}

// globalOwner knows the global folders by their layout. Some of them have a
// manifest that names verdict, and are still no project.
func globalOwner(goos, dir, inside string) (npmOwner, bool) {
	at := filepath.ToSlash(dir) + "/"
	latest := npmPackage + "@latest"
	owner := npmOwner{folder: dir, global: true}
	switch {
	case strings.Contains(at, voltaImages):
		owner.upgrade, owner.remove = "volta install "+latest, "volta uninstall "+npmPackage
	case strings.Contains(at, "/pnpm/global/"), pnpmStoreOfGlobals(at):
		owner.upgrade, owner.remove = "pnpm add -g "+latest, "pnpm remove -g "+npmPackage
	case strings.HasSuffix(at, "/install/global/"):
		owner.upgrade, owner.remove = "bun add -g "+latest, "bun remove -g "+npmPackage
	case strings.HasSuffix(strings.ToLower(at), "/yarn/global/"):
		owner.upgrade, owner.remove = "yarn global add "+latest, "yarn global remove "+npmPackage
	case !strings.HasPrefix(inside, npmPackage):
		return npmOwner{}, false
	case filepath.Base(dir) == libDir && (linkedFromBin(dir) || !isFile(filepath.Join(dir, manifestFile))):
		owner.folder = filepath.Dir(dir)
		owner.npmGlobal(goos)
	case isFile(filepath.Join(dir, manifestFile)):
		return npmOwner{}, false
	case isFile(filepath.Join(dir, "verdict.cmd")):
		owner.npmGlobal(goos)
	default:
		return npmOwner{}, false
	}
	return owner, true
}

// linkedFromBin is true of the lib folder of a prefix: npm links the commands
// of a global package from the bin folder beside it. A package.json that
// somebody left in lib makes it no project.
func linkedFromBin(lib string) bool {
	target, err := filepath.EvalSymlinks(filepath.Join(filepath.Dir(lib), "bin", "verdict"))
	return err == nil && within(target, filepath.Join(lib, nodeModulesDir))
}

// pnpmStoreOfGlobals is true of a package in pnpm's shared store that a global
// install links to. A project can link there too, and none is named then.
func pnpmStoreOfGlobals(at string) bool {
	home, _, ok := strings.Cut(at, "/store/v")
	if !ok || !strings.Contains(at, "/links/") {
		return false
	}
	found, err := filepath.Glob(filepath.Join(globLiteral(filepath.FromSlash(home)), globalDir, "*", "*", nodeModulesDir,
		filepath.FromSlash(npmPackage)))
	return err == nil && len(found) > 0
}

// globLiteral keeps the signs in a folder's own name from being a pattern.
// Glob knows no escape on Windows, where such a folder then matches nothing.
func globLiteral(path string) string {
	if filepath.Separator == '\\' {
		return path
	}
	return strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`).Replace(path)
}

// npmGlobal names the prefix: the npm on PATH may belong to another Node. It
// leaves no command where the prefix cannot be written into one.
func (o *npmOwner) npmGlobal(goos string) {
	prefix, ok := shellArg(goos, o.folder)
	if !ok {
		return
	}
	at := " -g --prefix " + prefix + " " + npmPackage
	o.upgrade, o.remove = "npm install"+at+"@latest", "npm uninstall"+at
}

type manifest struct {
	Dependencies         map[string]any  `json:"dependencies"`
	DevDependencies      map[string]any  `json:"devDependencies"`
	OptionalDependencies map[string]any  `json:"optionalDependencies"`
	PeerDependencies     map[string]any  `json:"peerDependencies"`
	PackageManager       string          `json:"packageManager"`
	Workspaces           json.RawMessage `json:"workspaces"`
}

func readManifest(dir string) (manifest, bool) {
	raw, err := jq.CappedFile(filepath.Join(dir, manifestFile), maxManifest)
	if err != nil {
		return manifest{}, false
	}
	var m manifest
	return m, json.Unmarshal(raw, &m) == nil
}

func (m *manifest) namesVerdict() bool {
	return slices.ContainsFunc([]map[string]any{m.Dependencies, m.DevDependencies, m.OptionalDependencies, m.PeerDependencies},
		func(deps map[string]any) bool { _, ok := deps[npmPackage]; return ok })
}

func projectOwner(goos, dir string) (npmOwner, bool) {
	m, ok := readManifest(dir)
	if !ok {
		return npmOwner{}, false
	}
	at := dir
	if !m.namesVerdict() {
		if at = workspaceNaming(dir, append(m.workspacePatterns(), pnpmPatterns(dir)...)); at == "" {
			return npmOwner{}, false
		}
	}
	commands := projectCommands[projectManager(at)]
	if goos == windows {
		// No one line changes the folder in cmd.exe and in every PowerShell:
		// cmd.exe asks for /d to change the drive, PowerShell 5 knows no &&.
		return npmOwner{folder: at, upgrade: commands[0], remove: commands[1], inFolder: true}, true
	}
	cd := cdCommand + shellquote.Arg(at) + " && "
	return npmOwner{folder: at, upgrade: cd + commands[0], remove: cd + commands[1]}, true
}

// workspaceNaming is the first package of a workspace that names verdict,
// which npm and pnpm keep in the node_modules of the whole workspace.
func workspaceNaming(dir string, patterns []string) string {
	for _, pattern := range patterns {
		found, err := filepath.Glob(filepath.Join(globLiteral(dir), filepath.FromSlash(pattern)))
		if err != nil {
			continue
		}
		if i := slices.IndexFunc(found, folderNamesVerdict); i >= 0 {
			return found[i]
		}
	}
	return ""
}

func folderNamesVerdict(dir string) bool {
	m, ok := readManifest(dir)
	return ok && m.namesVerdict()
}

// workspacePatterns reads the two ways a manifest lists its packages.
func (m *manifest) workspacePatterns() []string {
	var patterns []string
	if json.Unmarshal(m.Workspaces, &patterns) == nil {
		return patterns
	}
	var held struct {
		Packages []string `json:"packages"`
	}
	if json.Unmarshal(m.Workspaces, &held) != nil {
		return nil
	}
	return held.Packages
}

// pnpmPatterns reads the list under packages in pnpm-workspace.yaml, one entry
// a line. A list written another way reads empty, and then no folder is named.
func pnpmPatterns(dir string) []string {
	raw, err := jq.CappedFile(filepath.Join(dir, "pnpm-workspace.yaml"), maxManifest)
	if err != nil {
		return nil
	}
	var patterns []string
	listed := false
	for line := range strings.Lines(string(raw)) {
		text, _, _ := strings.Cut(line, " #")
		text = strings.TrimSpace(text)
		entry, isEntry := strings.CutPrefix(text, "- ")
		if isEntry && listed {
			patterns = append(patterns, strings.Trim(strings.TrimSpace(entry), `"'`))
		} else if !strings.ContainsAny(line[:1], " \t\r\n#") {
			listed = text == "packages:"
		}
	}
	return patterns
}

// projectCommands is how each package manager updates and removes a package a
// manifest names. Another manager than the project's own would rebuild its
// node_modules.
var projectCommands = map[string][2]string{
	ChannelNPM:  {"npm install " + npmPackage + "@latest", "npm uninstall " + npmPackage},
	ChannelPNPM: {"pnpm update --latest " + npmPackage, "pnpm remove " + npmPackage},
	ChannelBun:  {"bun update --latest " + npmPackage, "bun remove " + npmPackage},
	ChannelYarn: {"yarn add " + npmPackage + "@latest", "yarn remove " + npmPackage},
}

var lockFiles = []struct{ name, manager string }{
	{"package-lock.json", ChannelNPM},
	{"npm-shrinkwrap.json", ChannelNPM},
	{"pnpm-lock.yaml", ChannelPNPM},
	{"pnpm-workspace.yaml", ChannelPNPM},
	{"bun.lock", ChannelBun},
	{"bun.lockb", ChannelBun},
	{"yarn.lock", ChannelYarn},
}

// projectManager goes by the nearest lock file or packageManager field: a
// workspace has them at its root.
func projectManager(dir string) string {
	for range projectWalkDepth {
		if manager := folderManager(dir); manager != "" {
			return manager
		}
		dir = filepath.Dir(dir)
	}
	return ChannelNPM
}

func folderManager(dir string) string {
	if m, ok := readManifest(dir); ok {
		name, _, _ := strings.Cut(m.PackageManager, "@")
		if _, known := projectCommands[name]; known {
			return name
		}
	}
	for _, lock := range lockFiles {
		if isFile(filepath.Join(dir, lock.name)) {
			return lock.manager
		}
	}
	return ""
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
