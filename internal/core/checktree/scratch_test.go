package checktreecore

import "testing"

func TestSplitScratchKeepsSharedControls(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		line    string
		scratch bool
	}{
		{"untracked shared config", "?? .verdict/config.json", false},
		{"modified shared config", " M .verdict/config.json", false},
		{"untracked kb", "?? .verdict/kb.jsonl", false},
		{"tracked run state", " M .verdict/state/local-a/run.json", true},
		{"untracked run state", "?? .verdict/state/local-a/findings.json", true},
		{"rename out of state", "R  .verdict/state/local-a/run.json -> .verdict/config.json", false},
		{"rename shared config into state", "R  .verdict/config.json -> .verdict/state/local-a/run.json", false},
		{"rename within state", "R  .verdict/state/local-a/run.json -> .verdict/state/local-b/run.json", true},
		{"tracked backtest artifact", " M .verdict/backtest/run/mine.json", true},
		{"untracked backtest artifact", "?? .verdict/backtest/run/run.json", true},
		{"rename out of backtest", "R  .verdict/backtest/run/mine.json -> .verdict/config.json", false},
		{"rename config into backtest", "R  .verdict/config.json -> .verdict/backtest/run/mine.json", false},
		{"tracked index shard", " M .verdict/index/shards/abc.json", true},
		{"untracked index tree", "?? .verdict/index/trees/abc.json", true},
		{"rename out of index", "R  .verdict/index/version -> .verdict/config.json", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertScratchClass(t, tc.line, tc.scratch)
		})
	}
}

func assertScratchClass(t *testing.T, line string, scratch bool) {
	t.Helper()
	own, kept := splitScratch(line)
	if got := own == 1; got != scratch {
		t.Fatalf("scratch = %v for %q; want %v", got, line, scratch)
	}
	if scratch != (kept == "") {
		t.Fatalf("kept = %q; dirt and scratch disagree for %q", kept, line)
	}
}
