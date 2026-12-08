package upgrade

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/skill"
	"github.com/stainless-code/verdict/internal/shellquote"
	"github.com/stainless-code/verdict/internal/storepath"
)

// Uninstall removes an installer-managed binary plus its receipt, and (on
// request) the marked PATH block. Every other channel is refused with the
// owning removal command; a binary without a receipt is never removed.
func Uninstall(ctx context.Context, req *Request) (Response, *core.RefusalError) {
	det, ref := detect(req)
	if ref != nil {
		return Response{}, ref
	}
	if det.Channel != ChannelInstaller {
		return Response{}, uninstallRefusal(det)
	}
	removed := []string{det.exe, det.Receipt}
	if req.DryRun {
		return Response{
			Channel: det.Channel, Action: ActionUninstall,
			Target: det.exe, Removed: removed, DryRun: true,
		}, nil
	}
	resp, ref := removeInstaller(det, removed)
	if ref != nil {
		return resp, ref
	}
	if req.RemovePath {
		if ref := removePathEntry(ctx, req, det, &resp); ref != nil {
			return resp, ref
		}
	}
	return resp, nil
}

func removePathEntry(ctx context.Context, req *Request, det *detection, resp *Response) *core.RefusalError {
	where, changed, err := removePathMarker(ctx, req.envMap(), det.InstallDir)
	if err != nil {
		return &core.RefusalError{
			Code:    codeUpgradeFailed,
			Message: core.Msgf("removed the binary but could not remove the PATH entry: %s", err.Error()),
		}
	}
	resp.PathLineRemoved = changed
	if changed {
		req.human(core.Msgf("uninstall: removed the marked PATH line from %s", where))
	}
	return nil
}

func removeInstaller(det *detection, removed []string) (Response, *core.RefusalError) {
	if err := storepath.Remove(det.exe); err != nil {
		return Response{}, &core.RefusalError{Code: codeUpgradeFailed, Message: core.Msgf("cannot remove %s: %s", det.exe, err.Error())}
	}
	if err := storepath.Remove(det.Receipt); err != nil {
		return Response{}, &core.RefusalError{
			Code:    codeUpgradeFailed,
			Message: core.Msgf("removed the binary but not the receipt: %s", err.Error()),
		}
	}
	_ = storepath.Remove(det.InstallDir) // succeeds only when empty; foreign files keep the dir
	return Response{
		Channel: det.Channel, Action: ActionUninstall,
		Target: det.exe, Removed: removed,
	}, nil
}

func uninstallRefusal(det *detection) *core.RefusalError {
	if within(det.exe, det.InstallDir) && !validReceipt(det.Receipt) {
		return &core.RefusalError{
			Code: codeNoReceipt,
			Message: core.Msgf(
				"refusing to remove %s: no installer receipt (not installed by install.sh)", det.exe),
		}
	}
	if det.Channel == ChannelSkill {
		if cmd, ok := skillUninstallCommand(det.exe); ok {
			return &core.RefusalError{
				Code: codeUninstallGate,
				Message: core.Msgf(
					"%s is not installer-managed; remove it with: %s",
					det.exe, cmd),
			}
		}
		return &core.RefusalError{
			Code: codeUninstallGate,
			Message: core.Msgf(
				"%s is not installer-managed; remove it with the tool that installed the skill copy at %s",
				det.exe, skillRoot(det.exe)),
		}
	}
	return &core.RefusalError{
		Code: codeUninstallGate,
		Message: core.Msgf("%s is not installer-managed; remove it with: %s",
			det.exe, uninstallCommand(det)),
	}
}

func uninstallCommand(det *detection) string {
	switch det.Channel {
	case ChannelNPM:
		return "npm uninstall -g " + npmPackage
	case ChannelPNPM:
		return "pnpm remove -g " + npmPackage
	case ChannelBun:
		return "bun remove -g " + npmPackage
	case ChannelYarn:
		return "yarn global remove " + npmPackage
	case ChannelBrew:
		return "brew uninstall " + brewTarget
	case ChannelProject:
		return fmt.Sprintf("cd %s && npm uninstall %s", shellquote.Arg(projectRoot(filepath.Dir(det.exe))), npmPackage)
	case ChannelSkill:
		cmd, _ := skillUninstallCommand(det.exe)
		return cmd
	default:
		return installerCommand()
	}
}

// skillUninstallCommand names `verdict skill uninstall` only when that verb's
// fixed target is the detected skill root; any other skills dir has no
// command that can reach it, so this reports false and the refusal owns the
// hint instead of rendering prose as a command.
func skillUninstallCommand(exe string) (string, bool) {
	root := skillRoot(exe)
	if filepath.Base(root) != skill.Name {
		return "", false
	}
	return "verdict skill uninstall --dir " + shellquote.Arg(filepath.Dir(root)) + " --force", true
}
