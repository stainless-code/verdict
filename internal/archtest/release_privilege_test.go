package archtest

import (
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var privilegedSteps = []string{
	`      - name: Checkout repository
        uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1
        with:
          fetch-depth: 0
          persist-credentials: false`,
	`      - name: Setup Bun
        uses: oven-sh/setup-bun@0c5077e51419868618aeaa5fe8019c62421857d6
        with:
          bun-version: 1.4.4
          no-cache: true`,
	`      - name: Install the publisher
        shell: bash
        run: bun install --frozen-lockfile --ignore-scripts`,
	`      - name: Setup Node + npm for trusted publishing
        uses: actions/setup-node@8fccf151e3ba8038c300f83b40c8fd1e94f9c5ce
        with:
          node-version: "24"
          registry-url: "https://registry.npmjs.org"
          package-manager-cache: false`,
	`      - name: Setup Go (GoReleaser builds the binary)
        uses: actions/setup-go@d8cbb8045d7f43706b9177cceb36c1f91a6644d5
        with:
          go-version-file: go.mod
          cache: false`,
	`      - name: Install GoReleaser (pinned)
        shell: bash
        run: |
          GOBIN="${{ runner.temp }}/grbin" go install "github.com/goreleaser/goreleaser/v2@v2.19.0"
          echo "${{ runner.temp }}/grbin" >> "$GITHUB_PATH"`,
	`      - name: Install Syft (pinned, per-archive SPDX SBOMs)
        shell: bash
        run: |
          GOBIN="${{ runner.temp }}/grbin" go install "github.com/anchore/syft/cmd/syft@v1.56.0"
          echo "${{ runner.temp }}/grbin" >> "$GITHUB_PATH"`,
	`      - name: Install Cosign
        uses: sigstore/cosign-installer@881c63bd87e38389154debd8331404ce7ca8a3ab
        with:
          cosign-release: v3.0.6`,
	`      - name: Download the built client
        uses: actions/download-artifact@9000827ccba6bdab643e8b6fd33ac0654aef8333
        with:
          name: client
          path: ${{ runner.temp }}/client`,
	`      - name: Download the packaged extension
        if: needs.vsix.outputs.built == 'true'
        uses: actions/download-artifact@9000827ccba6bdab643e8b6fd33ac0654aef8333
        with:
          name: vsix
          path: ${{ runner.temp }}/vsix`,
	`      - name: Decide whether Changesets will create a version PR
        id: release-mode
        shell: bash
        run: |
          set -euo pipefail
          bun -e '
          import { appendFileSync } from "node:fs"
          import { readPreState } from "@changesets/pre"
          import { readChangesets } from "@changesets/read"
          const preState = await readPreState(process.cwd())
          let changesets = await readChangesets(process.cwd())
          if (preState?.mode === "pre") {
            changesets = changesets.filter((changeset) => !changeset.id.startsWith("pre/"))
          }
          const hasChangesets = changesets.length !== 0
          const hasNonEmptyChangesets = changesets.some((changeset) => changeset.releases.length > 0)
          appendFileSync(process.env.GITHUB_OUTPUT, "version=" + (hasChangesets && hasNonEmptyChangesets) + "\n")
          '`,
	`      - name: Require Release GitHub App credentials
        if: steps.release-mode.outputs.version == 'true'
        shell: bash
        env:
          RELEASE_APP_CLIENT_ID: ${{ vars.RELEASE_APP_CLIENT_ID }}
          RELEASE_APP_PRIVATE_KEY: ${{ secrets.RELEASE_APP_PRIVATE_KEY }}
        run: |
          if [ -z "$RELEASE_APP_CLIENT_ID" ] || [ -z "$RELEASE_APP_PRIVATE_KEY" ]; then
            echo "::error::Missing vars.RELEASE_APP_CLIENT_ID (and secret RELEASE_APP_PRIVATE_KEY) on the release environment. See CONTRIBUTING.md § Releases."
            exit 1
          fi`,
	`      - name: Create GitHub App token for version PR
        id: app-token
        if: steps.release-mode.outputs.version == 'true'
        uses: actions/create-github-app-token@bcd2ba49218906704ab6c1aa796996da409d3eb1
        with:
          client-id: ${{ vars.RELEASE_APP_CLIENT_ID }}
          private-key: ${{ secrets.RELEASE_APP_PRIVATE_KEY }}
          permission-contents: write
          permission-pull-requests: write`,
	`      - name: Create Release Pull Request or Publish to npm
        id: changesets
        uses: changesets/action@ae32849d5ba541f9ae29e40e22a623bc13562f51
        with:
          github-token: ${{ steps.release-mode.outputs.version == 'true' && steps.app-token.outputs.token || secrets.GITHUB_TOKEN }}
          version-script: bun run version
          publish-script: scripts/release.sh
          pr-title: "chore: version packages"
          commit-message: "chore: version packages"
          create-github-releases: false
        env:
          GITHUB_TOKEN: ${{ steps.release-mode.outputs.version == 'true' && steps.app-token.outputs.token || secrets.GITHUB_TOKEN }}
          TAP_GITHUB_TOKEN: ${{ secrets.TAP_GITHUB_TOKEN }}
          TAP_PUSH: ${{ vars.TAP_PUSH }}
          VERDICT_CLIENT_DIR: ${{ runner.temp }}/client
          VERDICT_VSIX_DIR: ${{ runner.temp }}/vsix`,
	`      - name: Check whether the release belongs to this commit
        id: release
        shell: bash
        run: |
          set -euo pipefail
          tag="v$(node -p "require('./package.json').version")"
          commit="$(git rev-parse -q --verify "refs/tags/$tag^{commit}" || true)"
          if [ "$commit" = "$GITHUB_SHA" ]; then current=true; else current=false; fi
          echo "current=$current" >> "$GITHUB_OUTPUT"`,
	`      - name: Verify the published checksums signature
        if: steps.release.outputs.current == 'true'
        shell: bash
        env:
          GH_TOKEN: ${{ secrets.GITHUB_TOKEN }}
        run: |
          set -euo pipefail
          version="$(node -p "require('./package.json').version")"
          dir="$RUNNER_TEMP/signed"
          mkdir -p "$dir"
          gh release download "v$version" --repo "$GITHUB_REPOSITORY" --dir "$dir" \
            --pattern checksums.txt --pattern checksums.txt.sigstore.json \
            --pattern commit.txt --clobber
          if [ "$(cat "$dir/commit.txt")" != "$GITHUB_SHA" ]; then
            echo "::error::commit.txt of v$version does not name $GITHUB_SHA"
            exit 1
          fi
          cosign verify-blob \
            --bundle "$dir/checksums.txt.sigstore.json" \
            --certificate-identity "https://github.com/stainless-code/verdict/.github/workflows/release.yml@refs/heads/main" \
            --certificate-oidc-issuer "https://token.actions.githubusercontent.com" \
            --certificate-github-workflow-trigger push \
            --certificate-github-workflow-sha "$(cat "$dir/commit.txt")" \
            "$dir/checksums.txt"
          echo "release: checksums.txt signature verified against release.yml@refs/heads/main"`,
	`      - name: Attest build provenance
        if: steps.release.outputs.current == 'true'
        uses: actions/attest-build-provenance@4d101475d8b20a2381f78447822ac1eab6504dd8
        with:
          subject-path: ${{ runner.temp }}/signed/checksums.txt`,
}

func TestVersionPRUsesScopedReleaseAppToken(t *testing.T) {
	lines := uncommentedWorkflow(t, signingWorkflow)
	workflow := strings.Join(lines, "\n")
	for _, want := range []string{
		"      - name: Create GitHub App token for version PR\n" +
			"        id: app-token\n" +
			"        if: steps.release-mode.outputs.version == 'true'\n" +
			"        uses: actions/create-github-app-token@bcd2ba49218906704ab6c1aa796996da409d3eb1 # v3.2.0\n" +
			"        with:\n" +
			"          client-id: ${{ vars.RELEASE_APP_CLIENT_ID }}\n" +
			"          private-key: ${{ secrets.RELEASE_APP_PRIVATE_KEY }}\n" +
			"          permission-contents: write\n" +
			"          permission-pull-requests: write",
		"GITHUB_TOKEN: ${{ steps.release-mode.outputs.version == 'true' && steps.app-token.outputs.token || secrets.GITHUB_TOKEN }}",
		"github-token: ${{ steps.release-mode.outputs.version == 'true' && steps.app-token.outputs.token || secrets.GITHUB_TOKEN }}",
	} {
		if !strings.Contains(workflow, want) {
			t.Errorf("release.yml does not pin the version-only App token and publish fallback; missing:\n%s", want)
		}
	}
}

func TestReleaseModeMatchesPinnedChangesetsAction(t *testing.T) {
	manifest := rootManifest(t)
	var dev map[string]string
	if err := json.Unmarshal(manifest["devDependencies"], &dev); err != nil {
		t.Fatalf("package.json devDependencies: %v", err)
	}
	for name, want := range map[string]string{
		"@changesets/pre":  "3.0.0",
		"@changesets/read": "1.0.1",
	} {
		if got := dev[name]; got != want {
			t.Errorf("package.json devDependencies[%q] = %q; want %q to match the mode probe's pinned Changesets packages", name, got, want)
		}
	}
	workflow := strings.Join(uncommentedWorkflow(t, signingWorkflow), "\n")
	if want := "uses: changesets/action@ae32849d5ba541f9ae29e40e22a623bc13562f51 # v2.1.2"; !strings.Contains(workflow, want) {
		t.Errorf("release.yml no longer pins %q; its bundle is the other half of the mode-rule equality", want)
	}
}

var (
	releaseWorkflows = []string{signingWorkflow, publishingWorkflow}

	workflowKey      = regexp.MustCompile(`^(?:name|on|concurrency|permissions|jobs):(?: |$)`)
	jobKey           = regexp.MustCompile(`^    (?:name|needs|runs-on|timeout-minutes|environment|permissions|outputs|steps|uses|secrets):(?: |$)`)
	permissionEntry  = regexp.MustCompile(`^[a-z-]+: (?:read|write|none)$`)
	privilegedJobKey = regexp.MustCompile(`^    (?:name|needs|runs-on|timeout-minutes|environment|permissions):(?: |$)`)
)

func TestPrivilegedJobsRunOnlyPinnedSteps(t *testing.T) {
	holders, steps := privilegedRuns(t)
	if want := []string{signingWorkflow + " " + signingJob}; !slices.Equal(holders, want) {
		t.Errorf("jobs holding contents: write or id-token: write = %q; want %q", holders, want)
	}
	for _, step := range missingFrom(privilegedSteps, steps) {
		t.Errorf("a job that can write or sign runs a step this guard does not know. Move the work "+
			"to a job with contents: read, or add the step to privilegedSteps in review:\n%s", step)
	}
	for _, step := range missingFrom(steps, privilegedSteps) {
		t.Errorf("privilegedSteps allows a step no job runs; remove or update it:\n%s", step)
	}
}

func privilegedRuns(t *testing.T) (holders, steps []string) {
	t.Helper()
	for _, name := range releaseWorkflows {
		jobs := workflowLines(t, name)
		for id, permissions := range grantedJobs(t, name) {
			if !canPublish(permissions) {
				continue
			}
			holders = append(holders, name+" "+id)
			steps = append(steps, pinnableSteps(t, name+" "+id, jobs[id])...)
		}
	}
	slices.Sort(holders)
	return holders, steps
}

func missingFrom(have, want []string) []string {
	return slices.DeleteFunc(slices.Clone(want), func(item string) bool {
		return slices.Contains(have, item)
	})
}

func canPublish(permissions []string) bool {
	return grantsToken(permissions) || slices.Contains(permissions, "contents: write")
}

func grantedJobs(t *testing.T, name string) map[string][]string {
	t.Helper()
	inherited := permissionsAt(uncommentedWorkflow(t, name), "")
	granted := map[string][]string{}
	for id, job := range workflowLines(t, name) {
		granted[id] = jobPermissions(job)
		if granted[id] == nil {
			granted[id] = inherited
		}
	}
	return granted
}

func pinnableSteps(t *testing.T, where string, job []string) []string {
	t.Helper()
	job = slices.DeleteFunc(slices.Clone(job), func(line string) bool { return strings.TrimSpace(line) == "" })
	at := slices.Index(job, "    steps:")
	if at < 0 || at+1 >= len(job) || !strings.HasPrefix(job[at+1], "      - ") {
		t.Fatalf("%s: can write or sign and has no step list this guard can read", where)
	}
	checkPrivilegedJobKeys(t, where, job[:at])
	var steps []string
	for _, step := range jobSteps(job[at:]) {
		steps = append(steps, pinnedForm(step))
	}
	return steps
}

func pinnedForm(step []string) string {
	lines := slices.Clone(step)
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "uses: ") {
			lines[i] = trailingComment.ReplaceAllString(line, "")
		}
	}
	return strings.Join(lines, "\n")
}

func checkPrivilegedJobKeys(t *testing.T, where string, head []string) {
	t.Helper()
	for _, line := range head {
		if !strings.HasPrefix(line, "      ") && !privilegedJobKey.MatchString(line) {
			t.Errorf("%s: can write or sign and declares %q, which could change what its steps run",
				where, strings.TrimSpace(line))
		}
	}
}

func TestReleaseWorkflowsStayReadable(t *testing.T) {
	for _, name := range releaseWorkflows {
		lines := uncommentedWorkflow(t, name)
		for _, line := range unreadableLines(lines) {
			t.Errorf("%s: this guard cannot read the line %q", name, line)
		}
		checkPermissionsAreReadable(t, name, permissionsAt(lines, ""))
		for id, job := range workflowLines(t, name) {
			checkPermissionsAreReadable(t, name+" "+id, jobPermissions(job))
		}
	}
}

func unreadableLines(lines []string) []string {
	var unread []string
	inJobs, jobOpened := false, false
	blank := func(line string) bool { return strings.TrimSpace(line) == "" }
	for _, line := range slices.DeleteFunc(slices.Clone(lines), blank) {
		indent := len(line) - len(strings.TrimLeft(line, " "))
		inJobs = line == "jobs:" || (inJobs && indent > 0)
		if misread(line, indent, inJobs, jobOpened) {
			unread = append(unread, line)
		}
		jobOpened = inJobs && indent == 2
	}
	return unread
}

func misread(line string, indent int, inJobs, jobOpened bool) bool {
	return (jobOpened && indent != 4) || !isReadableLine(line, indent, inJobs)
}

func isReadableLine(line string, indent int, inJobs bool) bool {
	switch {
	case indent == 0:
		return workflowKey.MatchString(line)
	case !inJobs || indent > 4:
		return true
	case indent == 2:
		_, ok := jobID(line)
		return ok
	default:
		return jobKey.MatchString(line)
	}
}

func TestUnreadableLinesFindsOtherLayouts(t *testing.T) {
	for _, src := range []string{
		"env:\n  NODE_OPTIONS: x",
		`"permissions":`,
		"jobs:\n  extra: {runs-on: x}",
		"jobs:\n  extra:\n      permissions:\n        contents: write",
		"jobs:\n  extra:\n    <<: *base",
		"jobs:\n  extra:\n    - run: x",
	} {
		if len(unreadableLines(strings.Split(src, "\n"))) == 0 {
			t.Errorf("unreadableLines(%q) found none; want the layout refused", src)
		}
	}
}

func checkPermissionsAreReadable(t *testing.T, where string, permissions []string) {
	t.Helper()
	if permissions == nil || slices.Equal(permissions, []string{"read-all"}) ||
		slices.Equal(permissions, []string{"write-all"}) {
		return
	}
	unread := func(entry string) bool { return !permissionEntry.MatchString(entry) }
	if len(permissions) == 0 || slices.ContainsFunc(permissions, unread) {
		t.Errorf("%s: unreadable permissions %q; write them as a block of `scope: level` lines", where, permissions)
	}
}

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
	if got := slices.Sorted(maps.Keys(dev)); !slices.Equal(got, []string{"@changesets/cli", "@changesets/pre", "@changesets/read"}) {
		t.Errorf("package.json devDependencies = %q; want only the publisher and its existing mode-probe packages", got)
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

var publisherScripts = map[string]string{
	"changeset":      "changeset",
	"version":        "changeset version && bun fmt CHANGELOG.md",
	"release":        "changeset publish",
	"prepublishOnly": `npm pack --dry-run 2>&1 | tee pack.log && (! grep -iE '\.env|secret|token|key\.json|\.pem$' pack.log)`,
}

func TestPublisherScriptsArePinned(t *testing.T) {
	var scripts map[string]string
	if err := json.Unmarshal(rootManifest(t)["scripts"], &scripts); err != nil {
		t.Fatalf("package.json scripts: %v", err)
	}
	if !maps.Equal(scripts, publisherScripts) {
		t.Errorf("package.json scripts = %q; want %q. The signing job can run these: move a build to the "+
			"package its read-only job installs, or update publisherScripts in review", scripts, publisherScripts)
	}
}

var buildStages = []string{"stage_client", "stage_vsix", "stage_registries"}

var publisherCalls = []string{
	`ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"`,
	`VSIX="$(node -p "require('./release/contract.json').vsix.replaceAll('{version}', require('./package.json').version)")"`,
	`[ -x node_modules/.bin/changeset ] ||`,
	`node_modules/.bin/changeset git-tag`,
	`node scripts/release-notes.mjs "$VERSION" > "$NOTES_FILE"`,
	`npm pack "$1@$VERSION" --dry-run --json --prefer-online >/dev/null 2>&1`,
	`node scripts/publish-npm.mjs --skip-existing --require-client --client-dist="$VERDICT_CLIENT_DIR"`,
	`node scripts/generate-formula.mjs --version "$VERSION" --dist dist --out dist/verdict.rb`,
	`sh scripts/brew-audit.sh dist/verdict.rb`,
	`got="$(node -p 'require("node:crypto").createHash("sha256").update(require("node:fs").readFileSync(process.argv[1])).digest("hex")' "$1/$VSIX")"`,
	`tag | goreleaser | npm | tap | client | vsix | registries) "stage_$1" ;;`,
}

var (
	refusedBesideRights = regexp.MustCompile(
		`\b(?:make|tsc|vsce|ovsx|npx|bunx|bun|pnpm|yarn|corepack|deno|node|child_process)\b` +
			`|\bnpm\s+[-a-z]|\bgo\s+(?:run|install|generate|tool)\b` +
			`|node_modules|scripts/|release\.sh|\$0\b|BASH_SOURCE|\bstage_(?:\$|client\b|vsix\b|registries\b)` +
			`|(?:^|[\s;&|(])(?:(?:\.|source|eval)\s|(?:sh|bash)(?:[\s;&|)<]|$))`)
	inlineNode = regexp.MustCompile(
		`\bnode -p "require\('\./(?:package|release/contract)\.json'\)(?:\.[A-Za-z]+)*"|\bnode - <<'EOF'`)
	trailingMessage = regexp.MustCompile("(?:^\\s*|\\|\\| )(?:die|echo) \"(?:[^\"$\\\\`]|\\$[^(\"\\\\`]|\\\\.)*\"$")
)

func TestReleaseScriptBuildsNothingBesideTheRights(t *testing.T) {
	root := moduleRoot(t)
	checkBuildsNothing(t, ".goreleaser.yml", shellLines(readRepoFile(t, root, ".goreleaser.yml")))
	functions := shellFunctions(t, readRepoFile(t, root, "scripts/release.sh"))
	for _, stage := range buildStages {
		if len(functions[stage]) == 0 {
			t.Fatalf("scripts/release.sh has no %s: buildStages exempts nothing real", stage)
		}
		delete(functions, stage)
	}
	var graded []string
	for name, lines := range functions {
		checkBuildsNothing(t, "scripts/release.sh "+name, lines)
		for _, line := range lines {
			graded = append(graded, strings.TrimSpace(line))
		}
	}
	for _, call := range missingFrom(graded, publisherCalls) {
		t.Errorf("publisherCalls allows a line scripts/release.sh does not run; remove or update it: %q", call)
	}
}

func checkBuildsNothing(t *testing.T, where string, lines []string) {
	t.Helper()
	for _, line := range lines {
		if slices.Contains(publisherCalls, strings.TrimSpace(line)) {
			continue
		}
		code := inlineNode.ReplaceAllString(trailingMessage.ReplaceAllString(line, ""), "")
		if refusedBesideRights.MatchString(code) {
			t.Errorf("%s runs beside the write and signing rights: %q. Move the work to a read-only job, "+
				"or add the line to publisherCalls in review", where, strings.TrimSpace(line))
		}
	}
}

func shellLines(src string) []string {
	lines := slices.DeleteFunc(strings.Split(src, "\n"), func(line string) bool {
		return strings.HasPrefix(strings.TrimSpace(line), "#")
	})
	return strings.Split(strings.ReplaceAll(strings.Join(lines, "\n"), "\\\n", ""), "\n")
}

var (
	shellFunction   = regexp.MustCompile(`^([a-z_]+)\(\) \{(?: #.*)?$`)
	shellDefinition = regexp.MustCompile(`\bfunction\s|[^\s$=<>(]\s*\(\s*\)`)
	heredocStart    = regexp.MustCompile(`(?:^|[^<])<<(?:[^<]|$)`)
)

type shellReader struct {
	functions        map[string][]string
	current          string
	unreadableReason string
	heredoc          bool
}

func shellFunctions(t *testing.T, src string) map[string][]string {
	t.Helper()
	functions, unreadable := readShell(src)
	if unreadable != "" {
		t.Fatalf("scripts/release.sh: this guard cannot read %s", unreadable)
	}
	return functions
}

func readShell(src string) (map[string][]string, string) {
	r := shellReader{functions: map[string][]string{}}
	for _, line := range shellLines(src) {
		r.read(line)
	}
	if r.current != "" || r.heredoc {
		r.unreadableReason = "an unclosed function or heredoc"
	}
	return r.functions, r.unreadableReason
}

func (r *shellReader) read(line string) {
	switch {
	case r.heredoc:
		r.heredoc = line != "EOF"
	case shellDefinition.MatchString(line):
		r.open(line)
		return
	case line == "}":
		r.current = ""
		return
	case heredocStart.MatchString(line):
		r.heredoc = true
		if !strings.Contains(line, "<<'EOF'") {
			r.unreadableReason = "the heredoc at " + line
		}
	}
	r.functions[r.current] = append(r.functions[r.current], line)
}

func (r *shellReader) open(line string) {
	m := shellFunction.FindStringSubmatch(line)
	if m == nil || r.current != "" {
		r.unreadableReason = "the function definition at " + line
		return
	}
	r.current = m[1]
}

func TestReadShellRefusesWhatItCannotFollow(t *testing.T) {
	for _, src := range []string{
		"function build {\n  tsc\n}",
		"if true; then function build { tsc; }; fi",
		"function build() {\n  tsc\n}",
		"build () {\n  tsc\n}",
		"build()\n{\n  tsc\n}",
		"build() { tsc; }",
		"build() (\n  tsc\n)",
		"build-all() {\n  tsc\n}",
		"run() {\n  inner() {\n    tsc\n  }\n}",
		"run() {\n  tsc\n  } # end",
		"cat <<EOF\nEOF",
	} {
		if _, unreadable := readShell(src); unreadable == "" {
			t.Errorf("readShell(%q) read it; want it refused", src)
		}
	}
}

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
