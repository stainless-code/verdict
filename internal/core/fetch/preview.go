package fetchcore

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/controls"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/budget"
	"github.com/stainless-code/verdict/internal/diagram"
	"github.com/stainless-code/verdict/internal/hunks"
	"github.com/stainless-code/verdict/internal/overrides"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/storepath"
)

const previewScratchPrefix = "verdict-preview-"

func (c *fetchRunCtx) cleanScratch() {
	if c.scratch == "" {
		return
	}
	_ = storepath.RemoveAll(c.scratch)
}

func (c *fetchRunCtx) claimBundleDir(root, dir string) *core.RefusalError {
	created, serr := config.NewLayout(root).CreateBundleDir(filepath.Base(dir))
	if serr != nil {
		return stateRefusal(serr, dir)
	}
	c.dir, c.bundleRoot, c.createdDir = dir, root, created
	if c.open == nil {
		return nil
	}
	return c.open()
}

func (c *fetchRunCtx) discardCreatedBundle() string {
	if !c.createdDir || c.preview || c.dir == "" {
		return ""
	}
	if serr := config.NewLayout(c.bundleRoot).RemoveBundleDir(filepath.Base(c.dir)); serr != nil {
		return core.Msgf("could not remove the refused run's bundle %s: %s", c.dir, serr.Error())
	}
	return ""
}

func (st *state) discardRefused(ctx2 *fetchRunCtx, err error) error {
	ctx2.closeRound()
	msg := ctx2.discardCreatedBundle()
	if msg == "" {
		return err
	}
	ctx2.runner.Warn(msg)
	if ref, ok := errors.AsType[*core.RefusalError](err); ok {
		ref.Warnings = st.warnings
	}
	return err
}

func (c *fetchRunCtx) previewStage() (string, *core.RefusalError) {
	if !c.preview {
		return "", nil
	}
	if c.scratch != "" {
		return c.scratch, nil
	}
	scratch, ref := previewScratch()
	if ref != nil {
		return "", ref
	}
	c.scratch = scratch
	return scratch, nil
}

func previewScratch() (string, *core.RefusalError) {
	dir, err := os.MkdirTemp("", previewScratchPrefix)
	if err != nil {
		return "", &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf(
			"preview could not create its scratch directory: %v", err)}
	}
	// macOS ships a TMPDIR under a symlinked /var, which confined reads reject.
	resolved, rerr := filepath.EvalSymlinks(dir)
	if rerr != nil {
		_ = storepath.RemoveAll(dir)
		return "", &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf(
			"preview could not resolve its scratch directory: %v", rerr)}
	}
	return resolved, nil
}

func buildPreview(ctx2 *fetchRunCtx, filtered string, receipt *ExcludedFile) *core.PreviewData {
	included, files := reviewedRows(filtered)
	excluded := receipt.Excluded
	if excluded == nil {
		excluded = []ExcludedPath{}
	}
	decision := budget.Classify(previewInputs(ctx2, files, len(filtered)))
	return &core.PreviewData{
		SchemaVersion: previewSchemaVersion,
		Included:      included,
		Excluded:      excluded,
		IncludedBytes: len(filtered),
		ExcludedBytes: receipt.ExcludedBytes,
		Files:         len(included),
		Budget: core.PreviewBudget{
			Tier:       decision.Tier,
			Reasons:    decision.Reasons,
			Finders:    decision.Finders,
			CrossCheck: budget.CrossForCount(decision.Finders),
		},
	}
}

func reviewedRows(filtered string) ([]core.PreviewFile, []budget.File) {
	sections := hunks.Files(filtered)
	included := make([]core.PreviewFile, 0, len(sections))
	files := make([]budget.File, 0, len(sections))
	at := make(map[string]int, len(sections))
	for i := range sections {
		f := &sections[i]
		if f.Path == "" {
			continue
		}
		if seen, dup := at[f.Path]; dup {
			included[seen].Bytes += int(f.Size)
			continue
		}
		role := readcommon.PathRole(f.Path)
		at[f.Path] = len(included)
		included = append(included, core.PreviewFile{Path: f.Path, Role: role, Bytes: int(f.Size)})
		files = append(files, budget.File{Path: f.Path, PreviousPath: f.PreviousPath, Role: role})
	}
	return included, files
}

const previewSchemaVersion = "1"

func previewInputs(ctx2 *fetchRunCtx, files []budget.File, diffBytes int) *budget.Inputs {
	maxFiles, maxBytes := diagram.Thresholds(overrides.At(filepath.Join(ctx2.dir, controls.DirName, "overrides")))
	globs := budget.BuiltinSensitive()
	if ctx2.runCfg != nil && ctx2.runCfg.resolved != nil {
		globs = append(globs, ctx2.runCfg.resolved.Defaults.Values.SensitivePaths...)
	}
	return &budget.Inputs{
		Files: files, FileCount: len(files), DiffBytes: diffBytes,
		MaxFiles: maxFiles, MaxBytes: maxBytes, Sensitive: globs,
	}
}

func previewEstimate(ctx2 *fetchRunCtx) error {
	var resolved *config.Resolved
	if ctx2.runCfg != nil {
		resolved = ctx2.runCfg.resolved
	}
	st := resolveBudget(ctx2.runner, resolved)
	if err := costEstimate(ctx2.runner, &st, resolved); err != nil {
		return err
	}
	var tier any
	if st.estTier != "" {
		tier = st.estTier
	}
	ctx2.previewData.Estimate = estimateObject(&st, tier)
	return nil
}

func previewResponse(ctx2 *fetchRunCtx, warnings []string, repo, pr, at string) *Response {
	return &Response{
		Repo:     repo,
		Pr:       pr,
		At:       at,
		Warnings: warnings,
		Data:     &core.FetchData{Preview: ctx2.previewData},
	}
}
