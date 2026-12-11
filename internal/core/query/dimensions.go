package query

import "slices"

// DefaultCostBy groups spend by model unless the caller names a grouping;
// it is the third `by` the cost view serves.
const DefaultCostBy = keyModel

var (
	costDimensions      = []string{"repo", "week", keyModel}
	precisionDimensions = []string{precisionCategory, precisionTier}
)

// CostDimensions returns the cost groupings the cost view serves.
func CostDimensions() []string { return slices.Clone(costDimensions) }

// PrecisionDimensions returns the precision groupings the precision view
// serves.
func PrecisionDimensions() []string { return slices.Clone(precisionDimensions) }
