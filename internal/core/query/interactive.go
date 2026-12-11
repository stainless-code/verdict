package query

import (
	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
)

// RootByID resolves one route root id to its absolute served path.
func (l *Layer) RootByID(id string) (string, bool) {
	root, ok := l.rootByID(id)
	if !ok {
		return "", false
	}
	return root.Path, true
}

// ResolveBundle maps a route root id and bundle name onto their served
// paths: the root must be one this process serves, and the bundle resolves
// through the same confinement as a read — the shared bundle-name guard,
// the discovered set, and the sibling check.
func (l *Layer) ResolveBundle(rootID, bundle string) (string, string, error) {
	root, ok := l.rootByID(rootID)
	if !ok {
		return "", "", ErrNotFound
	}
	dir, found, ref := l.resolve(root, bundle)
	if ref != nil {
		return "", "", ref
	}
	if !found {
		return "", "", ErrNotFound
	}
	if !insideRoot(root.Path, dir) {
		return "", "", &core.RefusalError{
			Code: config.CodeBadConfig,
			Message: core.Msgf("%s: bundle %q resolves outside this served root "+
				"— refusing to write through it", l.verb, bundle),
		}
	}
	if serr := config.NewLayout(root.Path).RefuseBundleSymlink(bundle); serr != nil {
		return "", "", &core.RefusalError{
			Code:    config.CodeBadConfig,
			Message: core.Msgf("%s: bundle %q cannot be written: %v", l.verb, bundle, serr),
		}
	}
	return root.Path, dir, nil
}

// Invalidate drops every cached composed view: a write just moved the
// stores the views were composed from.
func (l *Layer) Invalidate() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cache = map[cacheKey]entry{}
}
