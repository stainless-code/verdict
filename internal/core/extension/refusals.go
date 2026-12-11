package extensioncore

import (
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
)

const (
	codeUnlisted         = "extension-unlisted"
	codeInvalid          = "extension-invalid"
	codeDigest           = "extension-digest-mismatch"
	codeSandbox          = "extension-sandbox-unavailable"
	codeFailed           = "extension-failed"
	codeBadOutput        = "extension-bad-output"
	codeProtocolMismatch = "extension-protocol-mismatch"
	codeLimit            = "extension-limit"
	codeContent          = "extension-content-unavailable"
	codeNonconformant    = "extension-nonconformant"
)

const msgRefusal = "extension %q: %s"

func refuseExtension(code, name, reason string) *core.RefusalError {
	return &core.RefusalError{Code: code, Message: core.Msgf(msgRefusal, name, reason)}
}

func refuseExtensionf(code, name, format string, args ...any) *core.RefusalError {
	return &core.RefusalError{Code: code, Message: core.Msgf(msgRefusal, name, core.Trusted(core.Msgf(format, args...)))}
}

// ContentUnavailable refuses a run whose reviewed content cannot be read.
func ContentUnavailable(name, reason string) *core.RefusalError {
	return refuseExtension(codeContent, name, reason)
}

func errExposed(dir, location string) error {
	return jq.NewErrf("the run's writable directory %s holds the credential path %s; set XDG_CACHE_HOME elsewhere", dir, location)
}
