package exec

import "testing"

func TestSwapOf(t *testing.T) {
	t.Parallel()
	for status, want := range map[string]int64{
		"Name:\tsh\nVmRSS:\t     12 kB\nVmSwap:\t     64 kB\nThreads:\t1\n": 65536,
		"Name:\tsh\nVmSwap:\t       0 kB\n":                                 0,
		"Name:\tkthreadd\nThreads:\t1\n":                                    0,
		"Name:\tsh\nVmSwap:\n":                                              0,
		"":                                                                  0,
	} {
		if got := swapOf([]byte(status)); got != want {
			t.Errorf("swapOf(%q) = %d, want %d", status, got, want)
		}
	}
}
