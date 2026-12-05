package recordcore

import (
	"slices"
	"strconv"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
)

// TestListProblemsKeepsTheFirstErrorPastBlockingOnes proves the first error
// keeps its place even when enough blocking errors follow it to fill the list,
// and that the picks keep the order they came in.
func TestListProblemsKeepsTheFirstErrorPastBlockingOnes(t *testing.T) {
	t.Parallel()
	all := []Problem{
		{Path: "warning", Level: core.ProblemLevelWarning},
		{Path: "unmet", Level: core.ProblemLevelError, Code: core.ProblemCodeSpecCheckUnmet},
	}
	for i := range 60 {
		all = append(all, Problem{Path: strconv.Itoa(i), Level: core.ProblemLevelError})
	}
	listed, omitted := core.ListProblems(all)
	if len(listed) != 50 || omitted != 12 {
		t.Fatalf("listed = %d, omitted = %d, want 50 and 12", len(listed), omitted)
	}
	got := []string{listed[0].Path, listed[1].Path, listed[49].Path}
	if want := []string{"unmet", "0", "48"}; !slices.Equal(got, want) {
		t.Errorf("first, second, last = %q, want %q", got, want)
	}
}
