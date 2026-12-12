package fetchcore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/controls"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/hunks"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/noblock"
	"github.com/stainless-code/verdict/internal/readcommon"
)

type runConfig struct {
	resolved   *config.Resolved
	inputs     *config.Inputs
	base       *config.BaseConfig
	personal   *config.PersonalSettings
	repo       *core.Config
	root       string
	baseSHA    string
	raw        []byte
	envWarns   []string
	envPartial config.Partial
	trusted    bool
	optional   bool
}

func resolvePhaseOne(env map[string]string, settingsPath string, chunkFlag bool) (*runConfig, *core.RefusalError) {
	rc := &runConfig{}
	personal, ref := loadPersonalLayer(settingsPath)
	if ref != nil {
		return nil, ref
	}
	rc.personal = personal
	partial, warns, ref := config.ParseEnv(env)
	if ref != nil {
		return nil, ref
	}
	rc.envPartial = partial
	rc.envWarns = warns
	resolved, ref := config.Resolve(&config.Inputs{
		Personal: personal,
		Env:      partial,
		Flags:    flagPartial(chunkFlag),
	})
	if ref != nil {
		return nil, ref
	}
	rc.resolved = resolved
	return rc, nil
}

func flagPartial(chunkFlag bool) config.Partial {
	var out config.Partial
	if chunkFlag {
		chunk := true
		out.Chunk = &chunk
	}
	return out
}

func loadPersonalLayer(settingsPath string) (*config.PersonalSettings, *core.RefusalError) {
	if settingsPath == "" {
		return &config.PersonalSettings{}, nil
	}
	settings, ref := config.LoadPersonal(settingsPath)
	if ref != nil {
		return nil, ref
	}
	return settings, nil
}

func (rc *runConfig) resolvePhaseTwo(
	ctx context.Context, cmd Commander, repo, baseSHA string,
	chunkFlag bool, files []config.FileInput, settingsPath string,
) *core.RefusalError {
	rc.baseSHA = baseSHA
	base, ref := rc.readBase(ctx, cmd, repo, baseSHA)
	if ref != nil {
		return ref
	}
	rc.base = base
	cfg, ref := config.ParseBase(base)
	if ref != nil {
		return ref
	}
	rc.repo = cfg
	if base.Present {
		rc.raw = base.Raw
		rc.trusted = true
	}
	in := &config.Inputs{
		Repo:         cfg,
		Personal:     rc.personal,
		BaseSHA:      baseSHA,
		SettingsPath: settingsPath,
		Files:        files,
		Flags:        flagPartial(chunkFlag),
		Env:          rc.envPartial,
	}
	resolved, rref := config.Resolve(in)
	if rref != nil {
		return rref
	}
	rc.inputs, rc.resolved = in, resolved
	return nil
}

func (rc *runConfig) resolveLocalPhaseTwo(
	ctx context.Context, cmd Commander, baseSHA string, chunkFlag bool,
	files []config.FileInput, settingsPath string,
) *core.RefusalError {
	rc.baseSHA = baseSHA
	cfg, ref := rc.readBasePolicy(ctx, cmd, baseSHA)
	if ref != nil {
		return ref
	}
	in := &config.Inputs{
		Repo:         cfg,
		Personal:     rc.personal,
		BaseSHA:      baseSHA,
		SettingsPath: settingsPath,
		Files:        files,
		Flags:        flagPartial(chunkFlag),
		Env:          rc.envPartial,
	}
	resolved, rref := config.Resolve(in)
	if rref != nil {
		return rref
	}
	rc.inputs, rc.resolved = in, resolved
	return nil
}

func (rc *runConfig) readBase(ctx context.Context, cmd Commander, repo, baseSHA string) (*config.BaseConfig, *core.RefusalError) {
	if rc.optional {
		return config.ReadBaseOptional(ctx, cmd, repo, rc.root, baseSHA)
	}
	return config.ReadBase(ctx, cmd, repo, rc.root, baseSHA)
}

func (rc *runConfig) readBasePolicy(ctx context.Context, cmd Commander, baseSHA string) (*core.Config, *core.RefusalError) {
	if baseSHA == "" {
		return nil, nil
	}
	base, ref := rc.readBase(ctx, cmd, "", baseSHA)
	if ref != nil {
		return nil, ref
	}
	rc.base = base
	cfg, ref := config.ParseBase(base)
	if ref != nil {
		return nil, ref
	}
	rc.repo = cfg
	if base.Present {
		rc.raw = base.Raw
		rc.trusted = true
	}
	return cfg, nil
}

func diffInputs(dir string) []config.FileInput {
	raw := readOptional(dir + suffixFullDiff)
	files := diffHunkFiles(raw)
	slices.Sort(files)
	out := make([]config.FileInput, 0, len(files))
	for _, path := range dedupeSorted(files) {
		out = append(out, config.FileInput{Path: path})
	}
	return withRenames(dir, out)
}

func fileInputs(dir string) []config.FileInput {
	raw, err := noblock.ReadFile(dir + "/.difffiles")
	if err != nil {
		return nil
	}
	var out []config.FileInput
	for line := range strings.SplitSeq(string(raw), "\n") {
		path := strings.TrimSpace(line)
		if path == "" {
			continue
		}
		out = append(out, config.FileInput{Path: path})
	}
	return withRenames(dir, out)
}

func withRenames(dir string, files []config.FileInput) []config.FileInput {
	renames := renameMap(dir)
	if len(renames) == 0 {
		return files
	}
	for i, file := range files {
		if old, ok := renames[file.Path]; ok {
			files[i].OldPath = old
		}
	}
	return files
}

func renameMap(dir string) map[string]string {
	renames := map[string]string{}
	raw, err := noblock.ReadFile(dir + suffixPRJSON)
	if err != nil {
		return renames
	}
	doc, err := jq.Decode(raw)
	if err != nil {
		return renames
	}
	m, ok := jq.AsMap(doc)
	if !ok {
		return renames
	}
	for _, entry := range jq.Elements(m["files"]) {
		if name, prev, ok := renameOf(entry); ok {
			renames[name] = prev
		}
	}
	return renames
}

func renameOf(entry any) (name, prev string, ok bool) {
	em, ok := jq.AsMap(entry)
	if !ok {
		return "", "", false
	}
	name, ok = em["filename"].(string)
	if !ok || name == "" {
		return "", "", false
	}
	prev, ok = em["previous_filename"].(string)
	if !ok || prev == "" || prev == name {
		return "", "", false
	}
	return name, prev, true
}

func (rc *runConfig) persistRunBundle(snap *controls.Snapshot, dir, name, capturedAt string) *core.RefusalError {
	if rc.resolved == nil || rc.inputs == nil {
		return nil
	}
	evidence := config.Capture(rc.inputs, rc.resolved, rc.raw, capturedAt)
	rawHash, filteredHash, ref := diffHashes(dir, rc.resolved.Privacy.Exclusions)
	if ref != nil {
		return ref
	}
	evidence.PatchSHA256, evidence.FilteredPatchSHA256 = rawHash, filteredHash
	rs := &config.RunState{
		Name:         name,
		BaseSHA:      rc.baseSHA,
		Trusted:      rc.trusted,
		CapturedAt:   capturedAt,
		ConfigSHA256: evidence.ConfigSHA256,
		Evidence:     evidence,
		Resolved:     rc.resolved,
		Root:         config.RootSet(rc.inputs.Repo, rc.baseSHA),
		Inventory:    config.InventoryHashes(snap),
	}
	if serr := config.WriteRunState(dir, rs); serr != nil {
		if ref := serr.Refusal(); ref != nil {
			return ref
		}
		return &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf("could not write run state: %v", serr)}
	}
	return nil
}

func diffHashes(dir string, exclusions []string) (raw, filtered string, ref *core.RefusalError) {
	body, err := noblock.ReadFile(dir + suffixFullDiff)
	if errors.Is(err, fs.ErrNotExist) {
		return "", "", nil
	}
	if err != nil {
		return "", "", &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf(
			"cannot read %s%s: %v — refusing to record unbound diff hashes", dir, suffixFullDiff, err)}
	}
	filteredBytes, _, fref := filterDiffChecked(body, exclusions)
	if fref != nil {
		return "", "", fref
	}
	return sha256HexBytes(body), sha256HexBytes(filteredBytes), nil
}

func sha256HexBytes(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func ensureBundleState(root string) *core.RefusalError {
	layout := config.NewLayout(root)
	if serr := layout.EnsureStateIgnore(); serr != nil {
		return stateRefusal(serr, "state directory")
	}
	if serr := layout.EnsureStateDir(); serr != nil {
		return stateRefusal(serr, "state directory")
	}
	return nil
}

type stateFailure interface {
	error
	Refusal() *core.RefusalError
}

func stateRefusal(serr stateFailure, what string) *core.RefusalError {
	if ref := serr.Refusal(); ref != nil {
		return ref
	}
	return &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf("could not prepare %s: %v", what, serr)}
}

func refuseSymlinkedBundleDir(root, dir string) *core.RefusalError {
	if serr := config.NewLayout(root).RefuseBundleSymlink(filepath.Base(dir)); serr != nil {
		return stateRefusal(serr, dir)
	}
	return nil
}

func ensureBundleDir(root, dir string) *core.RefusalError {
	if serr := config.NewLayout(root).EnsureBundleDir(filepath.Base(dir)); serr != nil {
		return stateRefusal(serr, dir)
	}
	return nil
}

func budgetRefusal(err error) *core.RefusalError {
	if ref, ok := errors.AsType[*core.RefusalError](err); ok {
		return ref
	}
	return &core.RefusalError{Code: CodeFetchFailed, Message: core.Msgf("spend gate failed: %v", err)}
}

func finalizeRemoteRun(ctx context.Context, ctx2 *fetchRunCtx, req *Request, f *Flags) *core.RefusalError {
	rc := ctx2.runCfg
	if rc == nil {
		return nil
	}
	dir := ctx2.dir
	baseSHA := readcommon.PrField(dir, keyBaseSHA)
	if ref := rc.resolvePhaseTwo(
		ctx, ctx2.runner.commander, req.Repo, baseSHA, f.ChunkFlag, fileInputs(dir), req.SettingsPath,
	); ref != nil {
		return ref
	}
	ctx2.runner.privacy = rc.resolved.Privacy
	return rc.persistRunBundle(ctx2.runner.controls, dir, req.Pr, core.NowUTC(ctx2.runner.Now()))
}

func finalizeLocalRun(
	ctx context.Context, ctx2 *fetchRunCtx, req *LocalRequest,
	f *LocalFlags, baseSHA, listed string,
) *core.RefusalError {
	rc := ctx2.runCfg
	if rc == nil {
		return nil
	}
	if ref := rc.resolveLocalPhaseTwo(
		ctx, ctx2.runner.commander, baseSHA, f.ChunkFlag, listedInputs(ctx2.dir, listed), req.SettingsPath,
	); ref != nil {
		return ref
	}
	ctx2.runner.privacy = rc.resolved.Privacy
	name := "local-" + localSlug(req.Pr)
	return rc.persistRunBundle(ctx2.runner.controls, ctx2.dir, name, core.NowUTC(ctx2.runner.Now()))
}

func listedInputs(dir, listed string) []config.FileInput {
	paths := listedPaths(listed)
	previous, folded := localRenames(dir, paths)
	out := make([]config.FileInput, 0, len(paths))
	for _, path := range paths {
		if folded[path] {
			continue
		}
		out = append(out, config.FileInput{Path: path, OldPath: previous[path]})
	}
	return out
}

func listedPaths(listed string) []string {
	var out []string
	for line := range strings.SplitSeq(listed, "\n") {
		if path := strings.TrimSpace(line); path != "" {
			out = append(out, path)
		}
	}
	return out
}

func localRenames(dir string, listed []string) (previous map[string]string, folded map[string]bool) {
	sections := hunks.Files(readOptional(dir + suffixFullDiff))
	if len(sections) == 0 {
		return nil, nil
	}
	members := make(map[string]bool, len(listed))
	for _, path := range listed {
		members[path] = true
	}
	previous = make(map[string]string, len(sections))
	folded = make(map[string]bool, len(sections))
	for i := range sections {
		oldPath, newPath := sections[i].OldPath, sections[i].Path
		if oldPath == "" || newPath == "" || oldPath == newPath || !members[oldPath] || !members[newPath] {
			continue
		}
		previous[newPath] = oldPath
		folded[oldPath] = true
	}
	for newPath := range previous {
		delete(folded, newPath)
	}
	return previous, folded
}

func writeTailReceipt(ctx context.Context, ctx2 *fetchRunCtx, budget *budgetState) *core.RefusalError {
	if budget == nil {
		return nil
	}
	return writeBudgetReceipt(ctx, ctx2.runner, budget, ctx2.dir, core.NowUTC(ctx2.runner.Now()))
}
