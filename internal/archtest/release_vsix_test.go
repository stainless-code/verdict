package archtest

// Guard for how the VS Code extension reaches a release. Packaging it installs
// third-party npm code, which once ran beside a token that could replace release
// assets and push refs, and the file it made sat outside the signed checksums.
// What the stages do with the file is graded by evals/cases/release-vscode.sh;
// this file pins who may do what, which only the YAML says.

import (
	"slices"
	"strings"
	"testing"
)

// vsixGlob is the GoReleaser entry that names the packaged extension.
const vsixGlob = `    - glob: "{{ .Env.VERDICT_VSIX }}"`

// TestReleaseVSIXBuildHoldsNothing fails when the job that packages the
// extension gains a write scope, a secret, an environment or a kept credential.
func TestReleaseVSIXBuildHoldsNothing(t *testing.T) {
	job := releaseJobs(t)["vsix"]
	if !slices.Contains(job, "        run: scripts/release.sh vsix") {
		t.Fatal("release.yml job vsix no longer runs `scripts/release.sh vsix`: this guard would grade nothing")
	}
	if got := jobPermissions(job); !slices.Equal(got, []string{"contents: read"}) {
		t.Errorf("job vsix permissions = %q; want exactly contents: read", got)
	}
	joined := strings.Join(job, "\n")
	for _, banned := range []string{"secrets.", "github.token", "environment:", "id-token"} {
		if strings.Contains(joined, banned) {
			t.Errorf("job vsix mentions %q: it runs third-party code and must hold nothing", banned)
		}
	}
	if !strings.Contains(joined, "persist-credentials: false") {
		t.Error("job vsix keeps the checkout credential on disk beside third-party code")
	}
}

// TestReleaseWriteJobsInstallNoExtension fails when a job that can write the
// repository installs the extension's packages, or any set it does not need.
func TestReleaseWriteJobsInstallNoExtension(t *testing.T) {
	jobs := releaseJobs(t)
	writers := writingJobs(t, jobs)
	if !slices.Equal(writers, []string{"release"}) {
		t.Errorf("release.yml jobs holding contents: write = %q; want only release", writers)
	}
	for _, id := range writers {
		checkInstallsNoExtension(t, id, strings.Join(jobs[id], "\n"))
	}
	registries := jobPermissions(jobs["extension-registries"])
	if !slices.Equal(registries, []string{"contents: read", "id-token: write"}) {
		t.Errorf("job extension-registries permissions = %q; want contents: read and id-token: write", registries)
	}
}

// writingJobs names the jobs that can write the repository, by their own
// permissions or, declaring none, the workflow's.
func writingJobs(t *testing.T, jobs map[string][]string) []string {
	t.Helper()
	workflow := readRepoFile(t, moduleRoot(t), ".github/workflows/release.yml")
	var inherited []string
	for _, line := range topLevelBlock(strings.Split(workflow, "\n"), "permissions") {
		inherited = append(inherited, strings.TrimSpace(line))
	}
	var writers []string
	for id, job := range jobs {
		permissions := jobPermissions(job)
		if permissions == nil {
			permissions = inherited
		}
		if slices.Contains(permissions, "contents: write") {
			writers = append(writers, id)
		}
	}
	slices.Sort(writers)
	return writers
}

func checkInstallsNoExtension(t *testing.T, id, job string) {
	t.Helper()
	for _, installer := range []string{
		"release.sh vsix", "release.sh registries", "clients/vscode", "./.github/actions/setup",
	} {
		if strings.Contains(job, installer) {
			t.Errorf("job %q holds contents: write and runs %q", id, installer)
		}
	}
}

// TestReleaseSigningJobsRestoreNoCache fails when a job whose output is signed
// or published restores an Actions cache, which any job on main can write.
func TestReleaseSigningJobsRestoreNoCache(t *testing.T) {
	graded := 0
	for id, job := range releaseJobs(t) {
		for _, step := range jobSteps(job) {
			graded += checkStepRestoresNoCache(t, id, step)
		}
	}
	if graded == 0 {
		t.Fatal("no setup step found in release.yml: the guard would pass on nothing")
	}
}

// checkStepRestoresNoCache returns how many cache settings it graded.
func checkStepRestoresNoCache(t *testing.T, id string, step []string) int {
	t.Helper()
	joined := strings.Join(step, "\n")
	if strings.Contains(joined, "actions/cache") || strings.Contains(joined, "./.github/actions/") {
		t.Errorf("job %q restores a cache or runs a composite action this guard cannot read:\n%s", id, joined)
	}
	graded := 0
	for action, setting := range map[string]string{
		"actions/setup-go@":   "          cache: false",
		"oven-sh/setup-bun@":  "          no-cache: true",
		"actions/setup-node@": "          package-manager-cache: false",
	} {
		if !strings.Contains(joined, action) {
			continue
		}
		graded++
		if !slices.Contains(step, setting) {
			t.Errorf("job %q: %s step lacks %q", id, action, strings.TrimSpace(setting))
		}
	}
	return graded
}

// TestReleaseSignsVSIX fails when the packaged extension stops reaching the
// release job, the release assets, or the checksums that are signed.
func TestReleaseSignsVSIX(t *testing.T) {
	checkReleaseJobTakesVSIX(t, releaseJobs(t)["release"])
	root := moduleRoot(t)
	config := strings.Split(readRepoFile(t, root, ".goreleaser.yml"), "\n")
	for _, section := range []string{"checksum", "release"} {
		if !slices.Contains(topLevelBlock(config, section), vsixGlob) {
			t.Errorf(".goreleaser.yml %s.extra_files does not list the .vsix", section)
		}
	}
	checkVSIXName(t, root)
}

func checkReleaseJobTakesVSIX(t *testing.T, release []string) {
	t.Helper()
	for _, want := range []string{
		"    needs: vsix",
		"          path: ${{ runner.temp }}/vsix",
		"          VERDICT_VSIX_DIR: ${{ runner.temp }}/vsix",
	} {
		if !slices.Contains(release, want) {
			t.Errorf("release job lacks %q", strings.TrimSpace(want))
		}
	}
}

// checkVSIXName holds the packager to the name the contract publishes.
func checkVSIXName(t *testing.T, root string) {
	t.Helper()
	const published = `"vsix": "verdict-{version}.vsix"`
	const packaged = "`verdict-${version}.vsix`"
	if !strings.Contains(readRepoFile(t, root, "release/contract.json"), published) {
		t.Errorf("release/contract.json lacks %s", published)
	}
	if !strings.Contains(readRepoFile(t, root, "clients/vscode/scripts/package.mjs"), packaged) {
		t.Errorf("package.mjs does not write %s", packaged)
	}
}

// releaseJobs returns release.yml's jobs without their comment lines.
func releaseJobs(t *testing.T) map[string][]string {
	t.Helper()
	jobs := workflowJobs(t, "release.yml", readRepoFile(t, moduleRoot(t), ".github/workflows/release.yml"))
	for id, job := range jobs {
		jobs[id] = slices.DeleteFunc(job, func(line string) bool {
			return strings.HasPrefix(strings.TrimSpace(line), "#")
		})
	}
	return jobs
}

// jobPermissions returns a job's own permission lines, or nil when it
// inherits the workflow's.
func jobPermissions(job []string) []string {
	start := slices.Index(job, "    permissions:")
	if start < 0 {
		return nil
	}
	var permissions []string
	for _, line := range job[start+1:] {
		if !strings.HasPrefix(line, "      ") {
			break
		}
		permissions = append(permissions, strings.TrimSpace(line))
	}
	return permissions
}

// jobSteps splits a job's lines at each step marker.
func jobSteps(job []string) [][]string {
	var steps [][]string
	for _, line := range job {
		switch {
		case strings.HasPrefix(line, "      - "):
			steps = append(steps, []string{line})
		case len(steps) > 0:
			steps[len(steps)-1] = append(steps[len(steps)-1], line)
		}
	}
	return steps
}
