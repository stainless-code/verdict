package run

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	panelcore "github.com/stainless-code/verdict/internal/core/panel"
	"github.com/stainless-code/verdict/internal/core/repair"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/storepath"
)

func (st *state) launchSelected(ctx context.Context, args *launchArgs, rounds int) (*core.RunResponse, *core.RefusalError) {
	if st.twoFinders && resumeArguments(&args.def, st.req.PassThrough) {
		return nil, st.refuse(codeBadFlags, "two finders require fresh processes — remove session-resume options")
	}
	if ref := st.reuseRefusal(); ref != nil {
		return nil, ref
	}
	release, ref := st.holdReview(ctx, args)
	if ref != nil {
		return nil, ref
	}
	defer release()
	if ref := st.refuseMovedState(ctx, args.target.evidence); ref != nil {
		return nil, ref
	}
	if ref := st.maybeSupersede(args); ref != nil {
		return nil, ref
	}
	defer st.warnMovedState(ctx, args.target.evidence)
	st.warnOwnFormat(&args.def)
	if st.twoFinders {
		return st.coordinate(ctx, args, rounds)
	}
	return st.invoke(ctx, args, rounds)
}

func (st *state) maybeSupersede(args *launchArgs) *core.RefusalError {
	if st.req.Print || st.drainDigest != "" || st.req.Resume {
		return nil
	}
	return st.supersede(args.target.evidence)
}

func (st *state) supersede(dir string) *core.RefusalError {
	if !panelcore.CheckExecution(dir, nil).Active {
		return st.retireInactive(dir)
	}
	captured, ref := readFinderCapture(dir)
	if ref != nil {
		return ref
	}
	if captured == nil {
		return retirementRefusal(supersededDir, damagedCapture())
	}
	if refetchCapture(captured) {
		return st.retireRefetchedCapture(dir, captured)
	}
	location, ref := retirementLocation(captured, dir)
	if ref != nil {
		return ref
	}
	count, source, ref := st.finderPolicy(captured)
	if ref != nil {
		return ref
	}
	captured.Execution = nil
	captured.Finders, captured.FinderSource, captured.Superseded = count, source, location
	if err := config.WriteRunState(dir, captured); err != nil {
		return retirementRefusal(location, err)
	}
	return nil
}

func (st *state) retireInactive(dir string) *core.RefusalError {
	if ref := retireInactivePhases(dir); ref != nil || st.twoFinders {
		return ref
	}
	return st.captureOneFinder(dir)
}

func (st *state) captureOneFinder(dir string) *core.RefusalError {
	captured, unreadable := readFinderCapture(dir)
	if unreadable != nil {
		captured = nil
	}
	if captured == nil || captured.Finders == 1 {
		return nil
	}
	_, source, ref := st.finderPolicy(captured)
	if ref != nil {
		return ref
	}
	captured.Finders, captured.FinderSource = 1, source
	if err := config.WriteRunState(dir, captured); err != nil {
		return &core.RefusalError{Code: codeRecordFailed, Message: core.Msgf("capture finder count: %v", err)}
	}
	return nil
}

var executionArtifacts = []string{
	"x-finder-1", "x-finder-2", "x-cross-1", "x-cross-2", verificationDir,
	"review.json", readcommon.UnfinishedFile, "cost.json", "launcher.json",
}

var phaseArtifacts = []string{"x-finder-1", "x-finder-2", "x-cross-1", "x-cross-2", verificationDir}

func refetchCapture(captured *config.RunState) bool {
	return captured.Execution == nil && captured.Finders == 0 && captured.Superseded == ""
}

func (st *state) retireRefetchedCapture(dir string, captured *config.RunState) *core.RefusalError {
	count, source, ref := st.finderPolicy(captured)
	if ref != nil {
		return ref
	}
	location, err := retireArtifacts(dir)
	if err != nil {
		return retirementRefusal(location, err)
	}
	captured.Finders, captured.FinderSource, captured.Superseded = count, source, location
	if err := config.WriteRunState(dir, captured); err != nil {
		return retirementRefusal(location, err)
	}
	return nil
}

func retireInactivePhases(dir string) *core.RefusalError {
	stale, err := stalePhaseArtifacts(dir)
	if err != nil {
		return &core.RefusalError{Code: codeRecordFailed, Message: core.Msgf(
			"cannot inspect the bundle's phase directories: %v; no agent launched", err)}
	}
	if !stale {
		return nil
	}
	location, err := retireArtifacts(dir)
	if err != nil {
		return retirementRefusal(location, err)
	}
	return nil
}

func stalePhaseArtifacts(dir string) (bool, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return false, jq.Sealed("open bundle root", err)
	}
	defer func() { _ = root.Close() }()
	for _, name := range phaseArtifacts {
		_, err := root.Lstat(name)
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return false, jq.Sealed("inspect phase directory "+name, err)
		}
	}
	return false, nil
}

func retirementLocation(captured *config.RunState, dir string) (string, *core.RefusalError) {
	if captured.Execution != nil {
		location, err := retireArtifacts(dir)
		if err != nil {
			return location, retirementRefusal(location, err)
		}
		return location, nil
	}
	if !retiredCapture(captured, dir) {
		return "", retirementRefusal(supersededDir, damagedCapture())
	}
	return captured.Superseded, nil
}

func damagedCapture() error {
	return jq.NewErrf("automatic artifacts have no captured execution; restore run.json")
}

const supersededDir = "x-superseded"

func retiredCapture(captured *config.RunState, dir string) bool {
	if captured.Superseded == "" {
		return false
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return false
	}
	for _, name := range executionArtifacts {
		if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, fs.ErrNotExist) {
			return false
		}
	}
	return true
}

func retirementRefusal(location string, err error) *core.RefusalError {
	return &core.RefusalError{Code: codeRecordFailed, Message: core.Msgf(
		"previous execution could not be retired: %v; restore bundle paths from %s, then re-run; no agent launched", err, location)}
}

const retirementDirMode = 0o700

func retireArtifacts(dir string) (string, error) {
	location := filepath.Join(supersededDir, repair.Nonce())
	staging := location + ".retiring"
	root, err := storepath.OpenRoot(dir)
	if err != nil {
		return staging, jq.NewErrf("open retirement root: %v", err)
	}
	defer func() { _ = root.Close() }()
	if err := root.MkdirAll(staging, retirementDirMode); err != nil {
		return staging, jq.NewErrf("create retirement location: %v", err)
	}
	if err := moveExecutionArtifacts(root, staging); err != nil {
		return staging, err
	}
	if err := syncRetirement(root, staging); err != nil {
		return staging, err
	}
	if err := root.Rename(staging, location); err != nil {
		return staging, jq.NewErrf("publish retirement: %v", err)
	}
	return location, syncRetirement(root, supersededDir)
}

func moveExecutionArtifacts(root *os.Root, staging string) error {
	for _, name := range executionArtifacts {
		if err := root.Rename(name, filepath.Join(staging, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return jq.NewErrf("retire %s: %v", name, err)
		}
	}
	return nil
}

func syncRetirement(root *os.Root, path string) error {
	if runtime.GOOS == goosWindows {
		return nil
	}
	file, err := root.Open(path)
	if err != nil {
		return jq.NewErrf("open retirement directory: %v", err)
	}
	defer func() { _ = file.Close() }()
	if err := file.Sync(); err != nil {
		return jq.NewErrf("sync retirement directory: %v", err)
	}
	return nil
}
