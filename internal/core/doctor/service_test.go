package doctorcore

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
)

type commander struct {
	replies map[string]string
	stderr  string // of every command without a reply
	argvs   [][]string
}

func (c *commander) Run(_ context.Context, cmd *core.Command) (core.Result, error) {
	c.argvs = append(c.argvs, append([]string{}, cmd.Argv...))
	if stdout, ok := c.replies[strings.Join(cmd.Argv, " ")]; ok {
		return core.Result{Stdout: stdout}, nil
	}
	return core.Result{ExitCode: 1, Stderr: c.stderr}, nil
}

// argvLines leaves the sandbox probe out: which one runs is the host's.
func (c *commander) argvLines() []string {
	lines := make([]string, 0, len(c.argvs))
	for _, argv := range c.argvs {
		if name := filepath.Base(argv[0]); name == "bwrap" || name == "sandbox-exec" {
			continue
		}
		lines = append(lines, strings.Join(argv, " "))
	}
	return lines
}

func runDoctor(t *testing.T, provider string, env map[string]string, cmdr *commander) []Check {
	t.Helper()
	req := &Request{Provider: provider}
	req.Runtime = &core.Runtime{Env: env, Commander: cmdr}
	resp, ref := Run(context.Background(), req)
	if ref != nil {
		t.Fatalf("doctor refused: %+v", ref)
	}
	return resp.Data.Checks
}

func rowNames(checks []Check) []string {
	names := make([]string, 0, len(checks))
	for _, c := range checks {
		names = append(names, c.Name)
	}
	return names
}

func findCheck(t *testing.T, checks []Check, name string) Check {
	t.Helper()
	for _, c := range checks {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no %q row in %v", name, rowNames(checks))
	return Check{}
}

func TestHostRowTables(t *testing.T) {
	t.Parallel()
	want := map[string][]string{
		"github":    {"gh-cli", "gh-auth", "token-scopes", "git", "api-reachable", "storage-writable", "agent-cli", "review-sandbox"},
		"gitlab":    {"glab-cli", "glab-auth", "git", "api-reachable", "storage-writable", "agent-cli", "review-sandbox"},
		"gitcafe":   {"cafe-cli", "git", "storage-writable", "agent-cli", "review-sandbox"},
		"forgejo":   {"curl", "forgejo-auth", "git", "storage-writable", "agent-cli", "review-sandbox"},
		"bitbucket": {"curl", "bitbucket-auth", "git", "storage-writable", "agent-cli", "review-sandbox"},
		"azure":     {"az", "azure-auth", "git", "storage-writable", "agent-cli", "review-sandbox"},
	}
	for provider, names := range want {
		t.Run(provider, func(t *testing.T) {
			t.Parallel()
			got := rowNames(runDoctor(t, provider, nil, &commander{}))
			if strings.Join(got, ",") != strings.Join(names, ",") {
				t.Errorf("%s rows = %v, want %v", provider, got, names)
			}
		})
	}
}

func TestDefaultProviderIsGitHub(t *testing.T) {
	t.Parallel()
	got := rowNames(runDoctor(t, "", nil, &commander{}))
	want := []string{"gh-cli", "gh-auth", "token-scopes", "git", "api-reachable", "storage-writable", "agent-cli", "review-sandbox"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("default rows = %v, want %v", got, want)
	}
}

func TestHostCLIArgvs(t *testing.T) {
	t.Parallel()
	cases := []struct {
		provider string
		want     []string
	}{
		{"github", []string{
			"gh auth status",
			"gh api user --include",
			"gh api rate_limit --jq .resources.core.remaining",
		}},
		{"gitlab", []string{
			"glab auth status",
			"glab api user",
		}},
		{"forgejo", nil},
		{"bitbucket", nil},
		{"gitcafe", nil},
		{"azure", nil},
	}
	for _, tc := range cases {
		t.Run(tc.provider, func(t *testing.T) {
			t.Parallel()
			cmdr := &commander{}
			runDoctor(t, tc.provider, nil, cmdr)
			got := withoutVersion(cmdr.argvLines())
			if strings.Join(got, "|") != strings.Join(tc.want, "|") {
				t.Errorf("%s argv = %v, want %v", tc.provider, got, tc.want)
			}
		})
	}
}

func withoutVersion(lines []string) []string {
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		if strings.HasSuffix(line, " --version") {
			continue
		}
		kept = append(kept, line)
	}
	return kept
}

//nolint:revive // the credential matrix reads as one block
func TestTokenAuthRows(t *testing.T) {
	t.Parallel()
	const secret = "s3cret-token-value"
	cases := []struct {
		name     string
		provider string
		env      map[string]string
		row      string
		severity string
		detail   string
		ok       bool
	}{
		{
			name: "forgejo unset", provider: "forgejo", env: nil, row: "forgejo-auth",
			severity: severityFail,
			detail:   "missing FORGEJO_HOST, FORGEJO_TOKEN — forgejo fetch needs both (an app token with repo read)",
		},
		{
			name: "forgejo set", provider: "forgejo",
			env: map[string]string{"FORGEJO_HOST": "https://forge.example", "FORGEJO_TOKEN": secret},
			row: "forgejo-auth", ok: true, severity: severityFail, detail: "FORGEJO_HOST and FORGEJO_TOKEN set",
		},
		{
			name: "bitbucket missing password", provider: "bitbucket",
			env: map[string]string{"BITBUCKET_USERNAME": "me"},
			row: "bitbucket-auth", severity: severityFail,
			detail: "set BITBUCKET_TOKEN or BITBUCKET_PASSWORD — bitbucket needs one of the two",
		},
		{
			name: "bitbucket token", provider: "bitbucket",
			env: map[string]string{"BITBUCKET_TOKEN": secret},
			row: "bitbucket-auth", ok: true, severity: severityFail, detail: "BITBUCKET_TOKEN set",
		},
		{
			name: "bitbucket password", provider: "bitbucket",
			env: map[string]string{"BITBUCKET_USERNAME": "me", "BITBUCKET_PASSWORD": secret},
			row: "bitbucket-auth", ok: true, severity: severityFail,
			detail: "BITBUCKET_USERNAME and BITBUCKET_PASSWORD set",
		},
		{
			name: "azure no org", provider: "azure", env: nil, row: "azure-auth",
			severity: severityFail,
			detail:   "missing AZURE_DEVOPS_ORG=https://dev.azure.com/{org} — azure fetch reads it first",
		},
		{
			name: "azure login instead of PAT", provider: "azure",
			env: map[string]string{"AZURE_DEVOPS_ORG": "https://dev.azure.com/acme"},
			row: "azure-auth", severity: severityWarn,
			detail: "AZURE_DEVOPS_EXT_PAT unset — azure fetch then needs an az login with token access",
		},
		{
			name: "azure PAT", provider: "azure",
			env: map[string]string{"AZURE_DEVOPS_ORG": "https://dev.azure.com/acme", "AZURE_DEVOPS_EXT_PAT": secret},
			row: "azure-auth", ok: true, severity: severityFail, detail: "AZURE_DEVOPS_ORG and AZURE_DEVOPS_EXT_PAT set",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := findCheck(t, runDoctor(t, tc.provider, tc.env, &commander{}), tc.row)
			if got.OK != tc.ok || got.Severity != tc.severity {
				t.Errorf("%s = %v/%v, want ok=%v severity=%q", tc.row, got.OK, got.Severity, tc.ok, tc.severity)
			}
			if got.Detail != tc.detail {
				t.Errorf("%s detail = %q, want %q", tc.row, got.Detail, tc.detail)
			}
			if strings.Contains(got.Detail, secret) {
				t.Errorf("%s detail echoes the credential value: %q", tc.row, got.Detail)
			}
		})
	}
}

func TestUnknownProviderRefuses(t *testing.T) {
	t.Parallel()
	cmdr := &commander{}
	req := &Request{Provider: "gitea"}
	req.Runtime = &core.Runtime{Commander: cmdr}
	_, ref := Run(context.Background(), req)
	if ref == nil {
		t.Fatal("unknown provider was accepted")
	}
	if ref.Code != "bad-provider" {
		t.Errorf("code = %q, want bad-provider", ref.Code)
	}
	want := "unknown --provider 'gitea' (want github|gitlab|gitcafe|forgejo|bitbucket|azure)"
	if ref.Message != want {
		t.Errorf("message = %q, want %q", ref.Message, want)
	}
	if len(cmdr.argvs) != 0 {
		t.Errorf("unknown provider issued %v", cmdr.argvLines())
	}
}

//nolint:revive // the row audit reads as one block
func TestGitLabRowsFollowTheGLabReads(t *testing.T) {
	t.Parallel()
	cmdr := &commander{replies: map[string]string{
		"glab --version":   "glab 1.40.0\n",
		"glab auth status": "Logged in to gitlab.com\n",
		"glab api user":    `{"username":"reviewer"}`,
	}}
	checks := runDoctor(t, "gitlab", nil, cmdr)
	auth := findCheck(t, checks, "glab-auth")
	if !auth.OK || auth.Detail != "authenticated" {
		t.Errorf("glab-auth = %+v, want ok authenticated", auth)
	}
	api := findCheck(t, checks, "api-reachable")
	if !api.OK || api.Detail != "GitLab API reachable" {
		t.Errorf("api-reachable = %+v, want the glab read to reach it", api)
	}
	for _, row := range checks {
		if row.Name == "gh-cli" || row.Name == "gh-auth" {
			t.Errorf("gitlab preflight carries the gh row %q", row.Name)
		}
	}
}

func TestDoctorWithoutCommanderDefaultsToGitHub(t *testing.T) {
	req := &Request{}
	req.Runtime = &core.Runtime{}
	resp, ref := Run(t.Context(), req)
	if ref != nil {
		t.Fatal(ref)
	}
	if got := strings.Join(rowNames(resp.Data.Checks), ","); got != "gh-cli,gh-auth,token-scopes,git,api-reachable,storage-writable,agent-cli,review-sandbox" {
		t.Fatalf("default provider checks = %q", got)
	}
}

// Only what the host's CLI said itself is told as the reason. Its login check
// fails as well where the network does.
func TestDoctorTellsNoLoginFromAFailedCheck(t *testing.T) {
	const (
		gone    = "You are not logged into any GitHub hosts. To log in, run: gh auth login"
		refused = "X Failed to log in to github.com using token (GH_TOKEN)\n- Error: connection refused"
		noToken = "! No token found (checked config file, keyring, and environment variables).\n"
		token   = "✓ Token found in keyring: ***\n"
	)
	binOnPath(t, "gh", "glab")
	for _, tc := range []struct{ provider, check, said, want string }{
		{"github", "api-reachable", gone, "not checked: gh has no login"},
		{"github", "token-scopes", gone, "not checked: gh has no login"},
		{"github", "api-reachable", refused, "cannot reach api.github.com with this token"},
		{"github", "token-scopes", refused, "gh could not read them from api.github.com"},
		{"gitlab", "api-reachable", "no GitLab instances have been authenticated with glab", "not checked: glab has no login"},
		{"gitlab", "api-reachable", noToken, "not checked: glab has no login"},
		{"gitlab", "api-reachable", token, "cannot reach the GitLab API with this token"},
		{"gitlab", "api-reachable", noToken + token, "cannot reach the GitLab API with this token"},
	} {
		row := findCheck(t, runDoctor(t, tc.provider, nil, &commander{stderr: tc.said}), tc.check)
		if row.OK || row.Detail != tc.want {
			t.Errorf("%s after %q = %+v, want %q", tc.check, tc.said, row, tc.want)
		}
	}
}

func TestDoctorSaysThatTheHostsCLIIsMissing(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	for provider, want := range map[string]string{"github": "not checked: gh is not installed", "gitlab": "not checked: glab is not installed"} {
		if row := findCheck(t, runDoctor(t, provider, nil, &commander{}), "api-reachable"); row.Detail != want {
			t.Errorf("%s = %+v, want %q", provider, row, want)
		}
	}
}

// binOnPath puts programs that are only found, never run, alone on PATH.
func binOnPath(t *testing.T, names ...string) {
	t.Helper()
	dir := t.TempDir()
	for _, name := range names {
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
}
