package run

import (
	"strings"

	"github.com/stainless-code/verdict/internal/agentcatalog"
)

func displayPassThrough(def *agentcatalog.Launch, args, environ []string) ([]string, bool) {
	shape := make([]string, len(args))
	for i := range shape {
		shape[i] = redactedValue
	}
	safe := true
	known := secretValues(environ)
	for i := 0; i < len(args); {
		n, ok := displayOption(def, args[i:], known)
		if ok {
			copy(shape[i:i+n], args[i:i+n])
		} else {
			safe = false
		}
		i += n
	}
	return shape, safe
}

func displayOption(def *agentcatalog.Launch, args, known []string) (int, bool) {
	if key, value, ok := modelConfig(def, args); ok && modelSetting(key) {
		return 2, displayValue(value, known)
	}
	name, value, inline := strings.Cut(args[0], "=")
	switch name {
	case modelFlag, "-m", "--max-budget-usd", "--max-cost", "--max-turns":
	default:
		return 1, false
	}
	if inline {
		return 1, displayValue(value, known)
	}
	if len(args) < 2 {
		return 1, false
	}
	return 2, displayValue(args[1], known)
}

// modelSetting reports a config key that names or tunes the model itself. A
// connection setting's value can be a URL or header carrying a credential, so
// a render never shows one.
func modelSetting(key string) bool {
	return !strings.Contains(key, ".") && (key == "model" || strings.HasPrefix(key, "model_"))
}

func displayValue(value string, known []string) bool {
	const chars = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_.:/"
	return value != "" && strings.Trim(value, chars) == "" && !isSecretValue(value, known)
}

func printablePassThrough(def *agentcatalog.Launch, args, environ []string) bool {
	_, safe := displayPassThrough(def, args, environ)
	return safe
}

func (st *state) displayArgv(args *launchArgs) ([]string, []string) {
	shape, secrets := recordArgv(args.argv, args.prompt, st.req.Environ)
	displayed, _ := displayPassThrough(&args.def, st.req.PassThrough, st.req.Environ)
	offset := argvPrefixLen(&args.def, args.model(), args.fixed())
	for i, value := range displayed {
		if value == redactedValue {
			secrets = append(secrets, st.req.PassThrough[i])
		}
		shape[offset+i] = value
	}
	return shape, secrets
}
