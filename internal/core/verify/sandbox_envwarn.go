package verifycore

import (
	"fmt"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/envsecret"
)

const maxNamedSecrets = 10

func procEnvExposed(mechanism string) bool {
	return mechanism == sandboxMechanismSandboxExec || mechanism == sandboxMechanismUnshareNet
}

func secretEnvNames(environ []string) (names []string, malformed int) {
	for _, kv := range environ {
		name, _, ok := secretEntry(kv)
		switch {
		case !ok:
		case !envNameShaped(name):
			malformed++
		case !slices.Contains(names, name):
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names, malformed
}

func envNameShaped(name string) bool {
	return name != "" && strings.IndexByte(envNameDigits, name[0]) < 0 && strings.Trim(name, envNameChars) == ""
}

const (
	envNameDigits = "0123456789"
	envNameChars  = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz_" + envNameDigits
)

func exposedSecretsWarning(mechanism string, environ []string) string {
	if !procEnvExposed(mechanism) {
		return ""
	}
	names := ExposedSecretNames(environ)
	if names == "" {
		return ""
	}
	why := "sandbox-exec cannot hide other processes' environments from the command (macOS kern.procargs2)"
	address := core.ProcessEnvironmentsURL
	if mechanism == sandboxMechanismUnshareNet {
		why = "the network-only sandbox leaves the host /proc readable to the command"
		address = core.ManualURL + "#hostile-pr-sandbox-recipe"
	}
	return why + ", and verdict's own environment carries " + names +
		" — unset them before verifying a hostile PR, or run the bwrap recipe in a Linux VM " +
		"(" + address + ")"
}

// ExposedSecretNames lists the secret-named variables in environ, skipping the
// expected names.
func ExposedSecretNames(environ []string, expected ...string) string {
	names, malformed := secretEnvNames(environ)
	names = slices.DeleteFunc(names, func(name string) bool { return slices.Contains(expected, name) })
	if len(names) == 0 && malformed == 0 {
		return ""
	}
	return describeNames(names, malformed, environ)
}

func describeNames(names []string, malformed int, environ []string) string {
	shown := names[:min(len(names), maxNamedSecrets)]
	parts := make([]string, 0, len(shown)+2)
	for _, name := range shown {
		parts = append(parts, envsecret.ScrubShapes(redactShapes(redactSecrets(name, environ))))
	}
	if more := len(names) - len(shown); more > 0 {
		parts = append(parts, fmt.Sprintf("and %d more", more))
	}
	if malformed > 0 {
		parts = append(parts, fmt.Sprintf("and %d malformed name(s)", malformed))
	}
	return strings.Join(parts, ", ")
}
