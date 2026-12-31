package initcore

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
)

type cleanCommander struct{}

func (cleanCommander) Run(context.Context, *core.Command) (core.Result, error) {
	return core.Result{}, nil
}

func ciRequest(repoRoot string, ci *ciProvider) *Request {
	req := &Request{Preset: "standard", CI: ci.Name(), Agent: "claude"}
	req.ReadRequest = core.ReadRequest{
		Runtime:  &core.Runtime{Commander: cleanCommander{}},
		RepoRoot: repoRoot,
	}
	return req
}

func mustRender(t *testing.T, ci *ciProvider) []byte {
	t.Helper()
	body, ref := RenderWorkflow(ci.Name(), "claude", "")
	if ref != nil {
		t.Fatalf("render %s: %s: %s", ci.Name(), ref.Code, ref.Message)
	}
	return body
}

func mustRunInit(t *testing.T, req *Request) *Response {
	t.Helper()
	resp, ref := Run(t.Context(), req)
	if ref != nil {
		t.Fatalf("init refused: %s: %s", ref.Code, ref.Message)
	}
	return resp
}

func mustMkdirAll(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func mustWriteFile(t *testing.T, path string, body []byte) {
	t.Helper()
	if err := os.WriteFile(path, body, 0o644); err != nil {
		t.Fatal(err)
	}
}

func mustSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func assertRefusedNoWrites(t *testing.T, repo string, ci *ciProvider) {
	t.Helper()
	_, ref := Run(t.Context(), ciRequest(repo, ci))
	if ref == nil {
		t.Fatalf("%s: init wrote through the symlinked path instead of refusing", ci.Name())
	}
	if ref.Code != "init-failed" {
		t.Fatalf("%s: refusal code = %q, want init-failed (%s)", ci.Name(), ref.Code, ref.Message)
	}
	if _, err := os.Lstat(filepath.Join(repo, reviewDotName)); !os.IsNotExist(err) {
		t.Fatalf("%s: the refused run created %s (err=%v)", ci.Name(), reviewDotName, err)
	}
}

func TestWorkflowStatusRefusesASymlinkedParent(t *testing.T) {
	t.Parallel()
	for _, ci := range Providers() {
		assertSymlinkedParentRefused(t, ci)
	}
}

func assertSymlinkedParentRefused(t *testing.T, ci *ciProvider) {
	t.Helper()
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	outside := filepath.Join(base, "outside")
	mustMkdirAll(t, filepath.Join(outside, "workflows"))
	mustMkdirAll(t, repo)
	mustWriteFile(t, filepath.Join(outside, "workflows", ci.base), mustRender(t, ci))
	mustSymlink(t, outside, filepath.Join(repo, ci.dirs[0]))
	assertRefusedNoWrites(t, repo, ci)
}

func TestWorkflowStatusRefusesASymlinkedWorkflowsDir(t *testing.T) {
	t.Parallel()
	for _, ci := range Providers() {
		assertSymlinkedWorkflowsDirRefused(t, ci)
	}
}

func assertSymlinkedWorkflowsDirRefused(t *testing.T, ci *ciProvider) {
	t.Helper()
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	outside := filepath.Join(base, "outside")
	mustMkdirAll(t, outside)
	mustMkdirAll(t, filepath.Join(repo, ci.dirs[0]))
	mustWriteFile(t, filepath.Join(outside, ci.base), mustRender(t, ci))
	mustSymlink(t, outside, filepath.Join(repo, ci.dirs[1]))
	assertRefusedNoWrites(t, repo, ci)
}

func TestWorkflowStatusRefusesAPlainFileAtTopDir(t *testing.T) {
	t.Parallel()
	for _, ci := range Providers() {
		repo := t.TempDir()
		mustWriteFile(t, filepath.Join(repo, ci.dirs[0]), []byte("not a directory\n"))
		assertRefusedNoWrites(t, repo, ci)
	}
}

func TestWorkflowStatusRefusesASymlinkedWorkflowFile(t *testing.T) {
	t.Parallel()
	for _, ci := range Providers() {
		assertSymlinkedWorkflowRefused(t, ci)
	}
}

func assertSymlinkedWorkflowRefused(t *testing.T, ci *ciProvider) {
	t.Helper()
	repo := t.TempDir()
	mustMkdirAll(t, filepath.Join(repo, ci.dirs[1]))
	target := filepath.Join(repo, "elsewhere.yml")
	mustWriteFile(t, target, mustRender(t, ci))
	mustSymlink(t, target, filepath.Join(repo, ci.path()))
	assertRefusedNoWrites(t, repo, ci)
}

func TestWorkflowWritesUnderASymlinkedAncestor(t *testing.T) {
	t.Parallel()
	for _, ci := range Providers() {
		assertWritesUnderAncestor(t, ci)
	}
}

func assertWritesUnderAncestor(t *testing.T, ci *ciProvider) {
	t.Helper()
	base := t.TempDir()
	realRepo := filepath.Join(base, "real")
	mustMkdirAll(t, realRepo)
	link := filepath.Join(base, "link")
	mustSymlink(t, realRepo, link)
	resp := mustRunInit(t, ciRequest(link, ci))
	if resp.Data.WorkflowStatus != statusCreate {
		t.Fatalf("workflow_status = %q, want %q", resp.Data.WorkflowStatus, statusCreate)
	}
	wrote, err := os.ReadFile(filepath.Join(realRepo, ci.path()))
	if err != nil {
		t.Fatalf("the workflow did not land under the real root: %v", err)
	}
	if !bytes.Equal(wrote, mustRender(t, ci)) {
		t.Fatal("the written workflow is not the rendered bytes")
	}
	if _, err := os.Stat(filepath.Join(realRepo, reviewDotName, configName)); err != nil {
		t.Fatalf("the control files did not land under the real root: %v", err)
	}
}

func TestCIRunDefaultsTheAgent(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	req := ciRequest(repo, githubTarget(t))
	req.Agent = ""
	mustRunInit(t, req)
	wrote, err := os.ReadFile(filepath.Join(repo, ".github", "workflows", "verdict-review.yml"))
	if err != nil {
		t.Fatalf("the workflow did not land: %v", err)
	}
	if !bytes.Contains(wrote, []byte("          VERDICT_AGENT: claude\n")) {
		t.Fatalf("the render wires no default agent:\n%s", wrote)
	}
}

func gitlabTarget(t *testing.T) *ciProvider {
	t.Helper()
	ci, ok := LookupCI("gitlab")
	if !ok {
		t.Fatal("the gitlab provider is gone")
	}
	return ci
}

func mustRootFile(t *testing.T) []byte {
	t.Helper()
	_, body, ok := RootFile("gitlab")
	if !ok {
		t.Fatal("RootFile(gitlab) reports no second file")
	}
	return body
}

func TestRootPipelineIsCreatedOnlyWhenAbsent(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	resp := mustRunInit(t, ciRequest(repo, gitlabTarget(t)))
	if resp.Data.RootStatus != statusCreate {
		t.Fatalf("root_status = %q, want %q", resp.Data.RootStatus, statusCreate)
	}
	wrote, err := os.ReadFile(filepath.Join(repo, ".gitlab-ci.yml"))
	if err != nil {
		t.Fatalf("the root pipeline did not land: %v", err)
	}
	if !bytes.Equal(wrote, mustRootFile(t)) {
		t.Fatalf("the written root pipeline is not the rendered bytes:\n%s", wrote)
	}
	if resp.Next != rootCreatedNext {
		t.Fatalf("next = %q, want %q", resp.Next, rootCreatedNext)
	}
	if resp.Data.IncludeSnippet != IncludeSnippet("gitlab") {
		t.Fatalf("include_snippet = %q", resp.Data.IncludeSnippet)
	}
}

func TestRootPipelineIsNeverOverwritten(t *testing.T) {
	t.Parallel()
	for _, force := range []bool{false, true} {
		t.Run(strconv.FormatBool(force), func(t *testing.T) {
			t.Parallel()
			assertRootPipelineKept(t, force)
		})
	}
}

const (
	gitlabInstallNext = "add the steps that install claude and glab to .gitlab/ci/verdict-review.yml, unless your runner has them " +
		"(comments there mark the places), "
	gitlabStoreNext = "set the masked CI/CD variables ANTHROPIC_API_KEY (a key with a spend limit at your provider) and GITLAB_TOKEN (a project access token with the api scope), " +
		"set the CI/CD variable VERDICT_VERSION to a release with run --agent, then open a merge request"
	rootCreatedNext = gitlabInstallNext +
		"commit .gitlab/ci/verdict-review.yml and .gitlab-ci.yml with .verdict/, " + gitlabStoreNext
	rootPresentNext = gitlabInstallNext +
		"commit .gitlab/ci/verdict-review.yml with .verdict/, add the include to .gitlab-ci.yml yourself, " + gitlabStoreNext
)

func assertRootPipelineKept(t *testing.T, force bool) {
	t.Helper()
	seed := []byte("stages: [build, deploy]\n")
	repo := t.TempDir()
	mustWriteFile(t, filepath.Join(repo, ".gitlab-ci.yml"), seed)
	req := ciRequest(repo, gitlabTarget(t))
	req.Yes = force
	resp := mustRunInit(t, req)
	if resp.Data.RootStatus != statusPresent {
		t.Fatalf("root_status = %q, want %q", resp.Data.RootStatus, statusPresent)
	}
	got, err := os.ReadFile(filepath.Join(repo, ".gitlab-ci.yml"))
	if err != nil || !bytes.Equal(got, seed) {
		t.Fatalf("the operator's root pipeline changed: %q, %v", got, err)
	}
	if resp.Next != rootPresentNext {
		t.Fatalf("next = %q, want %q", resp.Next, rootPresentNext)
	}
	if _, err := os.Stat(filepath.Join(repo, ".gitlab", "ci", "verdict-review.yml")); err != nil {
		t.Fatalf("the owned pipeline did not land: %v", err)
	}
}

func TestRootPipelineIdenticalBytesReadAsKeep(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	mustWriteFile(t, filepath.Join(repo, ".gitlab-ci.yml"), mustRootFile(t))
	resp := mustRunInit(t, ciRequest(repo, gitlabTarget(t)))
	if resp.Data.RootStatus != statusKeep {
		t.Fatalf("root_status = %q, want %q", resp.Data.RootStatus, statusKeep)
	}
}

func TestRootPipelineRefusesASymlink(t *testing.T) {
	t.Parallel()
	assertRootPipelineRefused(t, plantSymlinkedRoot)
}

func TestRootPipelineRefusesADirectory(t *testing.T) {
	t.Parallel()
	assertRootPipelineRefused(t, plantDirectoryRoot)
}

func plantSymlinkedRoot(t *testing.T, repo string) {
	t.Helper()
	mustWriteFile(t, filepath.Join(repo, "elsewhere.yml"), mustRootFile(t))
	mustSymlink(t, filepath.Join(repo, "elsewhere.yml"), filepath.Join(repo, ".gitlab-ci.yml"))
}

func plantDirectoryRoot(t *testing.T, repo string) {
	t.Helper()
	mustMkdirAll(t, filepath.Join(repo, ".gitlab-ci.yml"))
}

func assertRootPipelineRefused(t *testing.T, plant func(t *testing.T, repo string)) {
	t.Helper()
	repo := t.TempDir()
	plant(t, repo)
	_, ref := Run(t.Context(), ciRequest(repo, gitlabTarget(t)))
	if ref == nil || ref.Code != codeInitFailed {
		t.Fatalf("refusal = %v, want init-failed", ref)
	}
	want := "init will not write .gitlab-ci.yml: the path is not a regular file"
	if ref.Message != want {
		t.Fatalf("refusal message = %q, want %q", ref.Message, want)
	}
	if _, err := os.Lstat(filepath.Join(repo, reviewDotName)); !os.IsNotExist(err) {
		t.Fatalf("the refused run created %s (err=%v)", reviewDotName, err)
	}
}

func TestPrintPlansBothFiles(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	var out bytes.Buffer
	req := ciRequest(repo, gitlabTarget(t))
	req.Print = true
	req.Human = &out
	resp := mustRunInit(t, req)
	assertPrintedData(t, resp.Data)
	assertPrintedSections(t, out.String())
	assertNothingWritten(t, repo)
}

func assertPrintedData(t *testing.T, data *Data) {
	t.Helper()
	if data.RootPath != ".gitlab-ci.yml" {
		t.Fatalf("root_path = %q, want .gitlab-ci.yml", data.RootPath)
	}
	if data.RootWorkflow != string(mustRootFile(t)) {
		t.Fatalf("root_workflow is not the rendered root pipeline:\n%s", data.RootWorkflow)
	}
	if data.IncludeSnippet != IncludeSnippet("gitlab") {
		t.Fatalf("include_snippet = %q", data.IncludeSnippet)
	}
	if data.Workflow == "" || len(data.Files) != 0 {
		t.Fatalf("printed files = %q, pipeline bytes = %d", data.Files, len(data.Workflow))
	}
}

func assertPrintedSections(t *testing.T, out string) {
	t.Helper()
	for _, want := range []string{
		"--- .gitlab/ci/verdict-review.yml (rendered) ---",
		"--- .gitlab-ci.yml (created only when absent; never overwritten) ---",
		"--- add this to an existing .gitlab-ci.yml ---",
		IncludeSnippet("gitlab"),
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("--print output carries no %q:\n%s", want, out)
		}
	}
}

func assertNothingWritten(t *testing.T, repo string) {
	t.Helper()
	for _, rel := range []string{".gitlab", ".gitlab-ci.yml", reviewDotName} {
		if _, err := os.Lstat(filepath.Join(repo, rel)); !os.IsNotExist(err) {
			t.Fatalf("--print created %s (err=%v)", rel, err)
		}
	}
}

func TestWorkflowStatusReportsKeepWithoutWriting(t *testing.T) {
	t.Parallel()
	for _, ci := range Providers() {
		repo := t.TempDir()
		mustMkdirAll(t, filepath.Join(repo, ci.dirs[1]))
		mustWriteFile(t, filepath.Join(repo, ci.path()), mustRender(t, ci))
		resp := mustRunInit(t, ciRequest(repo, ci))
		if resp.Data.WorkflowStatus != statusKeep {
			t.Fatalf("workflow_status = %q, want %q", resp.Data.WorkflowStatus, statusKeep)
		}
	}
}
