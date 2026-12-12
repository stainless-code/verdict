package fetchcore

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
)

func TestFetchLocalPreviewCarriesEstimate(t *testing.T) {
	for _, tc := range []struct {
		name, history, want string
	}{
		{name: "no history", want: `"estimate":{"tier":null,"projected_usd":null,"comparable_runs":0}`},
		{
			name:    "priced history",
			history: `[{"effort":"standard","est_usd":0.25},{"effort":"standard","est_usd":0.75}]`,
			want:    `"estimate":{"tier":"standard","projected_usd":0.5,"comparable_runs":2}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repoDir := physicalTempDir(t)
			t.Chdir(repoDir)
			t.Setenv("TMPDIR", t.TempDir())
			seedCostHistory(t, repoDir, tc.history)
			if got := stagedPreview(t); !strings.Contains(got, tc.want) {
				t.Fatalf("preview = %s; want %s", got, tc.want)
			}
		})
	}
}

func stagedPreview(t *testing.T) string {
	t.Helper()
	var human, diag bytes.Buffer
	var warned []string
	req := localScriptReq(stagedLocalCommander(t, fetchTestDiff()), &human, &diag, &warned,
		map[string]string{}, LocalFlags{Staged: true, Preview: true})
	resp, err := RunLocal(context.Background(), req)
	if err != nil {
		t.Fatalf("RunLocal preview: %v", err)
	}
	return resp.Data.Preview.Wire().MarshalCompact()
}

func seedCostHistory(t *testing.T, repoDir, history string) {
	t.Helper()
	if history == "" {
		return
	}
	dir := repoDir + "/.verdict/state/local-past"
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir+"/cost.json", []byte(history), 0o600); err != nil {
		t.Fatal(err)
	}
}
