package fetchcore

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	skillfs "github.com/stainless-code/verdict"
	"github.com/stainless-code/verdict/internal/core"
)

func embeddedReviewBytes(t *testing.T) []byte {
	t.Helper()
	var out []byte
	for i, name := range reviewPayloadPaths {
		if i > 0 {
			out = append(out, '\n')
		}
		raw, err := skillfs.Read(name)
		if err != nil {
			t.Fatalf("read embedded %s: %v", name, err)
		}
		out = append(out, raw...)
	}
	return out
}

func fetchWithProcedure(t *testing.T, kind string, show bool) (*Response, string) {
	t.Helper()
	t.Chdir(t.TempDir())
	var human, diag bytes.Buffer
	var warnings []string
	var resp *Response
	var err error
	var dir string
	switch kind {
	case "fetch":
		req := fetchTestReq(fetchHappyCommander(t), &human, &diag, &warnings)
		req.Flags.ShowPrompts = show
		resp, err = Run(t.Context(), req)
		dir = filepath.ToSlash(filepath.Join(".verdict", "state", "7"))
	case "fetch-local":
		req := localScriptReq(stagedLocalCommander(t, cleanStagedDiff), &human, &diag, &warnings,
			nil, LocalFlags{Staged: true, ShowPrompts: show})
		resp, err = RunLocal(t.Context(), req)
		dir = filepath.ToSlash(filepath.Join(".verdict", "state", "local-mine"))
	default:
		t.Fatalf("unknown fetch kind %q", kind)
	}
	if err != nil {
		t.Fatalf("%s: %v", kind, err)
	}
	return resp, dir
}

func assertBundleRef(t *testing.T, dir string, ref skillfs.HandoffRef) {
	t.Helper()
	path := filepath.Join(filepath.FromSlash(dir), filepath.FromSlash(ref.Path))
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", filepath.ToSlash(path), err)
	}
	want, err := skillfs.ReadRef(ref)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s is not a byte-identical copy of %s", filepath.ToSlash(path), ref.Source)
	}
}

func assertBundleProcedure(t *testing.T, dir string, want []byte) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(filepath.FromSlash(dir), "procedure.md"))
	if err != nil {
		t.Fatalf("read %s: %v", filepath.ToSlash(filepath.Join(dir, "procedure.md")), err)
	}
	if !bytes.Equal(raw, want) {
		t.Fatalf("%s/procedure.md is not the embedded assembly", dir)
	}
	for _, ref := range skillfs.HandoffRefs() {
		assertBundleRef(t, dir, ref)
	}
}

func assertDumpStartsWithProcedure(t *testing.T, kind, dir string, resp *Response, want []byte) {
	t.Helper()
	if resp.Data == nil || resp.Data.PromptDump == nil {
		t.Fatalf("%s returned no prompt dump", kind)
	}
	if !strings.HasPrefix(*resp.Data.PromptDump, string(want)) {
		t.Fatalf("%s dump does not start with %s bytes", kind, dir)
	}
}

func TestFetchBundlesCarryProcedureFromBinary(t *testing.T) {
	want := embeddedReviewBytes(t)
	for _, kind := range []string{"fetch", "fetch-local"} {
		t.Run(kind, func(t *testing.T) {
			_, dir := fetchWithProcedure(t, kind, false)
			assertBundleProcedure(t, dir, want)
		})
	}
}

func TestShowPromptsDumpStartsWithBundleProcedure(t *testing.T) {
	want := embeddedReviewBytes(t)
	for _, kind := range []string{"fetch", "fetch-local"} {
		t.Run(kind, func(t *testing.T) {
			resp, dir := fetchWithProcedure(t, kind, true)
			assertDumpStartsWithProcedure(t, kind, dir, resp, want)
		})
	}
}

func TestWriteBundleRefsFilesystemErrorIsFetchFailed(t *testing.T) {
	dir := t.TempDir()
	refs := filepath.Join(dir, "refs")
	if err := os.WriteFile(refs, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := writeBundleProcedure(dir)
	ref, ok := errors.AsType[*core.RefusalError](err)
	if !ok {
		t.Fatalf("writeBundleProcedure error = %v, want a typed refusal", err)
	}
	if ref.Code != CodeFetchFailed {
		t.Fatalf("refusal = %+v, want %s", ref, CodeFetchFailed)
	}
	if !strings.Contains(ref.Message, filepath.ToSlash(refs)) {
		t.Errorf("message = %q, want the blocked refs path", ref.Message)
	}
	if strings.Contains(ref.Message, "prompt-dump-failed") {
		t.Errorf("filesystem error was reported as a missing embed: %q", ref.Message)
	}
}

func withMissingReviewProcedure(t *testing.T, path string) {
	t.Helper()
	saved := reviewProcedure
	t.Cleanup(func() { reviewProcedure = saved })
	reviewProcedure = func(skillfs.HandoffFacts) ([]byte, error) {
		return nil, &skillfs.ProcedureFileError{Cause: fs.ErrNotExist, Path: path}
	}
}

func TestMissingEmbeddedReviewProcedureRefusesFetchLocal(t *testing.T) {
	for _, path := range []string{"prompts/handoff/role-method.md", "prompts/handoff/capability-map.md"} {
		t.Run(path, func(t *testing.T) { assertMissingReviewProcedureRefusal(t, path) })
	}
}

func assertMissingReviewProcedureRefusal(t *testing.T, path string) {
	t.Helper()
	withMissingReviewProcedure(t, path)
	t.Chdir(t.TempDir())
	var human, diag bytes.Buffer
	var warnings []string
	req := localScriptReq(stagedLocalCommander(t, cleanStagedDiff), &human, &diag, &warnings,
		nil, LocalFlags{Staged: true, ShowPrompts: true})
	_, err := RunLocal(t.Context(), req)
	ref, ok := errors.AsType[*core.RefusalError](err)
	if !ok || ref.Code != "prompt-dump-failed" {
		t.Fatalf("refusal = %+v (%v), want prompt-dump-failed", ref, err)
	}
	if !strings.Contains(ref.Message, path) {
		t.Errorf("message = %q, want it to name %s", ref.Message, path)
	}
	procedure := filepath.Join(".verdict", "state", "local-mine", "procedure.md")
	if _, statErr := os.Stat(procedure); !errors.Is(statErr, fs.ErrNotExist) {
		t.Errorf("partial procedure.md exists after refusal: %v", statErr)
	}
}
