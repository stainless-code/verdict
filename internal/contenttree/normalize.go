package contenttree

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/gitcmd"
	"github.com/stainless-code/verdict/internal/jq"
)

// Filtered is one filter driver the content's attributes select and the
// paths they select it for. verdict never runs a filter program, so these
// paths are named by their working-tree bytes (line endings cleaned), which
// may differ from what the configured filter would produce — for git-lfs,
// the real file where a commit holds its pointer — and a tree holding one
// matches only a commit that stores those same bytes.
type Filtered struct {
	Driver string
	Paths  []string
}

func (g Git) filterListing(ctx context.Context) (string, error) {
	res, err := g.exec(ctx, gitcmd.ListFilters...)
	switch {
	case err != nil:
		return "", err
	case res.ExitCode == 1 && res.Stdout == "":
		return "", nil
	case res.ExitCode != 0:
		return "", jq.NewErrf("git config exited %d: %s", res.ExitCode, reason(res))
	}
	return res.Stdout, nil
}

type staged struct {
	filtered []Filtered
	expanded []string
}

func (g Git) batchIDs(ctx context.Context, b *hashBatch, copyTo string) (map[string]string, staged, error) {
	if g.recheck != nil && !g.recheck.fresh {
		ids, err := g.exactIDs(ctx, b)
		return ids, staged{}, err
	}
	var raw map[string]string
	if copyTo != "" {
		var err error
		if raw, err = g.rawIDs(ctx, b); err != nil {
			return nil, staged{}, err
		}
	}
	clean, drivers, err := g.cleaned(ctx, b.index, b.entries)
	if err != nil {
		return nil, staged{}, err
	}
	ids, stale, changed := compareCleaned(b, clean, raw)
	if copyTo == "" {
		return ids, staged{}, nil
	}
	st, err := g.fillCopies(ctx, b, clean, stale, changed, drivers, copyTo)
	return ids, st, err
}

func (g Git) exactIDs(ctx context.Context, b *hashBatch) (map[string]string, error) {
	ids, err := g.rawIDs(ctx, b)
	if err != nil || len(g.recheck.reclean) == 0 {
		return ids, err
	}
	var files []entry
	keys := map[string]string{}
	for i, e := range b.entries {
		if slices.Contains(g.recheck.reclean, e.path) {
			files = append(files, e)
			keys[e.path] = b.files[i]
		}
	}
	clean, _, err := g.cleaned(ctx, b.index, files)
	for path, file := range keys {
		ids[file] = clean[path]
	}
	return ids, err
}

func (g Git) fillCopies(ctx context.Context, b *hashBatch, clean, stale, changed map[string]string,
	drivers []string, copyTo string,
) (staged, error) {
	if err := g.writeCleaned(ctx, stale); err != nil {
		return staged{}, err
	}
	paths := make([]string, len(b.entries))
	for i, e := range b.entries {
		paths[i] = e.path
	}
	attrs, err := g.attributes(ctx, paths)
	if err != nil {
		return staged{}, err
	}
	expanded := expanding(attrs)
	if err := g.expand(ctx, b, clean, expanded, copyTo); err != nil {
		return staged{}, err
	}
	filtered, err := g.filtered(ctx, attrs, changed, drivers)
	return staged{filtered: filtered, expanded: expanded}, err
}

func compareCleaned(b *hashBatch, clean, raw map[string]string) (ids, stale, changed map[string]string) {
	ids = make(map[string]string, len(b.files))
	stale, changed = map[string]string{}, map[string]string{}
	for i, file := range b.files {
		e := b.entries[i]
		ids[file] = clean[e.path]
		if raw != nil && ids[file] != raw[file] {
			stale[file] = ids[file]
		}
		if ids[file] != e.id {
			changed[e.path] = ids[file]
		}
	}
	return ids, stale, changed
}

func (g Git) cleaned(ctx context.Context, seed, files []entry) (ids map[string]string, drivers []string, err error) {
	listing, err := g.filterListing(ctx)
	if err != nil {
		return nil, nil, err
	}
	index, cleanup, err := tempIndex()
	if err != nil {
		return nil, nil, err
	}
	defer cleanup()
	if err := g.readd(ctx, index, seed, files, gitcmd.FilterOptions(listing)); err != nil {
		return nil, nil, err
	}
	list := g.command(index, cmdLsFiles, flagZ, "--stage")
	list.OutputCap = listCap
	res, err := g.check(ctx, list)
	if err != nil {
		return nil, nil, err
	}
	staged, err := parseStage(res.Stdout)
	if err != nil {
		return nil, nil, err
	}
	ids = make(map[string]string, len(staged))
	for _, e := range staged {
		ids[e.path] = e.id
	}
	return ids, gitcmd.FilterDrivers(listing), nil
}

func (g Git) readd(ctx context.Context, index string, seed, files []entry, filterOff []string) error {
	var records, paths bytes.Buffer
	for _, e := range seed {
		fmt.Fprintf(&records, recordFmt, e.mode, e.id, e.path)
	}
	for _, e := range files {
		paths.WriteString(e.path + nul)
	}
	if err := g.writeIndex(ctx, index, records.Bytes()); err != nil {
		return err
	}
	update := g.command(index, slices.Concat(filterOff, []string{"update-index", flagZ, "--stdin"})...)
	update.Stdin = &paths
	_, err := g.check(ctx, update)
	return err
}

func (g Git) filtered(ctx context.Context, attrs map[string]pathAttrs, changed map[string]string, drivers []string) ([]Filtered, error) {
	byDriver := map[string][]string{}
	for path := range changed {
		if driver := attrs[path].filter; slices.Contains(drivers, driver) {
			byDriver[driver] = append(byDriver[driver], path)
		}
	}
	if len(byDriver) == 0 {
		return nil, nil
	}
	head, err := g.headBlobs(ctx, slices.Concat(slices.Collect(maps.Values(byDriver))...))
	if err != nil {
		return nil, err
	}
	return unlikeHead(byDriver, changed, head), nil
}

func unlikeHead(byDriver map[string][]string, changed, head map[string]string) []Filtered {
	var out []Filtered
	for _, driver := range slices.Sorted(maps.Keys(byDriver)) {
		paths := slices.DeleteFunc(byDriver[driver], func(p string) bool { return head[p] == changed[p] })
		if len(paths) > 0 {
			slices.Sort(paths)
			out = append(out, Filtered{Driver: driver, Paths: paths})
		}
	}
	return out
}

const batchFields = 3

func (g Git) writeCleaned(ctx context.Context, want map[string]string) error {
	if len(want) == 0 {
		return nil
	}
	files := slices.Sorted(maps.Keys(want))
	var ids strings.Builder
	for _, f := range files {
		ids.WriteString(want[f] + "\n")
	}
	cmd := g.command("", "cat-file", "--batch")
	cmd.Stdin = strings.NewReader(ids.String())

	r, w := io.Pipe()
	ran := make(chan error, 1)
	go func() {
		res, err := g.stream(ctx, cmd, w)
		switch {
		case err != nil:
			err = jq.Sealed("git cat-file", err)
		case res.ExitCode != 0:
			err = jq.NewErrf("git cat-file exited %d: %s", res.ExitCode, reason(res))
		}
		_ = w.Close()
		ran <- err
	}()
	written := writeBatch(bufio.NewReader(r), files, want)
	_, _ = io.Copy(io.Discard, r) //nolint:errcheck // let git finish; its exit is read below
	if err := <-ran; err != nil {
		return err
	}
	return written
}

func writeBatch(out *bufio.Reader, files []string, want map[string]string) error {
	for _, f := range files {
		if err := writeRecord(out, f, want[f]); err != nil {
			return err
		}
	}
	return nil
}

func recordSize(out *bufio.Reader, id string) (int64, error) {
	header, err := out.ReadSlice('\n')
	fields := strings.Fields(string(header))
	if err != nil || len(fields) != batchFields || fields[0] != id || fields[1] != "blob" {
		return 0, jq.NewErrf("git cat-file printed %q for blob %s", truncate(strings.TrimSpace(string(header))), id)
	}
	size, err := strconv.ParseInt(fields[2], sizeBase, sizeBits)
	if err != nil || size < 0 {
		return 0, jq.NewErrf("git cat-file printed a malformed record for blob %s", id)
	}
	return size, nil
}

const (
	sizeBase = 10
	sizeBits = 64
)

func writeRecord(out *bufio.Reader, file, id string) error {
	size, err := recordSize(out, id)
	if err != nil {
		return err
	}
	to, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, filePerm)
	if err != nil {
		return jq.Sealed("write "+file, err)
	}
	_, copied := io.CopyN(to, out, size)
	if err := errors.Join(copied, to.Close()); err != nil {
		return jq.Sealed("write "+file, err)
	}
	if end, err := out.ReadByte(); err != nil || end != '\n' {
		return jq.NewErrf("git cat-file printed a malformed record for blob %s", id)
	}
	return nil
}
