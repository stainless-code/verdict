//go:build !windows

package exec_test

import (
	"errors"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
)

func stubGlab(t *testing.T) string {
	t.Helper()
	bin, log := t.TempDir(), filepath.Join(t.TempDir(), "glab.log")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + log + "\nexit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "glab"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

func TestPinnedGlabWriteRefusesAnotherAPIHost(t *testing.T) {
	log := stubGlab(t)
	post := []string{
		"glab", "api", "projects/acme%2Fapp/merge_requests/7/notes",
		"--method", "POST", "--header", "Content-Type: application/json", "--input", "-",
	}
	for _, tc := range []struct {
		name    string
		env     []string
		refuses bool
	}{
		{"another API host", []string{"GITLAB_API_HOST=gitlab.corp.example"}, true},
		{"CI auto-login server elsewhere", []string{
			"GLAB_ENABLE_CI_AUTOLOGIN=true", "GITLAB_CI=true", "CI_SERVER_FQDN=gitlab.corp.example",
		}, true},
		{"API host is the target", []string{"GITLAB_API_HOST=https://gitlab.com"}, false},
		{"no API host", nil, false},
	} {
		checkPinnedGlab(t, post, log, tc.env, tc.refuses, tc.name)
	}
}

func checkPinnedGlab(t *testing.T, post []string, log string, extra []string, refuses bool, name string) {
	t.Helper()
	resetLog(t, log)
	env := append([]string{"HOME=" + t.TempDir()}, extra...)
	ctx := core.WithHost(t.Context(), "gitlab.com")
	res, err := coreexec.Runner{}.Run(ctx, &core.Command{Argv: post, Env: env, Stdin: strings.NewReader("{}")})
	calls := readLog(t, log)
	if refuses {
		var ref *core.RefusalError
		if !errors.As(err, &ref) || ref.Code != core.CodeHostMismatch || calls != "" {
			t.Errorf("%s: err = %v, glab calls %q; want a host-mismatch refusal and no spawn", name, err, calls)
		}
		return
	}
	want := "api --hostname gitlab.com projects/acme%2Fapp/merge_requests/7/notes"
	if err != nil || res.ExitCode != 0 || !strings.HasPrefix(calls, want) {
		t.Errorf("%s: err = %v exit %d, glab calls %q; want one pinned call starting %q", name, err, res.ExitCode, calls, want)
	}
}

func resetLog(t *testing.T, log string) {
	t.Helper()
	if err := os.Remove(log); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func readLog(t *testing.T, log string) string {
	t.Helper()
	raw, err := os.ReadFile(log)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return string(raw)
}

func TestPortedGlabHostRunsUnpinnedOnlyAsGlabsDefault(t *testing.T) {
	log := stubGlab(t)
	const host = "gitlab.corp.example:8443"
	lookup := []string{"glab", "mr", "list", "-R", "https://" + host + "/g/app", "--source-branch=fix-x"}
	for _, tc := range []struct {
		name    string
		env     []string
		refuses bool
	}{
		{"GITLAB_HOST is the target", []string{"GITLAB_HOST=https://gitlab.corp.example:8443"}, false},
		{"GITLAB_HOST and API host are the target", []string{"GITLAB_HOST=" + host, "GITLAB_API_HOST=" + host}, false},
		{"API host as a URL", []string{"GITLAB_HOST=" + host, "GITLAB_API_HOST=https://" + host}, true},
		{"GITLAB_HOST unset", nil, true},
		{"GITLAB_HOST another port", []string{"GITLAB_HOST=gitlab.corp.example:9443"}, true},
		{"GITLAB_HOST another host", []string{"GITLAB_HOST=gitlab.other.example:8443"}, true},
		{"API host elsewhere", []string{"GITLAB_HOST=" + host, "GITLAB_API_HOST=gitlab.other.example"}, true},
		{"CI auto-login server elsewhere", []string{
			"GITLAB_HOST=" + host, "GLAB_ENABLE_CI_AUTOLOGIN=true", "GITLAB_CI=true", "CI_SERVER_FQDN=gitlab.other.example",
		}, true},
	} {
		checkPortedGlab(t, lookup, log, tc.env, tc.refuses, tc.name)
	}
}

func checkPortedGlab(t *testing.T, lookup []string, log string, extra []string, refuses bool, name string) {
	t.Helper()
	resetLog(t, log)
	env := append([]string{"HOME=" + t.TempDir()}, extra...)
	res, err := coreexec.Runner{}.Run(core.WithHost(t.Context(), "gitlab.corp.example:8443"), &core.Command{Argv: lookup, Env: env})
	calls := readLog(t, log)
	if refuses {
		var ref *core.RefusalError
		if !errors.As(err, &ref) || ref.Code != core.CodeHostMismatch || calls != "" {
			t.Errorf("%s: err = %v, glab calls %q; want a host-mismatch refusal and no spawn", name, err, calls)
		}
		return
	}
	if want := "mr list -R g/app --source-branch=fix-x\n"; err != nil || res.ExitCode != 0 || calls != want {
		t.Errorf("%s: err = %v exit %d, glab calls %q; want exactly %q", name, err, res.ExitCode, calls, want)
	}
}

func TestPathSpelledGlabIsGatedLikeGlab(t *testing.T) {
	log := stubGlab(t)
	path, err := osexec.LookPath("glab")
	if err != nil {
		t.Fatal(err)
	}
	env := []string{"HOME=" + t.TempDir()}
	ctx := core.WithHost(t.Context(), "gitlab.corp.example:8443")
	_, err = coreexec.Runner{}.Run(ctx, &core.Command{Argv: []string{path, "api", "user"}, Env: env})
	var ref *core.RefusalError
	if !errors.As(err, &ref) || ref.Code != core.CodeHostMismatch || readLog(t, log) != "" {
		t.Errorf("ported host, path-spelled glab: err = %v, glab calls %q; want a host-mismatch refusal and no spawn", err, readLog(t, log))
	}
	elsewhere := append([]string{"GITLAB_API_HOST=gitlab.corp.example"}, env...)
	_, err = coreexec.Runner{}.Run(core.WithHost(t.Context(), "gitlab.com"), &core.Command{Argv: []string{path, "api", "user"}, Env: elsewhere})
	if !errors.As(err, &ref) || ref.Code != core.CodeHostMismatch || readLog(t, log) != "" {
		t.Errorf("pinned host, API host elsewhere, path-spelled glab: err = %v, glab calls %q; want a host-mismatch refusal and no spawn", err, readLog(t, log))
	}
	if _, err = (coreexec.Runner{}).Run(core.WithHost(t.Context(), "gitlab.com"), &core.Command{Argv: []string{path, "api", "user"}, Env: env}); err != nil {
		t.Fatal(err)
	}
	if got, want := readLog(t, log), "api --hostname gitlab.com user\n"; got != want {
		t.Errorf("pinned host, path-spelled glab: glab calls %q, want %q", got, want)
	}
}
