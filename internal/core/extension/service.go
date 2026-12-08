package extensioncore

import (
	"context"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/contenttree"
	"github.com/stainless-code/verdict/internal/core"
)

// TestRequest asks for the conformance kit over one listed extension.
type TestRequest struct {
	core.ReadRequest
	Name         string
	SettingsPath string
	// Runner runs the extension and enforces the memory cap.
	Runner core.Commander
	// Environ is the process's whole environment: the relocated credential
	// files the sandbox denies and the values redacted from what the
	// extension says.
	Environ []string
}

// Test runs the conformance kit over the extension the settings list as
// req.Name.
func Test(ctx context.Context, req *TestRequest) (*Conformance, error) {
	settings, ref := config.LoadPersonal(req.SettingsPath)
	if ref != nil {
		return nil, ref //nolint:wrapcheck // already a typed refusal
	}
	ext, err := Find(settings.Extensions, req.Name)
	if err != nil {
		return nil, err
	}
	host := Host{Commander: req.Runner, Env: req.Environ}
	// Inside a checkout the same programs are refused, and the same
	// directories hidden, as during a fetch there.
	git := contenttree.Git{Cmdr: req.Commander, Root: req.RepoRootPath(), Env: host.Env}
	top, private, err := git.Directories(ctx)
	switch {
	case err == nil:
		host.Root, host.Deny = top, private
	case contenttree.InCheckout(git.Root):
		return nil, refuseExtensionf(codeSandbox, ext.Name,
			"the checkout cannot be inspected, so it cannot be hidden from the program: %v", err)
	}
	if w := host.EnvWarning(); w != "" {
		req.Warn(w)
	}
	return host.Conform(ctx, &ext)
}
