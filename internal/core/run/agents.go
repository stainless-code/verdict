package run

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/agentcatalog"
	"github.com/stainless-code/verdict/internal/config"
)

const modelFlag = "--model"

const agentSourcePrefs = "prefs"

const (
	nameClaude   = "claude"
	nameCodex    = "codex"
	nameCursor   = "cursor"
	nameOpenCode = "opencode"
)

func lookupAgent(name string) (agentcatalog.Launch, bool) {
	for _, row := range agentcatalog.All() {
		if row.Launch != nil && row.Name == name {
			return *row.Launch, true
		}
	}
	return agentcatalog.Launch{}, false
}

// AgentNames returns the known agent names in table order.
func AgentNames() []string {
	first := []string{nameClaude, nameCodex, nameCursor, nameOpenCode}
	names := make([]string, 0, len(agentcatalog.All()))
	for _, name := range first {
		if _, ok := lookupAgent(name); ok {
			names = append(names, name)
		}
	}
	for _, row := range agentcatalog.All() {
		name := row.Name
		if row.Launch != nil && !slices.Contains(first, name) {
			names = append(names, name)
		}
	}
	return names
}

func argvFor(def *agentcatalog.Launch, model string, restriction, passthrough []string, prompt string) []string {
	var argv []string
	argv = append(argv, def.Binary)
	argv = append(argv, def.Args...)
	argv = append(argv, restriction...)
	if model != "" && def.ModelFlag != "" {
		argv = append(argv, def.ModelFlag, model)
	}
	argv = append(argv, passthrough...)
	if def.PromptFlag != "" {
		argv = append(argv, def.PromptFlag)
	}
	return append(argv, prompt)
}

func argvPrefixLen(def *agentcatalog.Launch, model string, restriction []string) int {
	n := 1 + len(def.Args) + len(restriction)
	if model != "" && def.ModelFlag != "" {
		n += 2
	}
	return n
}

func discoveryRestriction(def *agentcatalog.Launch, allowShell bool) []string {
	if allowShell || len(def.DiscoveryArgs) == 0 {
		return nil
	}
	return slices.Clone(def.DiscoveryArgs)
}

func ownedFlagArg(def *agentcatalog.Launch, passthrough []string, allowShell bool) string {
	return spelledFlag(def.DiscoveryOwnedFlags, passthrough, allowShell)
}

func reviewOwnedArg(def *agentcatalog.Launch, passthrough []string, allowShell bool) string {
	return spelledFlag(def.ReviewOwnedFlags, passthrough, allowShell)
}

func spelledFlag(flags, passthrough []string, allowShell bool) string {
	if allowShell {
		return ""
	}
	for _, arg := range passthrough {
		if slices.ContainsFunc(flags, func(flag string) bool { return spells(arg, flag) }) {
			return arg
		}
	}
	return ""
}

const shortFlagLen = 2

func spells(arg, flag string) bool {
	if len(flag) == shortFlagLen && !strings.HasPrefix(flag, "--") {
		return strings.HasPrefix(arg, flag)
	}
	return strings.Contains(arg, flag)
}

func reviewArgs(def *agentcatalog.Launch) []string {
	return slices.Clone(def.ReviewArgs)
}

const (
	optionPrefix = "-"
	inlineValue  = "="
)

func operatorSpells(passthrough, flags []string) bool {
	return slices.ContainsFunc(passthrough, func(arg string) bool {
		name, _, _ := strings.Cut(arg, inlineValue)
		return slices.Contains(flags, name) || slices.ContainsFunc(flags, func(flag string) bool {
			return attachedShort(arg, flag)
		})
	})
}

// Getopt-style parsers read `-sdanger-full-access` as `-s danger-full-access`.
func attachedShort(arg, flag string) bool {
	return len(flag) == shortFlagLen && !strings.HasPrefix(flag, "--") &&
		len(arg) > shortFlagLen && strings.HasPrefix(arg, flag)
}

func reviewGrant(def *agentcatalog.Launch, passthrough []string, cwd, stateRoot, dir string) (grant []string, why string) {
	if len(def.ReviewWriteArgs) == 0 || decidesPermissions(def, passthrough) {
		return nil, ""
	}
	path, why := rulePath(cwd, stateRoot, dir)
	if why != "" {
		return nil, why
	}
	for _, arg := range def.ReviewWriteArgs {
		grant = append(grant, strings.ReplaceAll(arg, agentcatalog.ReviewDir, path))
	}
	return grant, ""
}

const rulePathSafe = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_./~@+="

// Claude Code permission rules spell a path `./<rel>` inside the working
// directory and `//<abs>` outside it, with a Windows drive in POSIX form
// (C:\x is //c/x).
func rulePath(cwd, stateRoot, dir string) (path, why string) {
	realCwd, realDir, why := grantDirs(cwd, stateRoot, dir)
	if why != "" {
		return "", why
	}
	if rel, err := filepath.Rel(realCwd, realDir); err == nil && strictlyWithin(realCwd, realDir) {
		path = "./" + filepath.ToSlash(rel)
	} else {
		path = absoluteRulePath(realDir)
	}
	switch {
	case path == "":
		return "", "its volume has no permission-rule spelling"
	case strings.Trim(path, rulePathSafe) != "":
		return "", "its path holds a character the permission-rule syntax reads as syntax"
	}
	return path, ""
}

func grantDirs(cwd, stateRoot, dir string) (realCwd, realDir, why string) {
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", "", "its directory cannot be resolved"
	}
	realState, err := filepath.EvalSymlinks(stateRoot)
	if err != nil || !strictlyWithin(realState, realDir) {
		return "", "", "its directory resolves outside .verdict/state"
	}
	realCwd, err = filepath.EvalSymlinks(cwd)
	if err != nil {
		return "", "", "the agent's working directory cannot be resolved"
	}
	if realCwd == realDir || strictlyWithin(realDir, realCwd) {
		return "", "", "its directory holds the agent's working directory"
	}
	return realCwd, realDir, ""
}

func strictlyWithin(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != "." && rel != ".." && !filepath.IsAbs(rel) &&
		!strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func absoluteRulePath(abs string) string {
	vol := filepath.VolumeName(abs)
	rest := abs[len(vol):]
	switch {
	case rest == "" || rest == string(filepath.Separator) || rest == "/":
		return ""
	case vol == "":
		return "/" + filepath.ToSlash(abs)
	case len(vol) == 2 && vol[1] == ':':
		return "//" + strings.ToLower(vol[:1]) + filepath.ToSlash(rest)
	}
	return ""
}

// EditArgs is the edit grant the named agent's row documents, nil for a
// prefs-defined or unknown agent.
func EditArgs(name string, agents []config.PersonalAgent) []string {
	st := &state{defs: agents}
	def, ok := st.lookupAgent(name)
	if !ok {
		return nil
	}
	return slices.Clone(def.EditArgs)
}

// LoopArgs checks the self-review loop's `--` tail against its allowlist: only
// the named agent's model flag, each with one value, in the spaced form. ok is
// false when any argument is outside the list, bad is the first such argument,
// and allowed names the flags that are. An agent that ignores the `=` form (pi)
// would run its default model while pricing records the named one.
func LoopArgs(name string, agents []config.PersonalAgent, args []string) (bad string, ok bool, allowed []string) {
	st := &state{defs: agents}
	def, _ := st.lookupAgent(name)
	if def.ModelFlag != "" {
		allowed = append([]string{def.ModelFlag}, def.ModelFlagAliases...)
	}
	for i := 0; i < len(args); i++ {
		switch {
		case !slices.Contains(allowed, args[i]):
			return args[i], false, allowed
		case i+1 < len(args) && safeValue(args[i+1]):
			i++
		default:
			return args[i], false, allowed
		}
	}
	return "", true, allowed
}

func safeValue(v string) bool {
	return v != "" && !strings.HasPrefix(v, optionPrefix)
}

func knownAgents() string {
	return strings.Join(AgentNames(), ", ")
}
