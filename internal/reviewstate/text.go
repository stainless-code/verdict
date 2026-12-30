package reviewstate

import (
	"context"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/gitcmd"
	"github.com/stainless-code/verdict/internal/noblock"
)

// Reasons a reviewed file is in [State.Unshown].
const (
	// Binary is a file whose change git shows without its content.
	Binary = "binary"
	// Filtered is a file of which the diff shows what a git filter commits for it
	// alone, such as a git-lfs pointer.
	Filtered = "filtered"
)

const (
	// textCap is the largest file shown from disk in place of what a filter made
	// of it, and sniffed what git looks at to call a file binary.
	textCap     = 8 << 20
	sniffed     = 8000
	regularMode = "100"
	indexVar    = "GIT_INDEX_FILE="
	// https://github.com/git-lfs/git-lfs/blob/main/docs/spec.md
	lfsPointer = "version https://git-lfs.github.com/spec/"
)

// view is where git diff reads a change: two versions, in an environment.
type view struct {
	env      []string
	versions []string
}

// present shows the change of view v and records what of it nobody can read.
//
// What the review read is what git would commit, because later checks find
// that and nothing else. For a file with a filter it can be an id and a size
// alone, so the diff shows the file's text from disk instead. Where disk holds
// no text for it, the file is named in state.Unshown.
//
// disk is a throwaway index that holds the working tree. A staged review reads
// the files in it that git would commit as they are staged, and no others.
func (g Git) present(ctx context.Context, from Git, base string, sel *Selection, v view, state *State, disk []string) error {
	filtered, err := g.filtered(ctx, state.Reviewed, sel.Tree != "")
	if err != nil {
		return err
	}
	if len(filtered) > 0 && disk == nil {
		return g.withThrowaway(ctx, nil, func(disk []string) error {
			return g.presentFiltered(ctx, from, base, sel, v, state, disk, filtered)
		})
	}
	if len(filtered) > 0 {
		return g.presentFiltered(ctx, from, base, sel, v, state, disk, filtered)
	}
	return from.presentView(ctx, sel, v, state)
}

func (g Git) presentFiltered(
	ctx context.Context, from Git, base string, sel *Selection, v view, state *State, disk, filtered []string,
) error {
	held, err := g.entries(ctx, disk, optCached, base)
	if err != nil {
		return err
	}
	if err := g.sortFiltered(ctx, disk, state, held, filtered); err != nil {
		return err
	}
	if len(state.FromDisk) > 0 {
		if v, err = g.textView(ctx, base, sel.Tree, disk, state.FromDisk); err != nil {
			return err
		}
	}
	return from.presentView(ctx, sel, v, state)
}

// sortFiltered decides for each filtered file what the diff shows of it.
func (g Git) sortFiltered(ctx context.Context, disk []string, state *State, held Entries, filtered []string) error {
	for _, path := range filtered {
		how, err := g.readable(ctx, disk, path, state.Reviewed[path], held[path])
		if err != nil {
			return err
		}
		switch how {
		case textCommitted:
		case textOnDisk:
			state.FromDisk = append(state.FromDisk, path)
		case textNowhere:
			state.hide(path, Filtered)
		}
	}
	return nil
}

func (g Git) presentView(ctx context.Context, sel *Selection, v view, state *State) error {
	args := sel.diffArgs(v.versions...)
	if sel.Show != nil {
		if err := sel.Show(v.env, args); err != nil {
			return err
		}
	}
	raw, err := g.run(ctx, v.env, nil, slices.Concat([]string{"diff", "--numstat", optNUL, "--no-renames", everySubmodule}, args)...)
	if err != nil {
		return err
	}
	for record := range strings.SplitSeq(raw, nul) {
		if path, binary := strings.CutPrefix(record, "-\t-\t"); binary {
			state.hide(path, Binary)
		}
	}
	return nil
}

// filtered lists the reviewed files that an attribute gives a filter, for a
// staged review one of the attributes in the index.
func (g Git) filtered(ctx context.Context, reviewed Entries, staged bool) ([]string, error) {
	files := slices.DeleteFunc(slices.Sorted(maps.Keys(reviewed)), func(path string) bool {
		return !strings.HasPrefix(reviewed[path], regularMode)
	})
	if len(files) == 0 {
		return nil, nil
	}
	args := []string{"check-attr", optNUL, optStdin, "filter"}
	if staged {
		args = slices.Insert(args, 1, optCached)
	}
	raw, err := g.run(ctx, nil, nulled(files), args...)
	if err != nil {
		return nil, err
	}
	const fields = 3
	var out []string
	for field := range slices.Chunk(strings.Split(raw, nul), fields) {
		if len(field) == fields && !slices.Contains([]string{"unspecified", "unset", "set", ""}, field[fields-1]) {
			out = append(out, field[0])
		}
	}
	return out, nil
}

// Where the text of a filtered file can be read.
type whereText int

const (
	textCommitted whereText = iota
	textOnDisk
	textNowhere
)

// readable compares what git commits for path, the entry reviewed, with the
// file. held is what git would commit of the file as it is on disk.
func (g Git) readable(ctx context.Context, disk []string, path, reviewed, held string) (whereText, error) {
	if reviewed != held {
		return textNowhere, nil
	}
	_, id, _ := strings.Cut(reviewed, " ")
	committed, err := g.run(ctx, disk, nil, "cat-file", "blob", id)
	if err != nil {
		return textNowhere, err
	}
	file, err := g.readFile(path)
	switch {
	case err != nil:
		return textNowhere, nil //nolint:nilerr // a file that cannot be read is not shown, and the review says so
	case file.whole && file.text == committed, file.shownBy(committed):
		return textCommitted, nil
	case file.whole && !binary(file.text) && !strings.HasPrefix(file.text, lfsPointer):
		return textOnDisk, nil
	}
	return textNowhere, nil
}

// diskFile is a file up to textCap.
type diskFile struct {
	text  string
	size  int64
	whole bool
}

func (g Git) readFile(path string) (*diskFile, error) {
	file, err := noblock.OpenRegular(filepath.Join(g.Root, filepath.FromSlash(path)))
	if err != nil {
		return nil, err //nolint:wrapcheck // the caller only asks whether it worked
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return nil, err //nolint:wrapcheck // likewise
	}
	raw, err := io.ReadAll(io.LimitReader(file, textCap+1))
	return &diskFile{text: string(raw), size: info.Size(), whole: len(raw) <= textCap}, err //nolint:wrapcheck // likewise
}

// shownBy reports whether committed, which a filter made of the file, still
// tells a reader what the file holds: one that adds a line or drops an output
// does, and a pointer does not.
func (f *diskFile) shownBy(committed string) bool {
	const most, third = 2, 3
	if strings.HasPrefix(committed, lfsPointer) || binary(committed) {
		return false
	}
	if !f.whole || binary(f.text) {
		return int64(len(committed))*third >= f.size
	}
	lines, kept := textLines(f.text), 0
	in := textLines(committed)
	for line := range lines {
		if in[line] {
			kept++
		}
	}
	return kept*most >= len(lines)
}

func textLines(text string) map[string]bool {
	out := map[string]bool{}
	for line := range strings.Lines(text) {
		if line = strings.TrimSpace(line); line != "" {
			out[line] = true
		}
	}
	return out
}

func binary(text string) bool {
	return strings.IndexByte(text[:min(len(text), sniffed)], 0) >= 0
}

// textView is the change with the files in paths as they are on disk, over
// nothing, and everything else as in disk, or in tree when there is one.
func (g Git) textView(ctx context.Context, base, tree string, disk, paths []string) (view, error) {
	from := strings.TrimPrefix(disk[0], indexVar)
	env := slices.Concat([]string{indexVar + from + "-text"}, disk[1:])
	v := view{env: env, versions: []string{optCached, base}}
	if tree == "" {
		if err := copyIndex(from, from+"-text"); err != nil {
			return v, sealedCopy(err)
		}
	} else if _, err := g.run(ctx, env, nil, "read-tree", tree); err != nil {
		return v, err
	}
	var err error
	if v.versions[1], err = g.emptied(ctx, base, disk, paths); err != nil {
		return v, err
	}
	drivers, err := g.run(ctx, nil, nil, "config", optNUL, "--name-only", "--list")
	if err != nil {
		return v, err
	}
	_, err = g.run(ctx, env, nulled(paths), slices.Concat(gitcmd.FilterOptions(drivers), []string{
		"--literal-pathspecs", "add", "-f", "--renormalize", fromStdin, stdinNUL,
	})...)
	return v, err
}

// emptied is the tree base with no content in the files paths. The old
// version of a filtered file is as unreadable as the new one, and where it is
// binary git would show neither.
func (g Git) emptied(ctx context.Context, base string, disk, paths []string) (string, error) {
	env := slices.Concat([]string{disk[0] + "-base"}, disk[1:])
	if _, err := g.run(ctx, env, nil, "read-tree", base); err != nil {
		return "", err
	}
	blob, err := g.run(ctx, env, strings.NewReader(""), "hash-object", "-w", optStdin)
	if err != nil {
		return "", err
	}
	listed, err := g.run(ctx, env, nil, "ls-files", "--stage", optNUL)
	if err != nil {
		return "", err
	}
	if empty := emptyEntries(listed, strings.TrimSpace(blob), paths); len(empty) > 0 {
		if _, err := g.run(ctx, env, nulled(empty), "update-index", optNUL, "--index-info"); err != nil {
			return "", err
		}
	}
	tree, err := g.run(ctx, env, nil, "write-tree")
	return strings.TrimSpace(tree), err
}

// emptyEntries are the index entries of the files paths, with blob for content.
func emptyEntries(listed, blob string, paths []string) []string {
	const tab = "\t"
	var out []string
	for record := range strings.SplitSeq(listed, nul) {
		entry, path, _ := strings.Cut(record, tab)
		mode, _, _ := strings.Cut(entry, " ")
		if slices.Contains(paths, path) && strings.HasPrefix(mode, regularMode) {
			out = append(out, mode+" "+blob+tab+path)
		}
	}
	return out
}
