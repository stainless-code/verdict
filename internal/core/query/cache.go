package query

import (
	"context"
	"crypto/sha256"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	reportcore "github.com/stainless-code/verdict/internal/core/report"
	"github.com/stainless-code/verdict/internal/readcommon"
)

const (
	bundleKeySep           = "\x00"
	decimalBase            = 10
	modeBase               = 8
	overrideStampCap int64 = 64 << 10
	unreadableMarker       = "!unreadable\n"
	missingMarker          = "!missing\n"
)

type stamp [sha256.Size]byte

type cacheKey struct {
	root       string
	bundle     string
	check      string
	live       string
	compare    string
	cost       bool
	compareSet bool
}

func keyFor(root Root, bundle string, flags *reportcore.Flags) cacheKey {
	return cacheKey{
		root:       root.ID,
		bundle:     bundle,
		check:      flags.Check,
		live:       flags.Live,
		cost:       flags.Cost,
		compare:    flags.Compare,
		compareSet: flags.CompareSet,
	}
}

type entry struct {
	resp  *reportcore.Response
	ref   *core.RefusalError
	inv   inventoryReport
	stamp stamp
	used  uint64
}

func bundleStamp(root Root, dir string) (stamp, bool) {
	var out strings.Builder
	remaining := maxInventoryBytes
	if !appendDirStamp(&out, dir, "", &remaining) {
		return stamp{}, false
	}
	for _, fragment := range overrideFragments {
		if !appendOverrideStamp(&out, filepath.Join(root.Path, filepath.FromSlash(fragment)), &remaining) {
			return stamp{}, false
		}
	}
	return sha256.Sum256([]byte(out.String())), true
}

func appendDirStamp(out *strings.Builder, dir, prefix string, remaining *int64) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		out.WriteString(prefix + unreadableMarker)
		return false
	}
	for _, entry := range entries {
		if !appendEntryStamp(out, dir, prefix, entry, remaining) {
			return false
		}
	}
	return true
}

func appendEntryStamp(out *strings.Builder, dir, prefix string, entry os.DirEntry, remaining *int64) bool {
	name := prefix + entry.Name()
	path := filepath.Join(dir, entry.Name())
	info, err := os.Stat(path)
	if err != nil {
		out.WriteString(name + unreadableMarker)
		return false
	}
	appendStatLine(out, name, info)
	if info.Mode().IsRegular() && info.Size() <= overrideStampCap {
		if !appendContentStamp(out, path, remaining) {
			return false
		}
	}

	if prefix == "" && info.IsDir() && entry.Name() == chunksDirName {
		return appendDirStamp(out, path, chunksDirName+"/", remaining)
	}
	return true
}

func appendOverrideStamp(out *strings.Builder, path string, remaining *int64) bool {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		out.WriteString(path + missingMarker)
		return true
	}
	if err != nil {
		out.WriteString(path + unreadableMarker)
		return false
	}
	out.WriteString(path)
	out.WriteByte(' ')
	appendMode(out, info)
	if !appendContentStamp(out, path, remaining) {
		return false
	}
	out.WriteByte('\n')
	return true
}

func appendContentStamp(out *strings.Builder, path string, remaining *int64) bool {
	raw, err := readcommon.ReadRegularCapped(path, min(overrideStampCap, *remaining))
	if err != nil {
		return false
	}
	*remaining -= int64(len(raw))
	out.WriteString(digestBytes(raw))
	return true
}

func appendStatLine(out *strings.Builder, name string, info os.FileInfo) {
	out.WriteString(name)
	out.WriteByte(' ')
	appendMode(out, info)
	out.WriteString(strconv.FormatInt(info.Size(), decimalBase))
	out.WriteByte(' ')
	out.WriteString(strconv.FormatInt(info.ModTime().UnixNano(), decimalBase))
	out.WriteByte('\n')
}

func appendMode(out *strings.Builder, info os.FileInfo) {
	out.WriteString(strconv.FormatUint(uint64(info.Mode()), modeBase))
	out.WriteByte(' ')
}

func (l *Layer) fingerprint(ctx context.Context, root Root, dirs ...string) (stamp, bool) {
	if ctx.Err() != nil {
		return stamp{}, false
	}
	prints := make([]byte, 0, len(dirs)*sha256.Size)
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		sum, ok := l.stampFn(root, dir)
		if !ok {
			return stamp{}, false
		}
		prints = append(prints, sum[:]...)
	}
	if len(prints) == sha256.Size {
		var single stamp
		copy(single[:], prints)
		return single, true
	}
	return sha256.Sum256(prints), true
}

func (l *Layer) cached(
	ctx context.Context, root Root, bundle, dir, baseline string, flags *reportcore.Flags,
) (*reportcore.Response, *core.RefusalError, inventoryReport) {
	key := keyFor(root, bundle, flags)
	current, cacheable := l.fingerprint(ctx, root, dir, baseline)
	l.mu.Lock()
	hit, ok := l.cache[key]
	if cacheable && ok && hit.stamp == current {
		l.touchLocked(&key, &hit)
		l.mu.Unlock()
		return hit.resp, hit.ref, hit.inv
	}
	l.mu.Unlock()

	resp, ref := l.compose(ctx, root, bundle, dir, flags)
	inv := inventoryReport{}
	inventoried := false
	if ctx.Err() == nil {
		inv = l.inventory(root, bundle, dir)
		inventoried = true
	}
	if ref != nil || !cacheable || !inventoried {
		return resp, ref, inv
	}

	l.mu.Lock()
	bundleID := key.root + bundleKeySep + key.bundle
	if !bundlePresentLocked(l.cache, bundleID) && bundleCountLocked(l.cache) >= l.maxBundles {
		evictOldestBundleLocked(l.cache)
	}
	l.touchLocked(&key, &entry{resp: resp, ref: ref, inv: inv, stamp: current})
	l.mu.Unlock()
	return resp, ref, inv
}

func (l *Layer) touchLocked(key *cacheKey, item *entry) {
	l.seq++
	item.used = l.seq
	l.cache[*key] = *item
}

func bundlePresentLocked(cache map[cacheKey]entry, bundle string) bool {
	for key := range cache {
		if key.root+bundleKeySep+key.bundle == bundle {
			return true
		}
	}
	return false
}

func bundleCountLocked(cache map[cacheKey]entry) int {
	bundles := map[string]bool{}
	for key := range cache {
		bundles[key.root+bundleKeySep+key.bundle] = true
	}
	return len(bundles)
}

func evictOldestBundleLocked(cache map[cacheKey]entry) {
	oldest := leastRecentlyUsedBundle(cache)
	for key := range cache {
		if key.root+bundleKeySep+key.bundle == oldest {
			delete(cache, key)
		}
	}
}

func leastRecentlyUsedBundle(cache map[cacheKey]entry) string {
	last := map[string]uint64{}
	for key, item := range cache {
		bundle := key.root + bundleKeySep + key.bundle
		if item.used > last[bundle] {
			last[bundle] = item.used
		}
	}
	oldest := ""
	var oldestUsed uint64
	for bundle, used := range last {
		if oldest == "" || used < oldestUsed {
			oldest, oldestUsed = bundle, used
		}
	}
	return oldest
}

func (l *Layer) cacheEntries() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.cache)
}
