package run

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/exclude"
	"github.com/stainless-code/verdict/internal/hunks"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
	"github.com/stainless-code/verdict/internal/storepath"
)

const (
	rawDiffFile         = "full.raw.diff"
	fullDiffFile        = "full.diff"
	incrementalDiffFile = "incremental.diff"
	maxBundleDiff       = 1 << 30
	devNull             = "/dev/null"
)

// withheld keeps what the built-in secret rule covers out of the agent's copy.
// It works on the copy, so the review folder keeps the bytes that patch
// identity is computed from, and a folder that an older version fetched is
// covered too.
//
// names has the files that the change renamed to or from a name of the rule.
type withheld struct {
	names map[string]string
	rules []exclude.Rule
	left  maskedConfig
}

func newWithheld(bundle string) (*withheld, error) {
	w := &withheld{rules: exclude.Secrets(), names: map[string]string{}}
	shown := map[string]bool{}
	for _, name := range []string{fullDiffFile, rawDiffFile, incrementalDiffFile} {
		raw, err := bundleDiff(filepath.Join(bundle, name))
		if err != nil {
			return nil, jq.Sealed("look for secrets in "+name, err)
		}
		files := hunks.Files(raw)
		for i := range files {
			w.note(&files[i], shown, name == fullDiffFile)
		}
	}
	return w, nil
}

func bundleDiff(name string) (string, error) {
	if _, err := os.Lstat(name); errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	raw, err := readcommon.ReadConfined(name, maxBundleDiff)
	return string(raw), err
}

// note keeps the names of a section that is cut. A file that the review shows
// stays, whatever a cut section calls it.
func (w *withheld) note(f *hunks.File, shown map[string]bool, reviewed bool) {
	pattern, cut := w.section(f)
	for _, file := range f.Names() {
		switch {
		case cut && !shown[file] && file != devNull:
			w.names[file] = pattern
		case !cut && reviewed:
			shown[file] = true
		}
	}
}

func (w *withheld) section(f *hunks.File) (string, bool) {
	for _, name := range f.Names() {
		if pattern, ok := w.covers(name); ok {
			return pattern, true
		}
	}
	return "", false
}

func (w *withheld) covers(name string) (string, bool) {
	if pattern, ok := w.names[name]; ok {
		return pattern, true
	}
	return secretPattern(w.rules, name)
}

func secretPattern(rules []exclude.Rule, name string) (string, bool) {
	rule, drop := exclude.SecretRule(rules, name, "")
	return strings.TrimPrefix(rule.Pattern, "*/"), drop
}

// removeFrom takes the files out of the snapshot that every copy is made from.
func (w *withheld) removeFrom(tree string) (maskedConfig, error) {
	var left maskedConfig
	err := walkRel(tree, func(p, rel string, d fs.DirEntry) error {
		pattern, ok := w.covers(rel)
		if d.IsDir() || !ok {
			return nil
		}
		left.add(rel, pattern)
		return storepath.Remove(p)
	})
	if err != nil {
		return maskedConfig{}, jq.Sealed("leave the tree's secret files out", err)
	}
	return left, nil
}

// leaveOut goes by the rule alone: the names of a change are paths of the
// repository, and a file renamed to full.diff takes nothing out of the review
// folder.
func (w *withheld) leaveOut(rel, shown string, d fs.DirEntry) bool {
	pattern, ok := secretPattern(w.rules, rel)
	if ok = ok && !d.IsDir(); ok {
		w.left.add(shown, pattern)
	}
	return ok
}

// cleaner takes out of one file of the review folder what the copy must not
// hold; nil is a plain copy.
type cleaner func([]byte) ([]byte, error)

func (c cleaner) read(in io.Reader) ([]byte, error) {
	raw, err := io.ReadAll(in)
	if err != nil {
		return nil, err //nolint:wrapcheck // the caller names the file
	}
	return c(raw)
}

func (w *withheld) cleaner(rel string) cleaner {
	switch name := path.Base(rel); {
	case strings.HasSuffix(name, ".diff"), strings.HasSuffix(name, ".patch"):
		return func(raw []byte) ([]byte, error) { return []byte(w.cutDiff(string(raw))), nil }
	case name == "inline.json", name == "reviews.json":
		return w.cutComments
	}
	return nil
}

func (w *withheld) cutDiff(diff string) string {
	return hunks.Cut(diff, func(f *hunks.File, _ string) bool {
		_, cut := w.section(f)
		return cut
	})
}

// A host sends the lines a comment stands on with it, under a name of its own
// (diff_hunk, suggestions), so a comment on such a file goes as a whole;
// threads.json still has what people wrote.
func (w *withheld) cutComments(raw []byte) ([]byte, error) {
	docs, err := jq.DecodeSlurp(bytes.NewReader(raw))
	if err != nil {
		return nil, jq.Sealed("read the host's comments", err)
	}
	cut := false
	var out strings.Builder
	for _, doc := range docs {
		out.WriteString(jq.Pretty(w.keptComments(doc, &cut)))
	}
	if !cut {
		return raw, nil
	}
	return []byte(out.String()), nil
}

func (w *withheld) keptComments(v any, cut *bool) any {
	switch t := v.(type) {
	case []any:
		kept := slices.DeleteFunc(t, func(item any) bool { return w.onSecret("", item) })
		*cut = *cut || len(kept) < len(t)
		for i := range kept {
			kept[i] = w.keptComments(kept[i], cut)
		}
		return kept
	case map[string]any:
		for key, value := range t {
			t[key] = w.keptComments(value, cut)
		}
	}
	return v
}

// onSecret goes by every path that a comment names, at any depth but not in a
// list, which holds other comments.
func (w *withheld) onSecret(key string, v any) bool {
	switch t := v.(type) {
	case string:
		_, ok := w.covers(strings.TrimPrefix(t, slash))
		return ok && strings.Contains(strings.ToLower(key), "path")
	case map[string]any:
		return slices.ContainsFunc(slices.Collect(maps.Keys(t)), func(k string) bool { return w.onSecret(k, t[k]) })
	}
	return false
}

func withheldNote(argv, patterns []string) []string {
	if len(patterns) == 0 || len(argv) == 0 {
		return argv
	}
	noted := slices.Clone(argv)
	noted[len(noted)-1] += "\nYour copy leaves out files that may hold secrets (" + strings.Join(patterns, ", ") +
		"), under both names if one was renamed, and no diff shows their changes: toc.txt lists the changed ones. " +
		"Do not report them as missing.\n"
	return noted
}

func (st *state) warnWithheld(paths []string) {
	if len(paths) == 0 {
		return
	}
	msg := core.Msgf("the review snapshot leaves out %d file(s) that may hold secrets: %s — the agent gets neither "+
		"the files nor their changes", len(paths), capList(paths))
	if !slices.Contains(st.warnings, msg) {
		st.warn(msg)
	}
}
