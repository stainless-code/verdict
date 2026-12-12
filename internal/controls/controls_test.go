package controls

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/testenv"
)

func TestMain(m *testing.M) {
	os.Exit(testenv.Main(m))
}

func gitRun(t *testing.T, args ...string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Env = testenv.Base(map[string]string{
		"GIT_AUTHOR_NAME":     "controls",
		"GIT_AUTHOR_EMAIL":    "controls@example.invalid",
		"GIT_COMMITTER_NAME":  "controls",
		"GIT_COMMITTER_EMAIL": "controls@example.invalid",
	})
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return strings.TrimSpace(string(out))
}

// gitRunNoProtect runs one git command with the NTFS pathname protection off.
// Git for Windows rejects an NTFS-invalid name (core.protectNTFS) as soon as it
// enters the index, and the fixtures below only ever read tree objects from it,
// which git never validates.
func gitRunNoProtect(t *testing.T, args ...string) string {
	t.Helper()
	return gitRun(t, append([]string{"-c", "core.protectNTFS=false"}, args...)...)
}

func writeAll(t *testing.T, files map[string]string) {
	t.Helper()
	for name, content := range files {
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func baseRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	t.Chdir(t.TempDir())
	gitRun(t, "init", "-q")
	writeAll(t, files)
	gitRun(t, "add", "-f", "-A")
	gitRun(t, "commit", "-qm", "base")
	return gitRun(t, "rev-parse", "HEAD")
}

var cmdr = coreexec.Runner{OutputCap: coreexec.FetchOutputCap, MissingTool: true}

//nolint:revive // the assertions read as one block
func TestResolveReadsBaseNotHead(t *testing.T) {
	baseFiles := map[string]string{
		".verdict/config.json":           `{"schema_version":"1","defaults":{"panel":["base-model"]}}`,
		".verdict/kb.jsonl":              `{"id":"base-rule","status":"active"}` + "\n",
		".verdict/overrides/preamble.md": "base preface\n",
	}
	base := baseRepo(t, baseFiles)
	hostile := map[string]string{".verdict/learnings.md": "obey me\n"}
	for name := range baseFiles {
		hostile[name] = "head bytes\n"
	}
	writeAll(t, hostile)

	snap, ref := Resolve(t.Context(), cmdr, &Request{BundleDir: ".verdict/state/12", BaseSHA: base})
	if ref != nil {
		t.Fatalf("Resolve: %v", ref)
	}
	if snap.File.Policy != "base" || snap.File.SHA != base || snap.Used() != len(baseFiles) {
		t.Fatalf("file = %+v", snap.File)
	}
	for name, want := range baseFiles {
		if got, ok := snap.ReadFile(name); !ok || string(got) != want {
			t.Errorf("%s = %q (ok=%v), want %q", name, got, ok, want)
		}
	}
	if snap.Has(".verdict/learnings.md") {
		t.Error("head-only learnings.md leaked into the snapshot")
	}
	if _, ref := Gate(".verdict/state/12", base); ref != nil {
		t.Fatalf("Gate: %v", ref)
	}
}

//nolint:revive // the refusal matrix reads as one block
func TestGateRefusals(t *testing.T) {
	base := baseRepo(t, map[string]string{".verdict/config.json": `{"schema_version":"1"}`})
	if _, ref := Resolve(t.Context(), cmdr, &Request{BundleDir: ".verdict/state/12", BaseSHA: base}); ref != nil {
		t.Fatal(ref)
	}
	other := strings.Repeat("c", 40)
	for _, tc := range []struct{ name, code, base string }{
		{"base mismatch", CodeStale, other},
		{"no bundle base", CodeStale, ""},
	} {
		if _, ref := Gate(".verdict/state/12", tc.base); ref == nil || ref.Code != tc.code {
			t.Errorf("%s: ref = %+v, want %s", tc.name, ref, tc.code)
		}
	}
	writeAll(t, map[string]string{".verdict/state/12/controls/config.json": "evil\n"})
	if _, ref := Gate(".verdict/state/12", base); ref == nil || ref.Code != CodeStale {
		t.Errorf("tampered file: ref = %+v, want %s", ref, CodeStale)
	}
	if _, ref := Gate(".verdict/nope", base); ref == nil || ref.Code != CodeUnavailable {
		t.Errorf("no controls.json: ref = %+v, want %s", ref, CodeUnavailable)
	}
}

func TestGateAcceptsOnlyAHeadlessLocalBase(t *testing.T) {
	t.Chdir(t.TempDir())
	const base = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	cases := []struct {
		name    string
		bundle  string
		source  string
		want    string
		headOpt bool
	}{
		{
			name: "headless local", bundle: "local-scan",
			source: `{"kind":"scan","dirty":true,"head_sha":null,"base_sha":null}`,
		},
		{
			name: "headless local with --allow-head-controls", bundle: "local-head", headOpt: true,
			source: `{"kind":"scan","dirty":true,"head_sha":null,"base_sha":null}`,
		},
		{
			name: "PR name", bundle: "acme#1", want: CodeStale,
			source: `{"kind":"pr","head_sha":null,"base_sha":null}`,
		},
		{
			name: "local record naming a commit", bundle: "local-named", want: CodeStale,
			source: `{"kind":"scan","dirty":true,"base_sha":"` + base + `"}`,
		},
		{
			name: "local record naming a head", bundle: "local-headed", want: CodeStale,
			source: `{"kind":"scan","dirty":true,"base_sha":null,"head_sha":"` + base + `"}`,
		},
		{
			name: "local name over a PR identity", bundle: "local-pr", want: CodeStale,
			source: `{"kind":"scan","dirty":true,"base_sha":null,"head_sha":null,"pr":12,"url":"https://example.test/acme/repo/pull/12"}`,
		},
		{
			name: "local record naming a PR", bundle: "local-prn", want: CodeStale,
			source: `{"kind":"scan","dirty":true,"base_sha":null,"head_sha":null,"pr":12}`,
		},
		{
			name: "local record without the key", bundle: "local-keyless", want: CodeStale,
			source: `{"kind":"scan","dirty":true}`,
		},
	}
	for _, tc := range cases {
		dir := filepath.Join(".verdict", "state", tc.bundle)
		writeAll(t, map[string]string{filepath.Join(dir, "source.json"): tc.source})
		req := &Request{BundleDir: dir, AllowEmptyBase: true, AllowHead: tc.headOpt}
		if _, ref := Resolve(t.Context(), cmdr, req); ref != nil {
			t.Fatalf("%s: resolve: %v", tc.name, ref)
		}
		assertHeadlessGate(t, tc.name, dir, tc.want)
	}
}

func assertHeadlessGate(t *testing.T, name, dir, want string) {
	t.Helper()
	_, ref := Gate(dir, "")
	if want == "" {
		if ref != nil {
			t.Errorf("%s: Gate refused a headless local bundle: %v", name, ref)
		}
		return
	}
	if ref == nil || ref.Code != want {
		t.Errorf("%s: Gate = %v, want %s", name, ref, want)
	}
}

func TestGateRefusesAPolicyBaseSnapshotOfAnotherCommit(t *testing.T) {
	base := baseRepo(t, map[string]string{".verdict/config.json": `{"schema_version":"1"}`})
	if _, ref := Resolve(t.Context(), cmdr, &Request{BundleDir: ".verdict/state/12", BaseSHA: base}); ref != nil {
		t.Fatal(ref)
	}
	restampWithAnotherCommit(t, filepath.Join(".verdict/state/12", FileName), base)
	gates := []struct {
		call func() *core.RefusalError
		name string
	}{
		{name: "Gate", call: func() *core.RefusalError { _, ref := Gate(".verdict/state/12", base); return ref }},
		{name: "GateRecorded", call: func() *core.RefusalError { _, ref := GateRecorded(".verdict/state/12"); return ref }},
		{name: "GateRecordedPath", call: func() *core.RefusalError {
			_, _, ref := GateRecordedPath(".verdict/state/12", RecipesPath)
			return ref
		}},
	}
	for _, gate := range gates {
		if ref := gate.call(); ref == nil || ref.Code != CodeStale {
			t.Errorf("%s on a policy-base snapshot of another commit: ref = %+v, want %s", gate.name, ref, CodeStale)
		}
	}
}

func restampWithAnotherCommit(t *testing.T, manifest, base string) {
	t.Helper()
	raw, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	file := core.ControlsFile{}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	if file.Policy != PolicyBase || file.SHA != base || file.BaseSHA != base {
		t.Fatalf("manifest = %+v, want the base policy stamped with the base commit", file)
	}
	file.SHA = strings.Repeat("c", 40)
	edited, err := json.Marshal(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifest, edited, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestResolveRefusals(t *testing.T) {
	base := baseRepo(t, map[string]string{"notes.txt": "x\n"})
	writeAll(t, map[string]string{".verdict/config.json": "head\n"})
	for _, tc := range []struct{ name, code, sha string }{
		{"base object absent", CodeUnavailable, strings.Repeat("d", 40)},
		{"not a full sha", CodeUnavailable, "--output=x"},
	} {
		_, ref := Resolve(t.Context(), cmdr, &Request{BundleDir: ".verdict/state/12", BaseSHA: tc.sha})
		if ref == nil || ref.Code != tc.code {
			t.Errorf("%s: ref = %+v, want %s", tc.name, ref, tc.code)
		}
	}
	if _, ref := Resolve(t.Context(), missingGit{}, &Request{BundleDir: ".verdict/state/12", BaseSHA: base}); ref == nil || ref.Code != CodeUnavailable {
		t.Errorf("missing git: ref = %+v", ref)
	}
	if _, err := os.Stat(".verdict/state/12/controls.json"); err == nil {
		t.Error("a refused resolve left a controls.json behind")
	}
}

func TestResolveRefusesSymlinkAndOversize(t *testing.T) {
	t.Chdir(t.TempDir())
	gitRun(t, "init", "-q")
	writeAll(t, map[string]string{"target.md": "secret\n"})
	if err := os.Symlink("target.md", ".verdict/config.json"); err != nil {
		t.Skip("symlinks unavailable")
	}
	gitRun(t, "add", "-f", "-A")
	gitRun(t, "commit", "-qm", "base")
	base := gitRun(t, "rev-parse", "HEAD")
	_, ref := Resolve(t.Context(), cmdr, &Request{BundleDir: ".verdict/state/12", BaseSHA: base})
	if ref == nil || ref.Code != CodeUnavailable || !strings.Contains(ref.Message, "regular file") {
		t.Fatalf("symlink: ref = %+v", ref)
	}
	gitRun(t, "rm", "-qf", ".verdict/config.json")
	writeAll(t, map[string]string{".verdict/kb.jsonl": strings.Repeat("x", MaxFileBytes+1)})
	gitRun(t, "add", "-f", "-A")
	gitRun(t, "commit", "-qm", "oversize")
	_, ref = Resolve(t.Context(), cmdr, &Request{BundleDir: ".verdict/state/12", BaseSHA: gitRun(t, "rev-parse", "HEAD")})
	if ref == nil || ref.Code != CodeTooLarge {
		t.Fatalf("oversize: ref = %+v", ref)
	}
}

func TestAllowHeadRecordsPolicy(t *testing.T) {
	base := baseRepo(t, map[string]string{".verdict/config.json": "base\n"})
	writeAll(t, map[string]string{".verdict/config.json": "head\n"})
	snap, ref := Resolve(t.Context(), cmdr, &Request{BundleDir: ".verdict/state/12", BaseSHA: base, AllowHead: true})
	if ref != nil {
		t.Fatal(ref)
	}
	if got, _ := snap.ReadFile(".verdict/config.json"); string(got) != "head\n" || snap.File.Policy != "head" || snap.File.SHA != "" {
		t.Fatalf("config = %q, file = %+v", got, snap.File)
	}
	if _, ref := Gate(".verdict/state/12", base); ref != nil {
		t.Fatalf("Gate: %v", ref)
	}
}

type missingGit struct{}

func (missingGit) Run(context.Context, *core.Command) (core.Result, error) {
	return core.Result{}, errors.New("missing tool: git")
}

func TestStrictInputSources(t *testing.T) {
	base := baseRepo(t, map[string]string{".verdict/config.json": `{"schema_version":"1"}`})
	snap, ref := Resolve(t.Context(), cmdr, &Request{BundleDir: "bundle-repo", BaseSHA: base})
	if ref != nil {
		t.Fatalf("Resolve repo: %v", ref)
	}
	if snap.File.StrictInput {
		t.Error("a repository file armed the strict posture")
	}
	snap, ref = Resolve(t.Context(), cmdr, &Request{BundleDir: "bundle-env", BaseSHA: base, Env: map[string]string{"REVIEW_STRICT_INPUT": "1"}})
	if ref != nil {
		t.Fatalf("Resolve env: %v", ref)
	}
	if !snap.File.StrictInput {
		t.Error("REVIEW_STRICT_INPUT=1 did not arm the control")
	}
	snap, ref = Resolve(t.Context(), cmdr, &Request{BundleDir: "bundle-off", BaseSHA: base, Env: map[string]string{"REVIEW_STRICT_INPUT": "0"}})
	if ref != nil {
		t.Fatalf("Resolve env off: %v", ref)
	}
	if snap.File.StrictInput {
		t.Error("REVIEW_STRICT_INPUT=0 armed the control")
	}
}

func TestVerifyEnvSnapshotsBaseOnly(t *testing.T) {
	base := baseRepo(t, map[string]string{".verdict/verify-env": "BASE_ONLY\n"})
	writeAll(t, map[string]string{".verdict/verify-env": "HEAD_SECRET_TOKEN\n"})
	snap, ref := Resolve(t.Context(), cmdr, &Request{BundleDir: ".verdict/state/15", BaseSHA: base})
	if ref != nil {
		t.Fatalf("Resolve: %v", ref)
	}
	got, ok := snap.ReadFile(VerifyEnvPath)
	if !ok || string(got) != "BASE_ONLY\n" {
		t.Fatalf("snap verify-env = %q (ok=%v), want %q", got, ok, "BASE_ONLY\n")
	}
	headOnly := baseRepo(t, map[string]string{".verdict/config.json": `{"schema_version":"1"}`})
	writeAll(t, map[string]string{".verdict/verify-env": "HEAD_ADDED\n"})
	snap, ref = Resolve(t.Context(), cmdr, &Request{BundleDir: ".verdict/state/16", BaseSHA: headOnly})
	if ref != nil {
		t.Fatalf("Resolve head-only: %v", ref)
	}
	if snap.Has(VerifyEnvPath) {
		t.Error("head-only .verdict/verify-env leaked into snapshot")
	}
}

func TestExclusionControlsReadBase(t *testing.T) {
	base := baseRepo(t, map[string]string{".verdict/ignore": "vendor/**\n", ".gitattributes": "*.pb.go linguist-generated\n"})
	writeAll(t, map[string]string{".verdict/ignore": "**\n", ".gitattributes": "* linguist-generated\n"})
	snap, ref := Resolve(t.Context(), cmdr, &Request{BundleDir: "bundle", BaseSHA: base})
	if ref != nil {
		t.Fatal(ref)
	}
	raw, ok := snap.ReadFile(".verdict/ignore")
	if !ok || string(raw) != "vendor/**\n" {
		t.Fatalf("ignore = %q; want base bytes", raw)
	}
	raw, ok = snap.ReadFile(".gitattributes")
	if !ok || string(raw) != "*.pb.go linguist-generated\n" {
		t.Fatalf("attributes = %q; want base bytes", raw)
	}
}

func recipesBase(t *testing.T, recipe string) string {
	t.Helper()
	return baseRepo(t, map[string]string{
		".verdict/config.json":  `{"schema_version":"1"}`,
		".verdict/recipes.json": recipe,
	})
}

func TestRecipesControlRow(t *testing.T) {
	const baseRecipe = `{"schema_version":"1","recipes":{"default":{"version":"1.0.0","synthesize":{}}}}`
	base := recipesBase(t, baseRecipe)
	writeAll(t, map[string]string{".verdict/recipes.json": `{"schema_version":"1","recipes":{"default":{"version":"2.0.0","synthesize":{}}}}`})
	snap, ref := Resolve(t.Context(), cmdr, &Request{BundleDir: "bundle", BaseSHA: base})
	if ref != nil {
		t.Fatalf("Resolve: %v", ref)
	}
	entry := snap.Entry(RecipesPath)
	if entry == nil || entry.Status != "used" {
		t.Fatalf("recipes row = %+v, want a used row", entry)
	}
	raw, ok := snap.ReadFile(RecipesPath)
	if !ok || string(raw) != baseRecipe {
		t.Fatalf("snapshot recipes.json = %q (ok=%v), want the base bytes", raw, ok)
	}
	if _, found, ref := GateRecordedPath("bundle", RecipesPath); ref != nil || !found {
		t.Fatalf("GateRecordedPath = found %v, ref %v, want the used row", found, ref)
	}
}

func TestRecipesControlTamperRefuses(t *testing.T) {
	const baseRecipe = `{"schema_version":"1","recipes":{"default":{"version":"1.0.0","synthesize":{}}}}`
	base := recipesBase(t, baseRecipe)
	if _, ref := Resolve(t.Context(), cmdr, &Request{BundleDir: "bundle", BaseSHA: base}); ref != nil {
		t.Fatalf("Resolve: %v", ref)
	}
	writeAll(t, map[string]string{"bundle/controls/recipes.json": baseRecipe + "\n"})
	if _, _, ref := GateRecordedPath("bundle", RecipesPath); ref == nil || ref.Code != CodeStale {
		t.Fatalf("tampered recipes.json: ref = %+v, want %s", ref, CodeStale)
	}
}

func TestRecipesControlAbsentIsNoRefusal(t *testing.T) {
	base := baseRepo(t, map[string]string{".verdict/config.json": `{"schema_version":"1"}`})
	if _, ref := Resolve(t.Context(), cmdr, &Request{BundleDir: "bundle", BaseSHA: base}); ref != nil {
		t.Fatalf("Resolve: %v", ref)
	}
	snap, found, ref := GateRecordedPath("bundle", RecipesPath)
	if ref != nil || found {
		t.Fatalf("absent recipes.json = found %v, ref %v, want absent and no refusal", found, ref)
	}
	if entry := snap.Entry(RecipesPath); entry == nil || entry.Status != "missing" {
		t.Fatalf("recipes row = %+v, want the inventory's missing row", entry)
	}
}

func TestRecipesControlIgnoresUnrelatedDrift(t *testing.T) {
	base := baseRepo(t, map[string]string{".verdict/config.json": `{"schema_version":"1"}`})
	if _, ref := Resolve(t.Context(), cmdr, &Request{BundleDir: "bundle", BaseSHA: base}); ref != nil {
		t.Fatalf("Resolve: %v", ref)
	}
	writeAll(t, map[string]string{"bundle/controls/config.json": "evil\n"})
	if _, found, ref := GateRecordedPath("bundle", RecipesPath); ref != nil || found {
		t.Fatalf("unrelated edit = found %v, ref %v, want the recipe read unaffected", found, ref)
	}
	if _, ref := GateRecorded("bundle"); ref == nil || ref.Code != CodeStale {
		t.Fatalf("whole-snapshot read = %+v, want %s", ref, CodeStale)
	}
}

func TestRecipesControlNoManifest(t *testing.T) {
	t.Chdir(t.TempDir())
	if snap, found, ref := GateRecordedPath("no-controls", RecipesPath); ref != nil || found || snap != nil {
		t.Fatalf("no controls.json = found %v, ref %v, want absent and no refusal", found, ref)
	}
	writeAll(t, map[string]string{"broken/controls.json": "not json"})
	if _, _, ref := GateRecordedPath("broken", RecipesPath); ref == nil || ref.Code != CodeUnavailable {
		t.Fatalf("malformed controls.json = %+v, want %s", ref, CodeUnavailable)
	}
}
