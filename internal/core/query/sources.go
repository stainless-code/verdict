package query

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/overrides"
	"github.com/stainless-code/verdict/internal/readcommon"
)

const (
	sourceCap                 = jq.MaxFindingsBytes
	maxInventoryEntries       = 64
	maxInventoryMiB           = 16
	maxInventoryBytes   int64 = maxInventoryMiB << mibShift
	mibShift                  = 20
	chunksDirName             = "chunks"
	dirReadSlack              = 1
)

type inventoryReport struct {
	sources []Source
	notes   []string
	cut     bool
}

func (l *Layer) inventory(root Root, bundle, dir string) inventoryReport {
	collector := &sourceCollector{
		root: root, rootPath: root.Path, verb: l.verb,
		maxEntries: maxInventoryEntries, maxBytes: maxInventoryBytes,
	}
	walkBundle(collector, bundle, dir, "")
	for _, fragment := range overrideFragments {
		path := filepath.Join(root.Path, filepath.FromSlash(fragment))
		if readcommon.FragmentEscapes(path) {
			continue
		}
		collector.add("", path)
	}
	slices.SortFunc(collector.sources, func(a, b Source) int {
		return strings.Compare(a.Path, b.Path)
	})
	return inventoryReport{
		sources: slices.CompactFunc(collector.sources, func(a, b Source) bool {
			return a.Path == b.Path
		}),
		cut:   collector.truncated,
		notes: collector.notes,
	}
}

var overrideFragments = []string{
	filepath.ToSlash(overrides.Preamble),
	filepath.ToSlash(overrides.FooterOrderPath),
	filepath.ToSlash(overrides.Threshold),
	filepath.ToSlash(overrides.Attribution),
}

type sourceCollector struct { //nolint:govet // grouped as one collector
	root       Root
	rootPath   string
	verb       string
	maxEntries int
	maxBytes   int64
	bytes      int64
	sources    []Source
	truncated  bool
	notes      []string
	beforeOpen func(string)
}

func (c *sourceCollector) full() bool {
	return (c.maxEntries > 0 && len(c.sources) >= c.maxEntries) ||
		(c.maxBytes > 0 && c.bytes >= c.maxBytes)
}

func (c *sourceCollector) add(bundle, abs string) {
	if c.full() {
		c.truncated = true
		return
	}
	info, ok := regularFile(abs)
	if !ok {
		return
	}
	rel, err := filepath.Rel(c.rootPath, abs)
	if err != nil || rel == parentDir || strings.HasPrefix(rel, parentDir+string(filepath.Separator)) {
		return
	}
	raw, ok := c.read(abs, rel, info)
	if !ok {
		return
	}
	c.bytes += int64(len(raw))
	c.sources = append(c.sources, Source{
		Root:   c.root.ID,
		Bundle: bundle,
		Path:   filepath.ToSlash(rel),
		SHA256: digestBytes(raw),
		Bytes:  int64(len(raw)),
	})
}

func regularFile(path string) (os.FileInfo, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, false
	}
	return info, info.Mode().IsRegular()
}

func (c *sourceCollector) read(abs, rel string, info os.FileInfo) ([]byte, bool) {
	if info.Size() > sourceCap {
		c.charge(info.Size())
		c.skip(rel, fmt.Sprintf("%d bytes is over the %d MiB read cap", info.Size(), sourceCap>>mibShift))
		return nil, false
	}
	if c.maxBytes > 0 && c.bytes+info.Size() > c.maxBytes {
		c.truncated = true
		return nil, false
	}
	limit := c.readLimit()
	raw, err := c.readArtifact(abs, limit)
	if err != nil {
		c.charge(limit)
		if errors.Is(err, jq.ErrTooLarge) {
			c.skip(rel, fmt.Sprintf("over the %d-byte read cap", limit))
		} else {
			c.skip(rel, err.Error())
		}
		return nil, false
	}
	return raw, true
}

func (c *sourceCollector) readLimit() int64 {
	if c.maxBytes <= 0 || c.maxBytes-c.bytes >= sourceCap {
		return sourceCap
	}
	return c.maxBytes - c.bytes
}

func (c *sourceCollector) readArtifact(abs string, maxBytes int64) ([]byte, error) {
	if c.beforeOpen != nil {
		c.beforeOpen(abs)
	}
	return readcommon.ReadRegularCapped(abs, maxBytes) //nolint:wrapcheck // %w inside keeps ErrTooLarge visible
}

func (c *sourceCollector) charge(size int64) {
	if size > 0 {
		if c.maxBytes > 0 {
			size = min(size, max(0, c.maxBytes-c.bytes))
		}
		c.bytes += size
	}
}

func (c *sourceCollector) skip(rel, reason string) {
	c.truncated = true
	c.notes = append(c.notes, fmt.Sprintf("%s: source inventory skipped %s: %s", verbOrDefault(c.verb),
		filepath.ToSlash(rel), reason))
}

func walkBundle(c *sourceCollector, bundle, dir, rel string) {
	entries, more := c.readDir(dir)
	if more {
		c.truncated = true
	}
	if !walkFiles(c, bundle, dir, rel, entries) || rel != "" {
		return
	}
	walkChunks(c, bundle, dir, entries)
}

func (c *sourceCollector) readDir(dir string) ([]os.DirEntry, bool) {
	limit := maxInventoryEntries + dirReadSlack
	if c.maxEntries > 0 && c.maxEntries+dirReadSlack < limit {
		limit = c.maxEntries + dirReadSlack
	}
	entries, more, err := readcommon.ReadDirLimit(dir, limit)
	if err != nil {
		c.truncated = true
		c.notes = append(c.notes, fmt.Sprintf("%s: source inventory could not list %s: %s", verbOrDefault(c.verb),
			c.relPath(dir), err))
		return nil, false
	}
	return entries, more
}

func (c *sourceCollector) relPath(abs string) string {
	rel, err := filepath.Rel(c.rootPath, abs)
	if err != nil || rel == parentDir || strings.HasPrefix(rel, parentDir+string(filepath.Separator)) {
		return filepath.ToSlash(abs)
	}
	return filepath.ToSlash(rel)
}

func walkFiles(c *sourceCollector, bundle, dir, rel string, entries []os.DirEntry) bool {
	for _, entry := range entries {
		if !c.addEntry(bundle, dir, rel, entry) {
			return false
		}
	}
	return true
}

func (c *sourceCollector) addEntry(bundle, dir, rel string, entry os.DirEntry) bool {
	if entry.IsDir() {
		return true
	}
	if c.full() {
		c.truncated = true
		return false
	}
	if !supportedArtifact(rel, entry.Name()) {
		return true
	}
	info, err := os.Stat(filepath.Join(dir, entry.Name()))
	if err != nil || !info.Mode().IsRegular() {
		return true
	}
	c.add(bundle, filepath.Join(dir, entry.Name()))
	return true
}

func walkChunks(c *sourceCollector, bundle, dir string, entries []os.DirEntry) {
	for _, entry := range entries {
		if entry.Name() != chunksDirName {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		info, err := os.Stat(path)
		if err == nil && info.IsDir() {
			walkBundle(c, bundle, path, chunksDirName)
		}
	}
}

func supportedArtifact(rel, name string) bool {
	if rel == chunksDirName {
		return name == "manifest.json" || strings.HasSuffix(name, ".cost.json")
	}
	return name == "truncation.json" || slices.Contains(artifactNames, name)
}
