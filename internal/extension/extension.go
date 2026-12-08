// Package extension is the extension verb's CLI adapter: argv parsing, one
// call into the extension service, and rendering. Domain logic lives in
// internal/core/extension.
package extension

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/stainless-code/verdict/internal/cli"
	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	extensioncore "github.com/stainless-code/verdict/internal/core/extension"
	"github.com/stainless-code/verdict/internal/readcommon"
)

// verbExtension is the verb name every envelope carries.
const verbExtension = "extension"

const subTest = "test"

// testArgs is `test <name>`.
const testArgs = 2

const usage = "usage: verdict extension test <name> [--json]"

// Run executes `extension test <name>`: the conformance kit over one listed
// extension.
func Run(ctx context.Context, r *cli.Runner, args []string, req readcommon.Request) int {
	if len(args) != testArgs || args[0] != subTest {
		return r.ReportUsage(&cli.UsageError{Message: usage})
	}
	r.RouteHuman()
	if code, done := r.Canceled(ctx, verbExtension); done {
		return code
	}
	read := r.Read(req, coreexec.Runner{OutputCap: coreexec.FetchOutputCap, MissingTool: true})
	result, err := extensioncore.Test(ctx, &extensioncore.TestRequest{
		ReadRequest:  read,
		Name:         args[1],
		SettingsPath: cli.SettingsPath(req.Env["HOME"], req.Env["XDG_CONFIG_HOME"]),
		Runner:       coreexec.Watchdog{},
		Environ:      os.Environ(),
	})
	if err != nil {
		return refuse(r, err)
	}
	// In JSON mode the case lines go to stderr, so a failed run still says why.
	for _, c := range result.Cases {
		render(r, c)
	}
	if ref := result.Refusal(); ref != nil {
		return r.RefuseTyped(ref)
	}
	if r.JSONMode {
		r.Emit(verbExtension, "", "", read.TimeUTC(), "", r.Warnings, result)
		return cli.ExitOK
	}
	fmt.Fprint(r.Human, core.Msgf("%s: conforms to protocol version %s (%d cases)\n",
		result.Name, result.ProtocolVersion, len(result.Cases)))
	return cli.ExitOK
}

func render(r *cli.Runner, c extensioncore.CaseResult) {
	if c.Passed {
		fmt.Fprint(r.Human, core.Msgf("pass %s: %s\n", c.ID, c.About))
		return
	}
	fmt.Fprint(r.Human, core.Msgf("FAIL %s: %s — %s\n", c.ID, c.About, c.Detail))
}

func refuse(r *cli.Runner, err error) int {
	if ref, ok := errors.AsType[*core.RefusalError](err); ok {
		return r.RefuseTyped(ref)
	}
	if errors.Is(err, context.Canceled) {
		return r.RefuseTyped(&core.RefusalError{Code: "canceled", Message: "extension test canceled"})
	}
	return r.Refuse(&core.RefusalError{Code: "extension-failed", Message: core.Msgf("extension test failed: %v", err)})
}
