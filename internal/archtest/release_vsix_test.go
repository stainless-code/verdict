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

// TestReleaseBuildJobsHoldNothing fails when a job that runs a third-party
// build tool gains a write scope, a secret, an environment or a kept
// credential.
func TestReleaseBuildJobsHoldNothing(t *testing.T) {
	jobs := releaseJobs(t)
	for _, id := range []string{"client", "vsix"} {
		checkBuildJobHoldsNothing(t, id, jobs[id])
	}
}

func checkBuildJobHoldsNothing(t *testing.T, id string, job []string) {
	t.Helper()
	if !slices.Contains(job, "        run: scripts/release.sh "+id) {
		t.Fatalf("release.yml job %s no longer runs `scripts/release.sh %s`: this guard would grade nothing", id, id)
	}
	if got := jobPermissions(job); !slices.Equal(got, []string{"contents: read"}) {
		t.Errorf("job %s permissions = %q; want exactly contents: read", id, got)
	}
	joined := strings.Join(job, "\n")
	for _, banned := range []string{"secrets.", "github.token", "environment:", "id-token"} {
		if strings.Contains(joined, banned) {
			t.Errorf("job %s mentions %q: it runs third-party code and must hold nothing", id, banned)
		}
	}
	if !strings.Contains(joined, "persist-credentials: false") {
		t.Errorf("job %s keeps the checkout credential on disk beside third-party code", id)
	}
}

// TestReleaseWriteJobsInstallNoExtension fails when a job that can write the
// repository installs the extension's packages, or any set it does not need.
func TestReleaseWriteJobsInstallNoExtension(t *testing.T) {
	jobs := releaseJobs(t)
	writers := writingJobs(t)
	if !slices.Equal(writers, []string{"release"}) {
		t.Errorf("release.yml jobs holding contents: write = %q; want only release", writers)
	}
	for _, id := range writers {
		checkInstallsNoExtension(t, id, strings.Join(jobs[id], "\n"))
	}
}

// TestReleasePublishersKeepTheirLimits fails when the job that runs the
// registry publishers gains a scope, leaves its environment or keeps a
// credential, or when the call to it hands over more than it names.
func TestReleasePublishersKeepTheirLimits(t *testing.T) {
	caller := releaseJobs(t)["extension-registries"]
	checkPublisherJob(t, "extension-registries", caller,
		"    needs: release",
		localWorkflow+publishingWorkflow,
	)
	checkPublisherJob(t, "publish", workflowLines(t, publishingWorkflow)["publish"],
		"    environment: marketplace",
		"          persist-credentials: false",
		"        run: scripts/release.sh registries",
	)
	if strings.Contains(strings.Join(caller, "\n"), "secrets: inherit") {
		t.Error("job extension-registries passes every secret to the job that runs the publishers")
	}
}

func checkPublisherJob(t *testing.T, id string, job []string, wants ...string) {
	t.Helper()
	limits := []string{"contents: read"}
	if got := jobPermissions(job); !slices.Equal(got, limits) {
		t.Errorf("job %q permissions = %q; want %q", id, got, limits)
	}
	for _, want := range wants {
		if !slices.Contains(job, want) {
			t.Errorf("job %q lacks %q", id, strings.TrimSpace(want))
		}
	}
}

// writingJobs names release.yml's jobs that can write the repository.
func writingJobs(t *testing.T) []string {
	t.Helper()
	var writers []string
	for id, permissions := range grantedJobs(t, signingWorkflow) {
		if slices.Contains(permissions, "contents: write") || slices.Contains(permissions, "write-all") {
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
		"vsce", "ovsx",
	} {
		if strings.Contains(job, installer) {
			t.Errorf("job %q holds contents: write and runs %q", id, installer)
		}
	}
}

// TestReleaseSigningJobsRestoreNoCache fails when a job whose output is signed
// or published restores an Actions cache, which any job on main can write.
func TestReleaseSigningJobsRestoreNoCache(t *testing.T) {
	for _, name := range []string{signingWorkflow, publishingWorkflow} {
		checkWorkflowRestoresNoCache(t, name)
	}
}

func checkWorkflowRestoresNoCache(t *testing.T, name string) {
	t.Helper()
	graded := 0
	for id, job := range workflowLines(t, name) {
		for _, step := range jobSteps(job) {
			graded += checkStepRestoresNoCache(t, id, step)
		}
	}
	if graded == 0 {
		t.Fatalf("no setup step found in %s: the guard would pass on nothing", name)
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
		"    needs: [client, vsix]",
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
	return workflowLines(t, "release.yml")
}

// workflowLines returns one workflow's jobs without their comment lines.
func workflowLines(t *testing.T, name string) map[string][]string {
	t.Helper()
	return workflowJobs(t, name, strings.Join(uncommentedWorkflow(t, name), "\n"))
}

// jobPermissions returns a job's own permissions, or nil when it inherits the
// workflow's.
func jobPermissions(job []string) []string {
	return permissionsAt(job, "    ")
}

// jobSteps splits a job's step sequence at each item.
func jobSteps(job []string) [][]string {
	var steps [][]string
	for _, span := range stepSpans(job) {
		steps = append(steps, job[span[0]:span[1]])
	}
	return steps
}

// stepSpans returns each step of a job as a [start, end) range of its lines.
// The sequence follows the job's own `steps:` key and takes its indent from its
// first item, so a sequence at the key's indent or deeper reads the same. A
// line after the sequence lands in its last step, so nothing goes ungraded.
func stepSpans(job []string) [][2]int {
	at := stepsKey(job)
	if at < 0 || !isSequenceItem(firstFilledLine(job[at+1:])) {
		return nil
	}
	seq := indentOf(firstFilledLine(job[at+1:]))
	var spans [][2]int
	for i := at + 1; i < len(job); i++ {
		if indentOf(job[i]) == seq && isSequenceItem(job[i]) {
			spans = append(spans, [2]int{i, len(job)})
		}
	}
	for k := 1; k < len(spans); k++ {
		spans[k-1][1] = spans[k][0]
	}
	return spans
}

// stepsKey returns the index of the job's `steps:` key, at the indent of the
// job's first key, or -1.
func stepsKey(job []string) int {
	indent := indentOf(firstFilledLine(job))
	for i, line := range job {
		if indentOf(line) == indent && bareLine(line) == "steps:" {
			return i
		}
	}
	return -1
}

// firstFilledLine returns the first line that holds anything, or "".
func firstFilledLine(lines []string) string {
	for _, line := range lines {
		if strings.TrimSpace(line) != "" {
			return line
		}
	}
	return ""
}

// bareLine drops a line's trailing comment and surrounding space.
func bareLine(line string) string {
	return strings.TrimSpace(trailingComment.ReplaceAllString(line, ""))
}

func isSequenceItem(line string) bool {
	item := strings.TrimLeft(line, " ")
	return item == "-" || strings.HasPrefix(item, "- ")
}

func indentOf(line string) int {
	return len(line) - len(strings.TrimLeft(line, " "))
}
