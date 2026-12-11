// Package verifycore is the verify domain service: the allowlist gate, the
// watchdog spawn, and the patch outcome write.
package verifycore

import (
	"github.com/stainless-code/verdict/internal/core"
)

// Check runs the pre-exec allowlist gate over the raw verifyCmd, returning
// the typed refusal on the first hostile match and nil when clean.
func Check(raw string) *core.RefusalError {
	g := normalize(raw)
	for _, arm := range gateArms {
		if ref := arm(g); ref != nil {
			return ref
		}
	}
	return nil
}

var gateArms = []func(*gateText) *core.RefusalError{
	checkSentinel,
	checkCommandPosition,
	checkIndirection,
	checkGlobFragment,
	checkDestructive,
	checkCredential,
	checkNetworked,
	checkRepoEscape,
}

const (
	codeDestructive = "verify-destructive"
	codeNetworked   = "verify-networked"
	codeRepoEscape  = "verify-repo-escape"
)

//nolint:gosec // G101: refusal code, not a credential.
const codeCredential = "verify-credential-read"

func refuse(code, frag, detail string) *core.RefusalError {
	return &core.RefusalError{Code: code, Message: core.Msgf("refusing verifyCmd: matched '%s' (%s)", frag, detail)}
}
