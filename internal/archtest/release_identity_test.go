package archtest

// Guard for who can sign a release. A signing certificate names the workflow
// file of the job that asked for it (Fulcio takes job_workflow_ref), and the
// installers accept release.yml on main. So every job of that file that can
// request an OIDC token can sign a checksums.txt users accept, while a job of a
// called workflow is named after the called file instead.

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const (
	signingWorkflow = "release.yml"
	signingJob      = "release"
	localWorkflow   = "    uses: ./.github/workflows/"
)

// TestReleaseTokenStaysWithTheSigningJob fails when release.yml gives an OIDC
// token to a second job that runs steps, or to every job at once.
func TestReleaseTokenStaysWithTheSigningJob(t *testing.T) {
	if grantsToken(permissionsAt(uncommentedWorkflow(t, signingWorkflow), "")) {
		t.Error("release.yml grants id-token: write to the whole workflow: a new job would sign by default")
	}
	jobs := tokenJobs(t, signingWorkflow)
	if _, ok := jobs[signingJob]; !ok {
		t.Fatal("the release job requests no token: this guard would grade nothing")
	}
	delete(jobs, signingJob)
	for id, job := range jobs {
		// A calling job runs nothing itself: its grant only caps the called file.
		if !hasLocalCall(job) || slices.Contains(job, "    steps:") {
			t.Errorf("job %q holds id-token: write in release.yml; only %q may run steps with it", id, signingJob)
		}
	}
}

// TestOnlyTheSigningJobMintsTheInstallerIdentity fails when a token any other
// job can request would be certified under a name the installers accept.
func TestOnlyTheSigningJobMintsTheInstallerIdentity(t *testing.T) {
	got := installerSigners(t)
	if want := []string{signingWorkflow + " " + signingJob}; !slices.Equal(got, want) {
		t.Errorf("jobs that can request a certificate the installers accept = %q; want %q", got, want)
	}
}

// installerSigners lists, as "file job", every job whose token would be
// certified under a name the installers accept.
func installerSigners(t *testing.T) []string {
	t.Helper()
	cosign := readContractCosign(t)
	identity := regexp.MustCompile(cosign.IdentityRegexp)
	// The SAN is the repository URL, the workflow path and the ref.
	repoURL, path, _ := strings.Cut(cosign.Identity, "/.github/workflows/")
	_, ref, _ := strings.Cut(path, "@")
	var signers []string
	for _, name := range workflowFiles(t) {
		for id, job := range tokenJobs(t, name) {
			san := repoURL + "/.github/workflows/" + certifiedFile(name, job) + "@" + ref
			if identity.MatchString(san) {
				signers = append(signers, name+" "+id)
			}
		}
	}
	slices.Sort(signers)
	return signers
}

// certifiedFile is the workflow file a certificate would name for this job's
// token: the called one when the job calls a workflow.
func certifiedFile(workflow string, job []string) string {
	for _, line := range job {
		if target, ok := strings.CutPrefix(line, "    uses: "); ok {
			file, _, _ := strings.Cut(filepath.Base(target), "@")
			return file
		}
	}
	return workflow
}

func hasLocalCall(job []string) bool {
	return slices.ContainsFunc(job, func(line string) bool {
		return strings.HasPrefix(line, localWorkflow)
	})
}

// tokenJobs returns the jobs of one workflow that can request an OIDC token, by
// their own permissions or, declaring none, the workflow's.
func tokenJobs(t *testing.T, name string) map[string][]string {
	t.Helper()
	lines := uncommentedWorkflow(t, name)
	inherited := permissionsAt(lines, "")
	jobs := workflowJobs(t, name, strings.Join(lines, "\n"))
	checkEveryGrantIsRead(t, name, lines, jobs)
	holders := map[string][]string{}
	for id, job := range jobs {
		permissions := jobPermissions(job)
		if permissions == nil {
			permissions = inherited
		}
		if grantsToken(permissions) {
			holders[id] = job
		}
	}
	return holders
}

// checkEveryGrantIsRead fails on a token grant written in a form permissionsAt
// does not read, which would otherwise pass unseen.
func checkEveryGrantIsRead(t *testing.T, name string, lines []string, jobs map[string][]string) {
	t.Helper()
	declared := [][]string{permissionsAt(lines, "")}
	for _, job := range jobs {
		declared = append(declared, jobPermissions(job))
	}
	read := countIf(declared, grantsToken)
	mentions := countIf(lines, func(line string) bool {
		return strings.Contains(line, "id-token") || strings.Contains(line, "write-all")
	})
	if mentions != read {
		t.Errorf("%s spells a token grant this guard cannot read (%d lines, %d read)", name, mentions, read)
	}
}

func countIf[T any](items []T, match func(T) bool) int {
	n := 0
	for _, item := range items {
		if match(item) {
			n++
		}
	}
	return n
}

func grantsToken(permissions []string) bool {
	return slices.Contains(permissions, "id-token: write") || slices.Contains(permissions, "write-all")
}

// permissionsAt returns the permissions declared at one indent, as a block or
// a single value, or nil when none is declared there.
func permissionsAt(lines []string, indent string) []string {
	key := indent + "permissions:"
	at := slices.IndexFunc(lines, func(line string) bool { return strings.HasPrefix(line, key) })
	if at < 0 {
		return nil
	}
	if value := strings.TrimSpace(strings.TrimPrefix(lines[at], key)); value != "" {
		return []string{value}
	}
	permissions := []string{}
	for _, entry := range lines[at+1:] {
		if !strings.HasPrefix(entry, indent+"  ") {
			break
		}
		permissions = append(permissions, strings.TrimSpace(entry))
	}
	return permissions
}

// uncommentedWorkflow returns a workflow's lines without the comment lines.
func uncommentedWorkflow(t *testing.T, name string) []string {
	t.Helper()
	src := readRepoFile(t, moduleRoot(t), ".github/workflows/"+name)
	return slices.DeleteFunc(strings.Split(src, "\n"), func(line string) bool {
		return strings.HasPrefix(strings.TrimSpace(line), "#")
	})
}

func workflowFiles(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(moduleRoot(t), ".github", "workflows"))
	if err != nil {
		t.Fatalf("read workflows: %v", err)
	}
	var names []string
	for _, entry := range entries {
		if !entry.IsDir() && isWorkflowFile(entry.Name()) {
			names = append(names, entry.Name())
		}
	}
	return names
}
