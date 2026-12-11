package core

import (
	"slices"

	"github.com/stainless-code/verdict/internal/jq"
)

// CategoryUntagged is the metrics bucket for absent, null, or unrecognized
// categories.
const CategoryUntagged = "untagged"

// CategoryValues lists the eight published categories in wire order.
var CategoryValues = []string{
	"logic",
	"edge-case",
	"security",
	"performance",
	"accidental-commit",
	"style",
	"docs",
	"other",
}

// ValidCategory reports whether s is a published category.
func ValidCategory(s string) bool {
	return slices.Contains(CategoryValues, s)
}

// CategoryOf returns an entry's category, or CategoryUntagged when absent,
// null, or unrecognized.
func CategoryOf(entry any) string {
	m, ok := entry.(*jq.Obj)
	if !ok || m == nil {
		return CategoryUntagged
	}
	v, _ := m.Get("category")
	if s, ok := v.(string); ok && ValidCategory(s) {
		return s
	}
	return CategoryUntagged
}

// CategoryCounts buckets entries by CategoryOf, zero-filling every key.
func CategoryCounts(entries []any) map[string]int {
	counts := make(map[string]int, len(CategoryValues)+1)
	for _, c := range CategoryValues {
		counts[c] = 0
	}
	counts[CategoryUntagged] = 0
	for _, e := range entries {
		counts[CategoryOf(e)]++
	}
	return counts
}
