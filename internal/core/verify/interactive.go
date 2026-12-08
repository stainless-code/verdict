package verifycore

import "github.com/stainless-code/verdict/internal/core"

// InteractiveTimeout is the budget, in seconds, a long-running local surface
// gives one verify run.
const InteractiveTimeout = "300"

// SandboxedRequest is the one verify a long-running local surface (`serve`,
// `lsp`) starts: the bundle's patch.json check under the enforced sandbox, as
// `verify --sandbox` runs it. It carries no extra environment allowance and
// never the network-only opt-in.
func SandboxedRequest(read *core.ReadRequest, environ []string) *Request {
	return &Request{
		ReadRequest: *read,
		TimeoutRaw:  InteractiveTimeout,
		Environ:     environ,
		Sandbox:     true,
	}
}
