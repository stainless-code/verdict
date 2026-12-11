package agentusage

import (
	"bufio"
	"bytes"
	"path/filepath"
	"strings"

	"github.com/stainless-code/verdict/internal/jq"
)

const maxCodexConfigBytes = 1 << 20

// CodexModel is the model a `codex exec` launch runs, and whether verdict can
// name it at all — a named model is priced only if the operator priced it.
// Codex's own precedence decides it:
// -m/--model over the merged configuration, where a `-c model=…` override,
// the selected profile's model, and config.toml's top-level model layer.
// The profile is -p/--profile, a `-c profile=…` override, or config.toml's
// `profile`; its model is read from both a [profiles.<name>] table and the
// <name>.config.toml file Codex now keeps beside config.toml. Where the order
// between an override and a profile is not settled by Codex's source, the two
// must agree: a disagreement, or a relevant key verdict cannot read, is no
// name at all, never the cheaper guess. The provider does not matter here: the
// operator prices whatever model codex runs, local or hosted. An --oss or
// --local-provider run takes its provider's own default model over the
// configured one, so only -m names it.
func CodexModel(home string, args []string) (string, bool) {
	model, why := CodexModelWhy(home, args)
	return model, why == ""
}

// CodexModelWhy is [CodexModel] with the reason a launch's model cannot be
// named, "" when it can: each names its cause and its fix.
func CodexModelWhy(home string, args []string) (model, why string) {
	flags := scanCodexArgs(args)
	if flags.unclear {
		return "", "a `-c` override names a model, provider, or profile key verdict cannot place; " +
			"pass the model as -m <model> instead"
	}
	cfg := readCodexFile(filepath.Join(home, "config.toml"), home != "")
	sel, ok := cfg.selection(home, &flags)
	switch {
	case !ok:
		return "", "its config.toml or selected profile has a model, provider, or profile key verdict " +
			"cannot read, or names a profile it cannot find"
	case flags.model != "":
		return flags.model, ""
	case flags.local:
		return "", "an --oss or --local-provider run uses its local provider's default model, " +
			"which the launch does not name; pass it as -m <model>"
	}
	model, ok = agreed(flags.cfgModel, sel.model)
	if !ok {
		return "", "a `-c model=` override and its selected profile name different models; " +
			"pass the model as -m <model>"
	}
	if model = firstNonEmpty(model, cfg.top["model"]); model == "" {
		return "", "no model is named (no -m/--model, no model in its config.toml or selected profile)"
	}
	return model, ""
}

type codexArgs struct {
	model, cfgModel, profile, cfgProfile, provider string
	local, unclear                                 bool
}

func scanCodexArgs(args []string) codexArgs {
	var out codexArgs
	for i, arg := range args {
		name, value, inline := strings.Cut(arg, "=")
		if !inline && i+1 < len(args) {
			value = args[i+1]
		}
		switch name {
		case "-m", "--model":
			out.model = value
		case "-p", "--profile":
			out.profile = value
		case "-c", "--config":
			applyOverride(&out, value)
		case "--oss", "--local-provider":
			out.local = true
		}
	}
	return out
}

// applyOverride reads one `-c key=value` override. Codex parses the value as
// TOML and falls back to the raw string, so either spelling is read; an
// override of a model key verdict cannot place (a dotted profile path) makes
// the launch unpriced.
func applyOverride(out *codexArgs, override string) {
	key, value, ok := strings.Cut(override, "=")
	if !ok {
		return
	}
	switch key = strings.TrimSpace(key); key {
	case codexKeyModel:
		out.cfgModel = unquote(value)
	case codexKeyProvider:
		out.provider = unquote(value)
	case codexKeyProfile:
		out.cfgProfile = unquote(value)
	default:
		out.unclear = out.unclear || relevantKey(key)
	}
}

const (
	codexKeyModel    = "model"
	codexKeyProvider = "model_provider"
	codexKeyProfile  = "profile"
)

func relevantKey(key string) bool {
	last := unquote(key[strings.LastIndex(key, ".")+1:])
	return last == codexKeyModel || last == codexKeyProvider || last == codexKeyProfile
}

func agreed(a, b string) (string, bool) {
	if a != "" && b != "" && a != b {
		return "", false
	}
	return firstNonEmpty(a, b), true
}

type codexConfig struct {
	top      map[string]string
	profiles map[string]map[string]string
	unclear  bool
}

type profileSelection struct {
	model, provider string
}

func (c *codexConfig) selection(home string, flags *codexArgs) (profileSelection, bool) {
	name, ok := agreed(flags.profile, flags.cfgProfile)
	if c.unclear || !ok {
		return profileSelection{}, false
	}
	name = firstNonEmpty(name, c.top[codexKeyProfile])
	if name == "" {
		return profileSelection{}, true
	}
	if !safeProfileName(name) {
		return profileSelection{}, false
	}
	table := c.profiles[name]
	file := readCodexFile(filepath.Join(home, name+".config.toml"), home != "")
	model, modelOK := agreed(table[codexKeyModel], file.top[codexKeyModel])
	provider, providerOK := agreed(table[codexKeyProvider], file.top[codexKeyProvider])
	return profileSelection{model: model, provider: provider}, !file.unclear && modelOK && providerOK
}

func safeProfileName(name string) bool {
	return name != "." && name != ".." && !strings.ContainsAny(name, `/\`)
}

func readCodexFile(path string, read bool) codexConfig {
	cfg := codexConfig{top: map[string]string{}, profiles: map[string]map[string]string{}}
	if !read {
		return cfg
	}
	raw, err := jq.CappedFile(path, maxCodexConfigBytes)
	if err == nil {
		cfg.parse(raw)
	}
	return cfg
}

func (c *codexConfig) parse(raw []byte) {
	table := c.top
	scan := bufio.NewScanner(bytes.NewReader(raw))
	scan.Buffer(nil, maxCodexConfigBytes)
	for scan.Scan() {
		line := strings.TrimSpace(stripComment(scan.Text()))
		switch {
		case line == "":
		case strings.HasPrefix(line, "["):
			table = c.table(line)
		case table != nil:
			c.setKey(table, line)
		}
	}
}

func (c *codexConfig) setKey(table map[string]string, line string) {
	key, value, ok := strings.Cut(line, "=")
	if !ok {
		return
	}
	key = strings.TrimSpace(key)
	if !relevantKey(key) {
		c.unclear = c.unclear || inlineModel(value)
		return
	}
	str, ok := tomlString(value)
	if !ok || strings.Contains(key, ".") {
		c.unclear = true
		return
	}
	table[unquote(key)] = str
}

func (c *codexConfig) table(header string) map[string]string {
	if strings.Trim(header, "[] ") == "profiles" {
		return map[string]string{}
	}
	name, ok := strings.CutPrefix(strings.Trim(header, "[] "), "profiles.")
	if !ok || name == "" || strings.HasPrefix(header, "[[") {
		return nil
	}
	name = unquote(name)
	if c.profiles[name] == nil {
		c.profiles[name] = map[string]string{}
	}
	return c.profiles[name]
}

func inlineModel(value string) bool {
	value = strings.TrimSpace(value)
	return strings.HasPrefix(value, "{") && strings.Contains(value, codexKeyModel)
}

func stripComment(line string) string {
	var quote byte
	for i := 0; i < len(line); i++ {
		if quote == 0 && line[i] == '#' {
			return line[:i]
		}
		quote, i = advanceQuote(line, i, quote)
	}
	return line
}

func advanceQuote(line string, i int, quote byte) (byte, int) {
	switch ch := line[i]; {
	case quote == '"' && ch == '\\':
		return quote, i + 1
	case quote != 0 && ch == quote:
		return 0, i
	case quote == 0 && (ch == '"' || ch == '\''):
		return ch, i
	}
	return quote, i
}

func tomlString(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if len(value) < 2 || (value[0] != '"' && value[0] != '\'') || value[len(value)-1] != value[0] {
		return "", false
	}
	inner := value[1 : len(value)-1]
	if strings.ContainsRune(inner, rune(value[0])) || strings.ContainsRune(inner, '\\') {
		return "", false
	}
	return inner, true
}

func unquote(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && (s[0] == '"' || s[0] == '\'') && s[len(s)-1] == s[0] {
		return s[1 : len(s)-1]
	}
	return s
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
