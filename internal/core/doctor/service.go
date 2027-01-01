// Package doctorcore is the doctor verb's domain service: the harness
// preflight for one configured host (the host CLI, its auth, and API
// reachability), the shared tool probes, and storage writability.
package doctorcore

import (
	"context"
	"os"
	"os/exec"
	"regexp"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/jq"
	"github.com/stainless-code/verdict/internal/readcommon"
)

// Request wires a doctor run. Provider names the host whose CLI the preflight
// checks, with the fetch enum; empty keeps the GitHub posture.
type Request struct {
	core.ReadRequest
	Provider string `enum:"github|gitlab|gitcafe|forgejo|bitbucket|azure"`
	Warnings []string
}

// Response carries the completed preflight.
type Response struct { //nolint:govet // field grouping documents the response surface
	At       string
	Next     string
	Warnings []string
	Data     *Data
	Healthy  bool
}

// Data is the doctor verb's --json data profile.
type Data struct { //nolint:govet // field order is the published property order
	Healthy bool
	Checks  []Check
}

// Check is one doctor preflight row.
type Check struct { //nolint:govet // field order is the published property order
	Name     string
	Severity string
	OK       bool
	Detail   string
}

// Wire renders the profile in published wire order.
func (d *Data) Wire() *jq.Obj {
	rows := make([]any, 0, len(d.Checks))
	for _, c := range d.Checks {
		rows = append(rows, jq.NewObj(
			"name", c.Name,
			"severity", c.Severity,
			"ok", c.OK,
			"detail", c.Detail,
		))
	}
	return jq.NewObj("healthy", d.Healthy, "checks", rows)
}

// Counts tallies the human display buckets over the existing check results.
func (d *Data) Counts() (ok, warn, fail int) {
	for _, c := range d.Checks {
		switch {
		case c.OK:
			ok++
		case c.Severity == severityWarn:
			warn++
		default:
			fail++
		}
	}
	return ok, warn, fail
}

// Run executes the harness preflight for the requested host.
func Run(ctx context.Context, req *Request) (*Response, *core.RefusalError) {
	st := &state{req: req}
	host, _, ref := core.ResolveProvider(ctx, st.commander(), req.RepoRootPath(), req.Provider, req.Env)
	if ref != nil {
		return nil, ref
	}
	if _, known := hostChecks[host]; !known {
		return nil, &core.RefusalError{Code: codeBadProvider, Message: core.Msgf(msgBadProvider, host)}
	}
	st = &state{req: req, host: host, warnings: append([]string{}, req.Warnings...)}
	if err := ctx.Err(); err != nil {
		return nil, &core.RefusalError{Code: "canceled", Message: "canceled before doctor completed"}
	}
	st.examine(ctx)
	healthy := allHealthy(st.checks)
	next := "fix FAIL lines above (WARN lines are advisory), then re-run"
	if healthy {
		next = "harness healthy"
	}
	return &Response{
		At:       req.TimeUTC(),
		Next:     next,
		Warnings: st.warnings,
		Data:     &Data{Healthy: healthy, Checks: st.checks},
		Healthy:  healthy,
	}, nil
}

func allHealthy(checks []Check) bool {
	for _, c := range checks {
		if c.Severity == severityFail && !c.OK {
			return false
		}
	}
	return true
}

const (
	severityFail = "fail"
	severityWarn = "warn"
)

const newline = "\n"

const (
	checkStorageWritable = "storage-writable"
	checkScopes          = "token-scopes"
	checkAPIReachable    = "api-reachable"
)

const anyWrite = 0o222

const (
	providerGitHub    = "github"
	providerGitLab    = "gitlab"
	providerGitCafe   = "gitcafe"
	providerForgejo   = "forgejo"
	providerBitbucket = "bitbucket"
	providerAzure     = "azure"
)

const (
	binGlab = "glab"
	binCafe = "cafe"
	binCurl = "curl"
	binAz   = "az"
)

//nolint:gosec // G101: these name the variables to read, never a credential value
const (
	envForgejoHost    = "FORGEJO_HOST"
	envForgejoToken   = "FORGEJO_TOKEN"
	envBitbucketToken = "BITBUCKET_TOKEN"
	envBitbucketUser  = "BITBUCKET_USERNAME"
	envBitbucketPass  = "BITBUCKET_PASSWORD"
	envAzureOrg       = "AZURE_DEVOPS_ORG"
	envAzurePAT       = "AZURE_DEVOPS_EXT_PAT"
)

const (
	codeBadProvider = "bad-provider"
	msgBadProvider  = "unknown --provider '%s' (want github|gitlab|gitcafe|forgejo|bitbucket|azure)"
)

type state struct {
	req     *Request
	host    string
	noLogin string // why the host's CLI cannot have one to check, or ""

	warnings []string
	checks   []Check
}

// withoutLogin is why a check that needs the login of the host's CLI failed:
// that there is none, where that is known, or else why.
func (st *state) withoutLogin(why string) string {
	if st.noLogin != "" {
		return "not checked: " + st.noLogin
	}
	return why
}

// What gh and glab say where they have no login. glab lists every host that it
// knows, so one without a token says nothing while another has one.
var (
	saysNoLogin = regexp.MustCompile(`(?i)not logged into any GitHub hosts|no GitLab instances have been authenticated|` +
		`has not been authenticated with glab|no token (?:found|provided)`)
	saysToken = regexp.MustCompile(`Token found in|Token: `)
)

// loginFailed reads what cli said as its login check failed. The failure alone
// does not mean that there is none: it fails without a network too.
func (st *state) loginFailed(cli, stdout, stderr string) {
	if said := stdout + "\n" + stderr; saysNoLogin.MatchString(said) && !saysToken.MatchString(said) {
		st.noLogin = cli + " has no login"
	}
}

type hostProbe func(ctx context.Context, st *state)

var hostChecks = map[string]struct{ head, tail []hostProbe }{
	providerGitHub: {
		head: []hostProbe{checkGhCLI, checkGhAuth, checkTokenScopes},
		tail: []hostProbe{checkGitHubReachable},
	},
	providerGitLab: {
		head: []hostProbe{checkGlabCLI, checkGlabAuth},
		tail: []hostProbe{checkGitLabReachable},
	},
	providerGitCafe:   {head: []hostProbe{checkCafeCLI}},
	providerForgejo:   {head: []hostProbe{checkCurl, checkForgejoAuth}},
	providerBitbucket: {head: []hostProbe{checkCurl, checkBitbucketAuth}},
	providerAzure:     {head: []hostProbe{checkAzCLI, checkAzureAuth}},
}

func (st *state) examine(ctx context.Context) {
	host := hostChecks[st.host]
	for _, probe := range host.head {
		probe(ctx, st)
	}
	st.checkTool("git", "check-tree and verify degraded without git")
	for _, probe := range host.tail {
		probe(ctx, st)
	}
	st.checkStorage()
	st.checkLaunch(st.machine(ctx))
}

func (st *state) add(name, severity string, ok bool, detail string) {
	st.checks = append(st.checks, Check{Name: name, Severity: severity, OK: ok, Detail: detail})
	switch {
	case ok:
		st.human(core.Msgf("ok   %s — %s", name, detail))
	case severity == severityWarn:
		st.human(core.Msgf("WARN %s — %s", name, detail))
		st.warnings = append(st.warnings, name+": "+detail)
	default:
		st.human(core.Msgf("FAIL %s — %s", name, detail))
	}
}

func (st *state) human(line string) {
	if st.req.Runtime != nil {
		st.req.Human(line)
	}
}

func (st *state) commander() core.Commander {
	var commander core.Commander
	if rt := st.runtime(); rt != nil {
		commander = rt.Commander
	}
	return commander
}

func (st *state) runtime() *core.Runtime {
	return st.req.Runtime
}

func checkGhCLI(ctx context.Context, st *state) {
	if _, err := exec.LookPath("gh"); err != nil {
		st.add("gh-cli", severityFail, false, "missing — install github.com/cli/cli")
		st.noLogin = "gh is not installed"
		return
	}
	version := ""
	if stdout, _, ok := coreexec.Gh(ctx, st.commander(), "--version"); ok {
		version = firstLine(stdout)
	}
	st.add("gh-cli", severityFail, true, version)
}

func checkGhAuth(ctx context.Context, st *state) {
	if stdout, stderr, ok := coreexec.Gh(ctx, st.commander(), "auth", "status"); !ok {
		st.add("gh-auth", severityFail, false, "run gh auth login")
		st.loginFailed("gh", stdout, stderr)
		return
	}
	st.add("gh-auth", severityFail, true, "authenticated")
}

func checkGlabCLI(ctx context.Context, st *state) {
	if _, err := exec.LookPath(binGlab); err != nil {
		st.add("glab-cli", severityFail, false, "missing — install gitlab.com/gitlab-org/cli (glab)")
		st.noLogin = "glab is not installed"
		return
	}
	version := ""
	if stdout, _, ok := coreexec.Host(ctx, st.commander(), binGlab, "--version"); ok {
		version = firstLine(stdout)
	}
	st.add("glab-cli", severityFail, true, version)
}

func checkGlabAuth(ctx context.Context, st *state) {
	if stdout, stderr, ok := coreexec.Host(ctx, st.commander(), binGlab, "auth", "status"); !ok {
		st.add("glab-auth", severityFail, false, "run glab auth login")
		st.loginFailed(binGlab, stdout, stderr)
		return
	}
	st.add("glab-auth", severityFail, true, "authenticated")
}

func checkCafeCLI(_ context.Context, st *state) {
	if _, err := exec.LookPath(binCafe); err != nil {
		st.add("cafe-cli", severityFail, false, "missing — install the gitcafe CLI (cafe)")
		return
	}
	st.add("cafe-cli", severityFail, true, "present")
}

func checkCurl(_ context.Context, st *state) {
	if _, err := exec.LookPath(binCurl); err != nil {
		st.add(binCurl, severityFail, false, "missing — install curl (forgejo and bitbucket PR reads shell it)")
		return
	}
	st.add(binCurl, severityFail, true, "present")
}

func checkAzCLI(_ context.Context, st *state) {
	if _, err := exec.LookPath(binAz); err != nil {
		st.add(binAz, severityFail, false, "missing — install the Azure CLI (az)")
		return
	}
	st.add(binAz, severityFail, true, "present")
}

func checkForgejoAuth(_ context.Context, st *state) {
	missing := st.missingEnv(envForgejoHost, envForgejoToken)
	if len(missing) > 0 {
		st.add("forgejo-auth", severityFail, false, "missing "+strings.Join(missing, ", ")+
			" — forgejo fetch needs both (an app token with repo read)")
		return
	}
	st.add("forgejo-auth", severityFail, true, "FORGEJO_HOST and FORGEJO_TOKEN set")
}

func checkBitbucketAuth(_ context.Context, st *state) {
	if st.envSet(envBitbucketToken) {
		st.add("bitbucket-auth", severityFail, true, "BITBUCKET_TOKEN set")
		return
	}
	missing := st.missingEnv(envBitbucketUser, envBitbucketPass)
	if len(missing) > 0 {
		st.add("bitbucket-auth", severityFail, false, "set BITBUCKET_TOKEN or "+
			strings.Join(missing, "+")+" — bitbucket needs one of the two")
		return
	}
	st.add("bitbucket-auth", severityFail, true, "BITBUCKET_USERNAME and BITBUCKET_PASSWORD set")
}

func checkAzureAuth(_ context.Context, st *state) {
	if !st.envSet(envAzureOrg) {
		st.add("azure-auth", severityFail, false,
			"missing AZURE_DEVOPS_ORG=https://dev.azure.com/{org} — azure fetch reads it first")
		return
	}
	if !st.envSet(envAzurePAT) {
		st.add("azure-auth", severityWarn, false,
			"AZURE_DEVOPS_EXT_PAT unset — azure fetch then needs an az login with token access")
		return
	}
	st.add("azure-auth", severityFail, true, "AZURE_DEVOPS_ORG and AZURE_DEVOPS_EXT_PAT set")
}

func checkTokenScopes(ctx context.Context, st *state) {
	stdout, _, ok := coreexec.Gh(ctx, st.commander(), "api", "user", "--include")
	scopes := ""
	if ok {
		scopes = headerLine(stdout)
	}
	switch {
	case !ok:
		st.add(checkScopes, severityWarn, false, st.withoutLogin("gh could not read them from api.github.com"))
	case strings.Contains(scopes, "repo"):
		st.add(checkScopes, severityWarn, true, scopes)
	case scopes == "":
		st.add(checkScopes, severityWarn, true, "no scopes header — fine-grained token, scopes proven at post time")
	default:
		st.add(checkScopes, severityWarn, false, "needs repo (private) or public_repo scope — "+scopes)
	}
	if scopes != "" {
		st.checkTokenExcess(scopes)
	}
}

func (st *state) checkTokenExcess(scopes string) {
	value := scopes
	if i := strings.Index(value, ":"); i >= 0 {
		value = value[i+1:]
	}
	var excess []string
	for scope := range strings.SplitSeq(strings.ToLower(value), ",") {
		scope = strings.Map(dropScopeSpace, scope)
		switch {
		case scope == "", scope == "repo", scope == "public_repo":
		case strings.HasPrefix(scope, "read:"):
		default:
			excess = append(excess, scope)
		}
	}
	if len(excess) == 0 {
		return
	}
	excessMsg := "token grants more than runs need: " + strings.Join(excess, ", ") +
		" — try: re-mint with only the repo scope (least privilege) and re-run"
	st.add("token-scopes-excess", severityWarn, false, excessMsg)
}

func (st *state) checkTool(name, missing string) {
	present := true
	if _, err := exec.LookPath(name); err != nil {
		present = false
	}
	detail := missing
	if present {
		detail = map[string]string{
			"git": "check-tree/verify available",
		}[name]
	}
	st.add(name, severityWarn, present, detail)
}

func checkGitHubReachable(ctx context.Context, st *state) {
	stdout, _, ok := coreexec.Gh(ctx, st.commander(), "api", "rate_limit", "--jq", ".resources.core.remaining")
	remaining := ""
	if ok {
		remaining = strings.TrimRight(stdout, newline)
	}
	if remaining != "" {
		st.add(checkAPIReachable, severityWarn, true, "core quota remaining: "+remaining)
		return
	}
	st.add(checkAPIReachable, severityWarn, false, st.withoutLogin("cannot reach api.github.com with this token"))
}

func checkGitLabReachable(ctx context.Context, st *state) {
	if _, _, ok := coreexec.Host(ctx, st.commander(), binGlab, "api", "user"); !ok {
		st.add(checkAPIReachable, severityWarn, false, st.withoutLogin("cannot reach the GitLab API with this token"))
		return
	}
	st.add(checkAPIReachable, severityWarn, true, "GitLab API reachable")
}

func (st *state) envSet(name string) bool {
	if st.req.Runtime == nil {
		return false
	}
	return st.req.Env[name] != ""
}

func (st *state) missingEnv(names ...string) []string {
	var missing []string
	for _, name := range names {
		if !st.envSet(name) {
			missing = append(missing, name)
		}
	}
	return missing
}

func (st *state) checkStorage() {
	state := readcommon.DisplayPath(st.req.RepoRootPath(), readcommon.StateDir(st.req.RepoRootPath()))
	if stat, err := os.Stat(state); err == nil && stat.IsDir() {
		if writable(state) {
			st.add(checkStorageWritable, severityFail, true, state+"/ writable")
		} else {
			st.add(checkStorageWritable, severityFail, false,
				state+"/ not writable — fetch/record cannot write bundles here")
		}
		return
	}
	if writable(".") {
		st.add(checkStorageWritable, severityFail, true, "cwd writable — "+state+"/ created on first fetch")
		return
	}
	st.add(checkStorageWritable, severityFail, false, "cwd not writable — fetch/record cannot create "+state+"/ here")
}

func writable(path string) bool {
	fi, err := os.Stat(path)
	if err != nil {
		return false
	}
	return fi.Mode().Perm()&anyWrite != 0
}

func firstLine(s string) string {
	if before, _, ok := strings.Cut(s, newline); ok {
		return before
	}
	return s
}

func dropScopeSpace(r rune) rune {
	if r == ' ' || r == '\t' || r == '\r' {
		return -1
	}
	return r
}

func headerLine(stdout string) string {
	for line := range strings.SplitSeq(stdout, newline) {
		if len(line) >= len("x-oauth-scopes:") && strings.EqualFold(line[:len("x-oauth-scopes:")], "x-oauth-scopes:") {
			return line
		}
	}
	return ""
}
