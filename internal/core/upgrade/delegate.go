package upgrade

import (
	"context"
	"errors"
	"os/exec"
	"strings"

	"github.com/stainless-code/verdict/internal/childenv"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
)

func delegate(ctx context.Context, req *Request, det *detection) (Response, *core.RefusalError) {
	if det.Channel == ChannelBrew && req.PinVersion != "" {
		return Response{}, &core.RefusalError{
			Code:    codeVersionPin,
			Message: "the Homebrew formula owns version selection; run: brew upgrade " + brewTarget,
		}
	}
	argv := managerUpdate(det.Channel, req.PinVersion)
	if len(argv) == 0 {
		return Response{}, &core.RefusalError{Code: codeUnidentified, Message: core.Msgf(
			"no package-manager update for channel %s", det.Channel)}
	}
	look := req.LookPath
	if look == nil {
		look = exec.LookPath
	}
	path, err := look(argv[0])
	if err != nil {
		return Response{}, &core.RefusalError{
			Code:    codeManagerMissing,
			Message: core.Msgf("%s is not on PATH; install it, then re-run: %s", argv[0], strings.Join(argv, " ")),
		}
	}
	req.human(core.Msgf("upgrade: running %s", strings.Join(argv, " ")))
	runArgv := append([]string{path}, argv[1:]...)
	code, err := req.run(ctx, runArgv)
	resp := Response{Channel: det.Channel, Action: ActionDelegate, Command: argv, ExitCode: code}
	if err != nil {
		return resp, &core.RefusalError{Code: codeManagerFailed, Message: core.Msgf("%s failed: %v", argv[0], err)}
	}
	if code != 0 {
		return resp, &core.RefusalError{
			Code:    codeManagerFailed,
			Message: core.Msgf("%s exited %d; the manager owns the install", argv[0], code),
		}
	}
	return resp, nil
}

func (req *Request) run(ctx context.Context, argv []string) (int, error) {
	if req.Exec != nil {
		return req.Exec(ctx, argv, req.EnvSlice, req.Stdout, req.Stderr)
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...) //nolint:gosec // G204: argv comes from the fixed channel table, never agent input
	cmd.Stdout = req.Stdout
	cmd.Stderr = req.Stderr
	cmd.Env = req.EnvSlice
	cmd.WaitDelay = commandWaitDelay
	if err := childenv.Apply(cmd); err != nil {
		return 0, jq.Sealed("run "+argv[0], err)
	}
	err := cmd.Run()
	if err == nil {
		return 0, nil
	}
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return exit.ExitCode(), nil
	}
	return 0, jq.Sealed("run "+argv[0], err)
}
