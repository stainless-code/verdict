package upgrade

import (
	"context"
	"path/filepath"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/skill"
	"github.com/stainless-code/verdict/internal/storepath"
)

// Uninstall removes an installer-managed binary plus its receipt, and (on
// request) the marked PATH block. Every other channel is refused with the
// owning removal command.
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
	_ = storepath.Remove(det.InstallDir)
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
		if cmd, ok := skillUninstallCommand(det.goos, det.exe); ok {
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
	advice := "remove it with: " + uninstallCommand(det)
	switch det.Channel {
	case ChannelProject:
		advice = ownerRemoves(det)
	case ChannelUnknown:
		advice = deleteAdvice(det)
	}
	if advice == "" {
		return &core.RefusalError{
			Code: codeUninstallGate,
			Message: core.Msgf("%s is not installer-managed, and no manifest beside its node_modules folder names %s: "+
				"remove it with whatever put it there", det.exe, npmPackage),
		}
	}
	return &core.RefusalError{
		Code:    codeUninstallGate,
		Message: core.Msgf("%s is not installer-managed; %s", det.exe, advice),
	}
}

// deleteAdvice is for a program that nobody is known to have installed. The
// installer leaves a receipt that names its own, and may have written a PATH
// line: that copy is not done with by deleting the file.
func deleteAdvice(det *detection) string {
	dir := filepath.Dir(det.exe)
	if !receiptNames(filepath.Join(dir, receiptName), filepath.Base(det.exe)) {
		return "delete that file: nothing else was installed with it"
	}
	shown, ok := shellArg(det.goos, dir)
	if !ok {
		shown = "its folder"
	}
	return "but a receipt of the installer lies beside it: run uninstall again without VERDICT_INSTALL_METHOD, " +
		"and with VERDICT_INSTALL set to " + shown
}

// ownerRemoves says how whoever put a copy below node_modules removes it, ""
// when nobody is known.
func ownerRemoves(det *detection) string {
	owner, ok := ownerOf(det.goos, det.exe)
	switch {
	case !ok:
		return ""
	case owner.remove == "":
		return "remove it with the npm that has its global packages in " + owner.folder
	}
	return owner.at("remove it with: ", owner.remove)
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
	default:
		return "brew uninstall " + brewTarget
	}
}

func skillUninstallCommand(goos, exe string) (string, bool) {
	root := skillRoot(exe)
	if filepath.Base(root) != skill.Name {
		return "", false
	}
	dir, ok := shellArg(goos, filepath.Dir(root))
	if !ok {
		return "", false
	}
	return "verdict skill uninstall --dir " + dir + " --force", true
}
