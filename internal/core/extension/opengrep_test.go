package extensioncore_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	extensioncore "github.com/stainless-code/verdict/internal/core/extension"
	"github.com/stainless-code/verdict/internal/testenv"
)

// opengrepStub stands in for the engine: it reports every file of the view as
// scanned and one match in a.go when there is one.
const opengrepStub = `#!/bin/sh
if [ "$1" = --version ]; then echo 2.0.0; exit; fi
printf '{"errors":[],"paths":{"scanned":['
sep=
for f in * */*; do
  if [ -f "$f" ]; then printf '%s"%s"' "$sep" "$f"; sep=,; fi
done
printf ']},"results":['
if [ -f a.go ]; then
  printf '{"check_id":"verdict.go.insecure-tls","path":"a.go","start":{"line":2},"end":{"line":3}}'
fi
printf ']}'
`

// opengrep is the contrib program, copied under the name the settings require
// and pinned beside a stub engine.
func opengrep(t *testing.T) config.PersonalExtension {
	t.Helper()
	requireSandbox(t)
	if _, err := os.Stat("/usr/bin/python3"); err != nil {
		testenv.SkipMechanismf(t, "no python3 where the program's first line names it")
	}
	body, err := os.ReadFile(filepath.Join("..", "..", "..", "contrib", "scanner-evidence", "verdict-evidence-opengrep"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	program, engine := filepath.Join(dir, "verdict-evidence-opengrep"), filepath.Join(dir, "opengrep")
	writeExecutable(t, program, string(body))
	writeExecutable(t, engine, opengrepStub)
	digest := func(data string) string {
		sum := sha256.Sum256([]byte(data))
		return hex.EncodeToString(sum[:])
	}
	return config.PersonalExtension{
		Name: "opengrep", Kind: "evidence", Path: program, SHA256: digest(string(body)),
		Tools:          []config.PersonalExtensionTool{{Name: "opengrep", Path: engine, SHA256: digest(opengrepStub)}},
		TimeoutSeconds: 60, CPUSeconds: 30, MemoryMiB: 512,
	}
}

func TestOpengrepConforms(t *testing.T) {
	t.Parallel()
	ext := opengrep(t)
	got, err := host(t, "").Conform(t.Context(), &ext)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range got.Cases {
		if !c.Passed {
			t.Errorf("case %s: %s", c.ID, c.Detail)
		}
	}
	if !got.Passed || len(got.Cases) != 8 {
		t.Errorf("passed = %v over %d cases, want all 8", got.Passed, len(got.Cases))
	}
}

func TestOpengrepScans(t *testing.T) {
	t.Parallel()
	ext := opengrep(t)
	got, err := host(t, "").Scan(t.Context(), &ext, content())
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != extensioncore.StatusComplete || got.Version != "opengrep 2.0.0" || len(got.Candidates) != 1 {
		t.Fatalf("evidence = %+v, want one candidate from a complete scan", got)
	}
	c := got.Candidates[0]
	if c.RuleID != "verdict.go.insecure-tls" || c.Path != "a.go" || c.StartLine != 2 || c.Line != 3 || !c.ChangedHunk {
		t.Errorf("candidate = %+v", c)
	}
}

// TestServiceTest pins the verb's path: the settings file names the program,
// and only a listed name runs.
func TestServiceTest(t *testing.T) {
	t.Parallel()
	ext := opengrep(t)
	pin := func(path, sum string) map[string]any { return map[string]any{"path": path, "sha256": sum} }
	entry := pin(ext.Path, ext.SHA256)
	entry["kind"] = "evidence"
	entry["tools"] = map[string]any{"opengrep": pin(ext.Tools[0].Path, ext.Tools[0].SHA256)}
	body, err := json.Marshal(map[string]any{"extensions": map[string]any{"opengrep": entry}})
	if err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(settings, body, 0o600); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	request := func(name string) *extensioncore.TestRequest {
		return &extensioncore.TestRequest{
			Runtime:      &core.Runtime{Commander: coreexec.Runner{}},
			RepoRoot:     root,
			Name:         name,
			SettingsPath: settings,
			Runner:       coreexec.Watchdog{},
			Environ:      []string{"HOME=" + t.TempDir()},
		}
	}
	got, err := extensioncore.Test(t.Context(), request("opengrep"))
	if err != nil {
		t.Fatal(err)
	}
	if !got.Passed || got.Name != "opengrep" || got.Refusal() != nil {
		t.Errorf("result = %+v", got)
	}
	_, err = extensioncore.Test(t.Context(), request("other"))
	wantRefusal(t, err, "extension-unlisted", `"other"`)
}
