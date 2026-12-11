package verifycore

import "github.com/stainless-code/verdict/internal/core"

// InteractiveTimeout is the budget, in seconds, a long-running local
// surface gives one verify run.
const InteractiveTimeout = "300"

// SandboxedRequest is the one verify a long-running local surface starts,
// under the enforced sandbox.
func SandboxedRequest(read *core.ReadRequest, environ []string) *Request {
	return &Request{
		ReadRequest: *read,
		TimeoutRaw:  InteractiveTimeout,
		Environ:     environ,
		Sandbox:     true,
	}
}
