package config

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const extensionDigest = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

func extensionDoc(t *testing.T, name string, entry map[string]any) []byte {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"extensions": map[string]any{name: entry}})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func extensionEntry(program string) map[string]any {
	return map[string]any{"kind": "evidence", "path": program, "sha256": extensionDigest}
}

func TestPersonalExtensionsParse(t *testing.T) {
	dir := t.TempDir()
	program := filepath.Join(dir, "verdict-evidence-token")
	tool := filepath.Join(dir, "engine")
	entry := extensionEntry(program)
	entry["tools"] = map[string]any{
		// Operator-chosen names that spell credential keys stay legal.
		"secret": map[string]any{"path": tool, "sha256": extensionDigest},
	}
	got, ref := ParsePersonal(extensionDoc(t, "token", entry))
	if ref != nil {
		t.Fatalf("ParsePersonal: %v", ref)
	}
	want := []PersonalExtension{{
		Name: "token", Kind: "evidence", Path: program, SHA256: extensionDigest,
		Tools:          []PersonalExtensionTool{{Name: "secret", Path: tool, SHA256: extensionDigest}},
		TimeoutSeconds: 300, CPUSeconds: 120, MemoryMiB: 2048,
	}}
	if !reflect.DeepEqual(got.Extensions, want) {
		t.Errorf("extensions = %+v, want %+v", got.Extensions, want)
	}
}

func TestPersonalExtensionsLimits(t *testing.T) {
	entry := extensionEntry(filepath.Join(t.TempDir(), "verdict-evidence-a"))
	entry["timeout_seconds"], entry["cpu_seconds"], entry["memory_mib"] = 7, 3, 64
	got, ref := ParsePersonal(extensionDoc(t, "a", entry))
	if ref != nil {
		t.Fatalf("ParsePersonal: %v", ref)
	}
	if e := got.Extensions[0]; e.TimeoutSeconds != 7 || e.CPUSeconds != 3 || e.MemoryMiB != 64 {
		t.Errorf("limits = %d/%d/%d, want 7/3/64", e.TimeoutSeconds, e.CPUSeconds, e.MemoryMiB)
	}
}

func TestPersonalExtensionsRefuse(t *testing.T) {
	dir := t.TempDir()
	program := filepath.Join(dir, "verdict-evidence-a")
	cases := []struct {
		edit func(map[string]any)
		name string
		code string
		want string
	}{
		{
			name: "relative path", code: "bad-settings", want: "$.extensions.a.path: want an absolute path",
			edit: func(e map[string]any) { e["path"] = "verdict-evidence-a" },
		},
		{
			name: "unclean path", code: "bad-settings", want: "$.extensions.a.path: want an absolute path",
			edit: func(e map[string]any) {
				e["path"] = dir + string(filepath.Separator) + "." + string(filepath.Separator) + "verdict-evidence-a"
			},
		},
		{
			name: "wrong program name", code: "bad-settings", want: `the program must be named "verdict-evidence-a"`,
			edit: func(e map[string]any) { e["path"] = filepath.Join(dir, "scanner") },
		},
		{
			name: "no digest", code: "bad-settings", want: "$.extensions.a.sha256: is required",
			edit: func(e map[string]any) { delete(e, "sha256") },
		},
		{
			name: "short digest", code: "bad-settings", want: "want 64 lowercase hexadecimal characters",
			edit: func(e map[string]any) { e["sha256"] = "abc" },
		},
		{
			name: "unwired kind", code: "bad-settings", want: `"host" is not a kind verdict runs`,
			edit: func(e map[string]any) { e["kind"] = "host" },
		},
		{
			name: "unknown key", code: "bad-settings", want: "$.extensions.a.argv: unknown field",
			edit: func(e map[string]any) { e["argv"] = []string{} },
		},
		{
			name: "unpinned tool", code: "bad-settings", want: "$.extensions.a.tools.t.sha256: is required",
			edit: func(e map[string]any) { e["tools"] = map[string]any{"t": map[string]any{"path": program}} },
		},
		{
			name: "tool unknown key", code: "bad-settings", want: "$.extensions.a.tools.t.args: unknown field",
			edit: func(e map[string]any) { e["tools"] = map[string]any{"t": map[string]any{"args": 1}} },
		},
		{
			name: "zero timeout", code: "bad-settings", want: "$.extensions.a.timeout_seconds",
			edit: func(e map[string]any) { e["timeout_seconds"] = 0 },
		},
		{
			name: "huge memory", code: "bad-settings", want: "$.extensions.a.memory_mib",
			edit: func(e map[string]any) { e["memory_mib"] = 16385 },
		},
		{
			name: "credential key", code: "bad-config-credentials", want: `credential key "token"`,
			edit: func(e map[string]any) { e["token"] = "x" },
		},
		{
			name: "credential key in tool", code: "bad-config-credentials", want: `credential key "token"`,
			edit: func(e map[string]any) { e["tools"] = map[string]any{"t": map[string]any{"token": "x"}} },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			entry := extensionEntry(program)
			tc.edit(entry)
			assertPersonalRefusal(t, extensionDoc(t, "a", entry), tc.code, tc.want)
		})
	}
}

func assertPersonalRefusal(t *testing.T, doc []byte, code, want string) {
	t.Helper()
	_, ref := ParsePersonal(doc)
	if ref == nil {
		t.Fatalf("ParsePersonal accepted it")
	}
	if ref.Code != code || !strings.Contains(ref.Message, want) {
		t.Errorf("refusal = %s %q, want %s containing %q", ref.Code, ref.Message, code, want)
	}
}

// A repository file never reaches the allowlist: a reviewed repository could
// otherwise name a program for verdict to run.
func TestRepositoryConfigRefusesExtensions(t *testing.T) {
	_, ref := Parse([]byte(`{"schema_version":"1","extensions":{}}`))
	if ref == nil || !strings.Contains(ref.Message, "$.extensions: unknown field") {
		t.Fatalf("repository config extensions: refusal = %v", ref)
	}
}
