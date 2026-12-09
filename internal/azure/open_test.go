package azure

import "testing"

// TestOpenFailsClosed: only a status Azure publishes as settled closes a
// thread.
func TestOpenFailsClosed(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		status any
		open   bool
	}{
		"missing": {nil, true},
		"unknown": {"unknown", true},
		"zero":    {float64(0), true},
		"new":     {"escalated", true},
		"number":  {float64(42), true},
		"active":  {"active", true},
		"pending": {"pending", true},
		"fixed":   {"fixed", false},
		"fixed 2": {float64(2), false},
		"wontFix": {"wontFix", false},
		"closed":  {"closed", false},
		"design":  {"byDesign", false},
	} {
		m := map[string]any{}
		if tc.status != nil {
			m["status"] = tc.status
		}
		if got := Open(m); got != tc.open {
			t.Errorf("%s: Open = %v, want %v", name, got, tc.open)
		}
	}
}
