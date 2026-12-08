package upgrade

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/childenv"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/release"
	"github.com/stainless-code/verdict/internal/storepath"
)

func selfReplace(ctx context.Context, req *Request, det *detection) (Response, *core.RefusalError) {
	base := strings.TrimRight(req.env("VERDICT_DOWNLOAD_URL"), "/")
	version, ref := resolveVersion(ctx, req, base)
	if ref != nil {
		return Response{}, ref
	}
	stage, err := storepath.MkdirTemp(det.InstallDir, ".verdict-stage-")
	if err != nil {
		return Response{}, &core.RefusalError{
			Code: codeUpgradeFailed,
			Message: core.Msgf("cannot stage an upgrade in %s: %s (set VERDICT_INSTALL; no root needed)",
				det.InstallDir, err),
		}
	}
	defer func() { _ = storepath.RemoveAll(stage) }() // staging is best-effort after the outcome is decided
	result, ref := release.FetchVerify(ctx, &release.Request{
		Client:           req.Client,
		RunCosign:        req.RunCosign,
		Version:          version,
		GOOS:             req.platform(),
		GOARCH:           runtime.GOARCH,
		BaseURL:          base,
		DownloadDir:      stage,
		StageDir:         stage,
		Cosign:           req.env("VERDICT_COSIGN"),
		RequireSignature: req.env("VERDICT_REQUIRE_SIGNATURE") == "1",
		Warn:             req.warn,
	})
	if ref != nil {
		return Response{}, ref
	}
	smoke := req.Smoke
	if smoke == nil {
		smoke = defaultSmoke
	}
	if err := smoke(ctx, result.Binary, version); err != nil {
		return Response{}, &core.RefusalError{
			Code: codeUpgradeFailed,
			Message: core.Msgf("the downloaded verdict %s failed its --version smoke test (%s); "+
				"the installed binary is untouched", version, err),
		}
	}
	if req.platform() == "windows" {
		return windowsHandoff(ctx, req, det, &result, version)
	}
	if err := replaceInstalled(req, det, &result, version); err != nil {
		return Response{}, &core.RefusalError{Code: codeUpgradeFailed, Message: core.Msgf("%v", err)}
	}
	return Response{
		Channel: ChannelInstaller,
		Action:  ActionSelfReplace,
		Version: version,
		Target:  det.exe,
		SHA256:  result.SHA256,
	}, nil
}

func resolveVersion(ctx context.Context, req *Request, base string) (string, *core.RefusalError) {
	pin := strings.TrimPrefix(req.PinVersion, "v")
	if pin != "" {
		if !release.ValidVersion(pin) {
			return "", &core.RefusalError{Code: codeBadVersion, Message: core.Msgf(
				"bad --version: %s (use X.Y.Z or vX.Y.Z)", req.PinVersion)}
		}
		return pin, nil
	}
	version, err := release.LatestVersion(ctx, req.Client, base)
	if err != nil {
		return "", &core.RefusalError{Code: codeUpgradeFailed, Message: core.Msgf("could not resolve the latest release: %s", err.Error())}
	}
	return version, nil
}

func replaceInstalled(req *Request, det *detection, result *release.Result, version string) error {
	backup := filepath.Join(filepath.Dir(result.Binary), "previous-"+filepath.Base(det.exe))
	if err := copyFile(det.exe, backup); err != nil {
		return jq.NewErrf("cannot back up %s: %s; the installed binary is untouched", det.exe, err.Error())
	}
	defer func() { _ = storepath.Remove(backup) }() // rollback already decided the outcome
	if err := atomic.Replace(result.Binary, det.exe); err != nil {
		return jq.NewErrf("atomic replace failed: %s; the old binary is untouched", err.Error())
	}
	body := receiptBody(filepath.Base(det.exe), version, receiptInstalledBy(det.Receipt, req.platform()))
	if err := atomic.WriteFile(det.Receipt, []byte(body)); err != nil {
		if rollback := atomic.Replace(backup, det.exe); rollback != nil {
			return jq.NewErrf("receipt write failed (%s) and rollback failed (%s)", err.Error(), rollback.Error())
		}
		return jq.NewErrf("receipt write failed: %s (old binary restored)", err.Error())
	}
	return nil
}

func windowsHandoff(
	ctx context.Context, req *Request, det *detection, result *release.Result, version string,
) (Response, *core.RefusalError) {
	dir, err := os.MkdirTemp("", "verdict-upgrade-")
	if err != nil {
		return Response{}, &core.RefusalError{Code: codeUpgradeFailed, Message: core.Msgf(
			"cannot stage the Windows handoff: %s", err.Error())}
	}
	helper := det.exe + helperImageSuffix
	if err := copyFile(result.Binary, helper); err != nil {
		return Response{}, &core.RefusalError{Code: codeUpgradeFailed, Message: core.Msgf(
			"cannot copy the new binary aside: %s", err.Error())}
	}
	handoff := Handoff{
		ParentPID:   os.Getpid(),
		Target:      det.exe,
		New:         helper,
		ReceiptPath: det.Receipt,
		ReceiptBody: receiptBody(filepath.Base(det.exe), version, receiptInstalledBy(det.Receipt, req.platform())),
		Version:     version,
		ResultPath:  filepath.Join(dir, "result.json"),
	}
	logPath, err := spawnHandoff(ctx, req, helper, &handoff)
	if err != nil {
		_ = storepath.Remove(helper)
		return Response{}, &core.RefusalError{Code: codeUpgradeFailed, Message: core.Msgf(
			"cannot start the upgrade helper: %s", err.Error())}
	}
	return Response{
		Channel:      ChannelInstaller,
		Action:       ActionSelfReplace,
		Version:      version,
		Target:       det.exe,
		SHA256:       result.SHA256,
		Handoff:      true,
		HelperResult: handoff.ResultPath,
		HelperLog:    logPath,
	}, nil
}

const helperImageSuffix = ".new"

func defaultSmoke(ctx context.Context, path, version string) error {
	cmd := exec.CommandContext(ctx, path, "--version")
	cmd.WaitDelay = commandWaitDelay
	if err := childenv.Apply(cmd); err != nil {
		return jq.Sealed("run "+path+" --version", err)
	}
	out, err := cmd.Output()
	if err != nil {
		return jq.Sealed("run "+path+" --version", err)
	}
	if got := strings.TrimSpace(string(out)); got != version {
		return jq.NewErrf("--version printed %q; want %q", got, version)
	}
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return jq.Sealed("open "+src, err)
	}
	defer func() { _ = in.Close() }() // read-only source; the copy error rules
	info, err := in.Stat()
	if err != nil {
		return jq.Sealed("stat "+src, err)
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, info.Mode().Perm())
	if err != nil {
		return jq.Sealed("create "+dst, err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close() // copy error rules
		return jq.Sealed("copy "+dst, err)
	}
	if err := out.Sync(); err != nil {
		_ = out.Close() // sync error rules
		return jq.Sealed("sync "+dst, err)
	}
	if err := out.Close(); err != nil {
		return jq.Sealed("close "+dst, err)
	}
	return nil
}
