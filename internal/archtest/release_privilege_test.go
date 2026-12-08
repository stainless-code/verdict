package archtest

// Guard for what runs beside the rights that publish. A job that can write the
// repository or request an OIDC token installs the release tool and no other
// npm package, and compiles or packages none. The commands it runs sit in the
// workflow, in scripts/release.sh and in package.json, so all three are read.

import (
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// publisherInstall is the one npm install a privileged job may run.
var publisherInstall = []string{
	"      - name: Install the publisher",
	"        shell: bash",
	"        run: bun install --frozen-lockfile --ignore-scripts",
}

var (
	npmToolchain = regexp.MustCompile(`\b(?:bun (?:install|i|add|x)|npm (?:install|i|ci|add|exec)|pnpm|yarn|npx|bunx|tsc|vsce|ovsx)\b`)
	// What reaches the toolchain without naming it in the workflow.
	indirectBuild = regexp.MustCompile(`release\.sh (?:client|vsix|registries)\b|\./\.github/actions/`)
	shellFunction = regexp.MustCompile(`^([a-z_]+)\(\) \{`)
	shellWord     = regexp.MustCompile(`[a-z_]+`)
)

// TestPrivilegedJobsRunOnlyThePublisher fails when a job that can write or sign
// installs or builds npm code, beyond the one step that installs the publisher.
func TestPrivilegedJobsRunOnlyThePublisher(t *testing.T) {
	var holders []string
	for _, name := range []string{signingWorkflow, publishingWorkflow} {
		for id, job := range privilegedJobs(t, name) {
			holders = append(holders, name+" "+id)
			checkRunsOnlyThePublisher(t, name+" "+id, job)
		}
	}
	slices.Sort(holders)
	if want := []string{signingWorkflow + " " + signingJob}; !slices.Equal(holders, want) {
		t.Errorf("jobs holding contents: write or id-token: write = %q; want %q", holders, want)
	}
}

func privilegedJobs(t *testing.T, name string) map[string][]string {
	t.Helper()
	inherited := permissionsAt(uncommentedWorkflow(t, name), "")
	holders := map[string][]string{}
	for id, job := range workflowLines(t, name) {
		permissions := jobPermissions(job)
		if permissions == nil {
			permissions = inherited
		}
		if grantsToken(permissions) || slices.Contains(permissions, "contents: write") {
			holders[id] = job
		}
	}
	return holders
}

func checkRunsOnlyThePublisher(t *testing.T, id string, job []string) {
	t.Helper()
	installs := 0
	for _, step := range jobSteps(job) {
		step = slices.DeleteFunc(slices.Clone(step), func(line string) bool { return line == "" })
		if slices.Equal(step, publisherInstall) {
			installs++
			continue
		}
		checkStepBuildsNothing(t, id, step)
	}
	if installs != 1 {
		t.Errorf("%s runs the publisher install step %d times; want once:\n%s",
			id, installs, strings.Join(publisherInstall, "\n"))
	}
}

func checkStepBuildsNothing(t *testing.T, id string, step []string) {
	t.Helper()
	for _, line := range step {
		if npmToolchain.MatchString(line) || indirectBuild.MatchString(line) {
			t.Errorf("%s can write or sign and runs %q", id, strings.TrimSpace(line))
		}
	}
}

// TestPublisherInstallBringsOnlyThePublisher fails when the root manifest,
// which that install reads, names anything besides the release tool.
func TestPublisherInstallBringsOnlyThePublisher(t *testing.T) {
	manifest := rootManifest(t)
	for _, key := range []string{
		"dependencies", "optionalDependencies", "peerDependencies", "trustedDependencies", "workspaces",
	} {
		if _, ok := manifest[key]; ok {
			t.Errorf("package.json declares %q: the signing job would install or run more than the publisher", key)
		}
	}
	var dev map[string]string
	if err := json.Unmarshal(manifest["devDependencies"], &dev); err != nil {
		t.Fatalf("package.json devDependencies: %v", err)
	}
	if got := slices.Sorted(maps.Keys(dev)); !slices.Equal(got, []string{"@changesets/cli"}) {
		t.Errorf("package.json devDependencies = %q; want only @changesets/cli (a build tool belongs "+
			"in the package its read-only job installs)", got)
	}
}

func rootManifest(t *testing.T) map[string]json.RawMessage {
	t.Helper()
	var manifest map[string]json.RawMessage
	if err := json.Unmarshal([]byte(readRepoFile(t, moduleRoot(t), "package.json")), &manifest); err != nil {
		t.Fatalf("package.json: %v", err)
	}
	return manifest
}

// TestReleaseScriptBuildsNothingBesideTheRights follows the commands the
// signing job hands to the changesets action, and GoReleaser's config, and
// fails when one of them installs or builds npm code.
func TestReleaseScriptBuildsNothingBesideTheRights(t *testing.T) {
	requireSigningEntryPoints(t, releaseJobs(t)[signingJob])
	var scripts map[string]string
	if err := json.Unmarshal(rootManifest(t)["scripts"], &scripts); err != nil {
		t.Fatalf("package.json scripts: %v", err)
	}
	checkNoToolchain(t, "package.json scripts.version", []string{scripts["version"]})
	checkNoToolchain(t, ".goreleaser.yml", uncommentedLines(readRepoFile(t, moduleRoot(t), ".goreleaser.yml")))
	checkRunAllBuildsNothing(t)
}

// requireSigningEntryPoints keeps the guard on the commands the job runs.
func requireSigningEntryPoints(t *testing.T, job []string) {
	t.Helper()
	for _, want := range []string{
		"          version-script: bun run version",
		"          publish-script: scripts/release.sh",
	} {
		if !slices.Contains(job, want) {
			t.Fatalf("job %s lacks %q: this guard would follow the wrong commands", signingJob, strings.TrimSpace(want))
		}
	}
}

func checkRunAllBuildsNothing(t *testing.T) {
	t.Helper()
	functions := shellFunctions(readRepoFile(t, moduleRoot(t), "scripts/release.sh"))
	reached := reachedFrom(functions, "run_all")
	for _, want := range []string{"stage_tag", "stage_goreleaser", "stage_npm", "stage_tap"} {
		if !slices.Contains(reached, want) {
			t.Fatalf("run_all does not reach %s (reached %q): this guard would grade too little", want, reached)
		}
	}
	for _, name := range reached {
		checkNoToolchain(t, "scripts/release.sh "+name, functions[name])
	}
}

func checkNoToolchain(t *testing.T, where string, lines []string) {
	t.Helper()
	for _, line := range lines {
		if npmToolchain.MatchString(line) {
			t.Errorf("%s runs beside the write and signing rights: %q", where, strings.TrimSpace(line))
		}
	}
}

// uncommentedLines drops comment lines, and messages that only name a command.
func uncommentedLines(src string) []string {
	return slices.DeleteFunc(strings.Split(src, "\n"), func(line string) bool {
		trimmed := strings.TrimSpace(line)
		return strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, `die "`) ||
			strings.HasPrefix(trimmed, `echo "`)
	})
}

// shellFunctions returns each function's body. A heredoc may close a brace in
// the first column, so its lines are skipped.
func shellFunctions(src string) map[string][]string {
	functions := map[string][]string{}
	current, heredoc := "", false
	for _, line := range uncommentedLines(src) {
		switch {
		case heredoc:
			heredoc = line != "EOF"
		case current == "":
			if m := shellFunction.FindStringSubmatch(line); m != nil {
				current = m[1]
			}
		case line == "}":
			current = ""
		default:
			heredoc = strings.Contains(line, "<<'EOF'")
			functions[current] = append(functions[current], line)
		}
	}
	return functions
}

// reachedFrom names the functions a call to entry can run.
func reachedFrom(functions map[string][]string, entry string) []string {
	reached := []string{entry}
	for i := 0; i < len(reached); i++ {
		for _, word := range shellWord.FindAllString(strings.Join(functions[reached[i]], "\n"), -1) {
			if _, ok := functions[word]; ok && !slices.Contains(reached, word) {
				reached = append(reached, word)
			}
		}
	}
	return reached
}

// TestReleaseTakesTheBuiltClient fails when the signing job stops waiting for
// the job that compiles the client, or stops handing its files to release.sh.
func TestReleaseTakesTheBuiltClient(t *testing.T) {
	release := releaseJobs(t)[signingJob]
	for _, want := range []string{
		"    needs: [client, vsix]",
		"          name: client",
		"          path: ${{ runner.temp }}/client",
		"          VERDICT_CLIENT_DIR: ${{ runner.temp }}/client",
	} {
		if !slices.Contains(release, want) {
			t.Errorf("release job lacks %q", strings.TrimSpace(want))
		}
	}
}
