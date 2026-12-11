package fetchcore

import (
	"cmp"
	"path"
	"slices"
	"strings"
)

func semanticOrder(table []fileSlice) []fileSlice {
	type entry struct {
		key   semanticKey
		slice fileSlice
	}
	entries := make([]entry, len(table))
	for i := range table {
		entries[i] = entry{key: keyForPath(table[i].path), slice: table[i]}
	}
	slices.SortStableFunc(entries, func(a, b entry) int { return a.key.compare(b.key) })
	out := make([]fileSlice, len(entries))
	for i := range entries {
		out[i] = entries[i].slice
	}
	return out
}

type semanticKey struct {
	dir  string
	stem string
	path string
	test bool
}

func (k semanticKey) compare(other semanticKey) int {
	if c := compareDirPaths(k.dir, other.dir); c != 0 {
		return c
	}
	if c := strings.Compare(k.stem, other.stem); c != 0 {
		return c
	}
	if k.test != other.test {
		if k.test {
			return 1
		}
		return -1
	}
	return strings.Compare(k.path, other.path)
}

func compareDirPaths(a, b string) int {
	if a == b {
		return 0
	}
	left, right := dirSegments(a), dirSegments(b)
	for i := 0; i < len(left) && i < len(right); i++ {
		if c := strings.Compare(left[i], right[i]); c != 0 {
			return c
		}
	}
	return cmp.Compare(len(left), len(right))
}

func dirSegments(dir string) []string {
	if dir == "." || dir == "" || dir == "/" {
		return nil
	}
	return strings.Split(strings.TrimPrefix(dir, pathSep), pathSep)
}

func keyForPath(p string) semanticKey {
	normalized := portableOrderPath(p)
	stem, isTest := splitTestName(path.Base(normalized))
	return semanticKey{dir: path.Dir(normalized), stem: stem, test: isTest, path: p}
}

func portableOrderPath(p string) string {
	return path.Clean(strings.ReplaceAll(p, `\`, pathSep))
}

var testMarkers = []string{"_test", ".test", ".spec"}

const testPrefix = "test_"

func splitTestName(name string) (stem string, test bool) {
	root := strings.TrimSuffix(name, path.Ext(name))
	if root == "" {
		return name, false
	}
	if trimmed, ok := cutTestMarker(root); ok {
		return trimmed, true
	}
	if trimmed, ok := strings.CutPrefix(root, testPrefix); ok && trimmed != "" {
		return trimmed, true
	}
	return root, false
}

func cutTestMarker(root string) (string, bool) {
	for _, marker := range testMarkers {
		if trimmed, ok := strings.CutSuffix(root, marker); ok && trimmed != "" {
			return trimmed, true
		}
	}
	return "", false
}
