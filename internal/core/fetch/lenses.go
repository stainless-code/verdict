package fetchcore

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/controls"
	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/core/pack"
	"github.com/stainless-code/verdict/internal/storepath"
)

func resolveLensPacks(ctx2 *fetchRunCtx) *core.RefusalError {
	origins, warnings, ref := builtinPackOrigins(ctx2)
	if ref != nil {
		return ref
	}
	for _, warning := range warnings {
		ctx2.runner.Warn(warning)
	}
	org, ref := orgPackOrigins(ctx2)
	if ref != nil {
		return ref
	}
	repo, ref := repoPackOrigins(ctx2.runner.controls)
	if ref != nil {
		return ref
	}
	if ref := pack.CheckLock(ctx2.runner.controls); ref != nil {
		return ref
	}
	origins = append(origins, org...)
	origins = append(origins, repo...)
	set, ref := pack.Merge(origins)
	if ref != nil {
		return ref
	}
	ctx2.packs = set
	return nil
}

func builtinPackOrigins(ctx2 *fetchRunCtx) ([]pack.Origin, []string, *core.RefusalError) {
	if ctx2.runner.packFS == nil {
		return nil, nil, nil
	}
	origins, ref := pack.BuiltinOrigins(ctx2.runner.packFS)
	if ref != nil {
		return nil, nil, ref
	}
	var cfg *core.Config
	if ctx2.runCfg != nil {
		cfg = ctx2.runCfg.repo
	}
	toggled := pack.ApplyToggles(origins, pack.TogglesFromConfig(cfg))
	return toggled.Origins, toggled.Warnings, nil
}

func orgPackOrigins(ctx2 *fetchRunCtx) ([]pack.Origin, *core.RefusalError) {
	if ctx2.runCfg == nil || ctx2.runCfg.personal == nil {
		return nil, nil
	}
	root := ctx2.runCfg.root
	if root == "" {
		root = "."
	}
	out := make([]pack.Origin, 0, len(ctx2.runCfg.personal.Packs))
	for _, listed := range ctx2.runCfg.personal.Packs {
		origin, ref := orgPackOrigin(root, listed)
		if ref != nil {
			return nil, ref
		}
		out = append(out, origin)
	}
	return out, nil
}

func orgPackOrigin(root, listed string) (pack.Origin, *core.RefusalError) {
	if ref := pack.CheckOrgEntry(root, listed); ref != nil {
		return pack.Origin{}, ref
	}
	full := listed
	if !filepath.IsAbs(full) {
		full = filepath.Join(root, filepath.FromSlash(listed))
	}
	p, ref := pack.LoadDir(full)
	if ref != nil {
		return pack.Origin{}, ref
	}
	if p == nil {
		return pack.Origin{}, &core.RefusalError{
			Code:    pack.CodeBadPack,
			Message: core.Msgf("org pack path %q carries no %s", listed, pack.ManifestFile),
		}
	}
	return pack.Origin{Layer: pack.LayerOrg, Source: "dir:" + filepath.ToSlash(listed), Pack: p}, nil
}

func repoPackOrigins(snap *controls.Snapshot) ([]pack.Origin, *core.RefusalError) {
	if snap == nil {
		return nil, nil
	}
	names := snap.PackNames()
	out := make([]pack.Origin, 0, len(names))
	for _, name := range names {
		origin, ref := repoPackOrigin(snap, name)
		if ref != nil {
			return nil, ref
		}
		out = append(out, origin)
	}
	return out, nil
}

func repoPackOrigin(snap *controls.Snapshot, name string) (pack.Origin, *core.RefusalError) {
	p, ref := pack.LoadAt(snap.Dir, "packs/"+name)
	if ref != nil {
		return pack.Origin{}, ref
	}
	if p == nil {
		return pack.Origin{}, &core.RefusalError{
			Code:    pack.CodeBadPack,
			Message: core.Msgf("%s/%s carries no %s", pack.RepoPacksDir, name, pack.ManifestFile),
		}
	}
	return pack.Origin{Layer: pack.LayerRepo, Source: pack.RepoPacksDir + "/" + name, Pack: p}, nil
}

func writeLensBodies(ctx2 *fetchRunCtx, extra string) {
	path := ctx2.dir + suffixLensesTxt
	if ctx2.packs == nil || len(ctx2.packs.Lenses) == 0 {
		_ = storepath.Remove(path)
		return
	}
	files := recallFiles(ctx2.dir, withoutExcluded(ctx2, extra))
	note := ctx2.packs.NoteFor(files)
	if note == "" {
		_ = storepath.Remove(path)
		return
	}
	if err := atomic.WriteFile(path, []byte(note)); err != nil {
		ctx2.runner.Warn(fmt.Sprintf("lens pack skipped: could not write %s (%v)", path, err))
	}
}

func lensPlanFields(set *pack.Set, group *config.PlanGroup) string {
	if set == nil || len(set.Packs) == 0 {
		return ""
	}
	offered := set.Offered(group.Files)
	ids := make([]string, len(offered))
	for i := range offered {
		ids[i] = lensField(set, &offered[i])
	}
	return fmt.Sprintf(" lens_pack=%s lenses=[%s]",
		strings.Join(packIdentities(set), listSep), strings.Join(ids, listSep))
}

func lensField(set *pack.Set, lens *pack.Lens) string {
	if len(set.Packs) == 1 {
		return lens.ID + ":" + lens.Hash8
	}
	return lens.ID + "@" + lens.Pack + ":" + lens.Hash8
}

func packIdentities(set *pack.Set) []string {
	packs := make([]string, 0, len(set.Packs))
	for _, origin := range set.Packs {
		if origin.Pack != nil {
			packs = append(packs, origin.Pack.Name+"@"+origin.Pack.Version)
		}
	}
	return packs
}
