package contenttree

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/gitcmd"
	"github.com/stainless-code/verdict/internal/jq"
)

const (
	attrFilter   = "filter"
	attrIdent    = "ident"
	attrEncoding = "working-tree-encoding"
	attrText     = "text"
	attrSet      = "set"
	attrUnset    = "unset"
	attrNone     = "unspecified"
	attrFields   = 3
)

type pathAttrs struct {
	filter  string
	expands bool
	raw     bool // git keeps every line ending
}

func (g Git) attributes(ctx context.Context, paths []string) (map[string]pathAttrs, error) {
	if len(paths) == 0 {
		return map[string]pathAttrs{}, nil
	}
	cmd := g.command("", "check-attr", flagZ, "--stdin", attrFilter, attrIdent, attrEncoding, attrText)
	cmd.Stdin = strings.NewReader(strings.Join(paths, nul) + nul)
	cmd.OutputCap = listCap
	res, err := g.check(ctx, cmd)
	if err != nil {
		return nil, err
	}
	fields := splitNUL(res.Stdout)
	if len(fields)%attrFields != 0 {
		return nil, jq.NewErrf("git check-attr printed %d fields, not records of %d", len(fields), attrFields)
	}
	attrs := make(map[string]pathAttrs, len(paths))
	for i := 0; i < len(fields); i += attrFields {
		attrs[fields[i]] = withAttr(attrs[fields[i]], fields[i+1], fields[i+2])
	}
	return attrs, nil
}

func withAttr(a pathAttrs, name, value string) pathAttrs {
	switch name {
	case attrFilter:
		a.filter = value
	case attrText:
		a.raw = value == attrUnset
	case attrIdent:
		a.expands = a.expands || value == attrSet
	case attrEncoding:
		a.expands = a.expands || !slices.Contains([]string{attrNone, attrUnset, attrSet}, value)
	}
	return a
}

func expanding(attrs map[string]pathAttrs) []string {
	var out []string
	for _, path := range slices.Sorted(maps.Keys(attrs)) {
		if attrs[path].expands {
			out = append(out, path)
		}
	}
	return out
}

func (g Git) expand(ctx context.Context, b *hashBatch, clean map[string]string, expanded []string, copyTo string) error {
	if len(expanded) == 0 {
		return nil
	}
	listing, err := g.filterListing(ctx)
	if err != nil {
		return err
	}
	index, cleanup, err := tempIndex()
	if err != nil {
		return err
	}
	defer cleanup()
	var records, paths bytes.Buffer
	for i, file := range b.files {
		if path := b.entries[i].path; slices.Contains(expanded, path) {
			fmt.Fprintf(&records, recordFmt, b.modes[file][0], clean[path], path)
			paths.WriteString(path + nul)
		}
	}
	if err := g.writeIndex(ctx, index, records.Bytes()); err != nil {
		return err
	}
	prefix := "--prefix=" + filepath.ToSlash(copyTo) + "/"
	cmd := g.command(index, slices.Concat(gitcmd.FilterOptions(listing),
		[]string{"checkout-index", "--force", flagZ, "--stdin", prefix})...)
	cmd.Stdin = &paths
	_, err = g.check(ctx, cmd)
	return err
}

func (g Git) headBlobs(ctx context.Context, paths []string) (map[string]string, error) {
	asked := slices.DeleteFunc(slices.Clone(paths), func(p string) bool { return strings.ContainsAny(p, "\n\r") })
	if len(asked) == 0 {
		return map[string]string{}, nil
	}
	var names strings.Builder
	for _, p := range asked {
		names.WriteString("HEAD:" + p + "\n")
	}
	cmd := g.command("", "cat-file", "--batch-check=%(objectname)")
	cmd.Stdin = strings.NewReader(names.String())
	cmd.OutputCap = listCap
	res, err := g.check(ctx, cmd)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSuffix(res.Stdout, "\n"), "\n")
	if len(lines) != len(asked) {
		return nil, jq.NewErrf("git cat-file printed %d lines for %d paths", len(lines), len(asked))
	}
	out := make(map[string]string, len(asked))
	for i, p := range asked {
		if id, err := objectID("cat-file", lines[i]); err == nil {
			out[p] = id
		}
	}
	return out, nil
}
