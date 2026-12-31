package core

import (
	"context"
	"testing"
)

// Two clones of one repository share its limit, however they reach it.
func TestARepositoryHasOneNameForEveryRemote(t *testing.T) {
	t.Parallel()
	const app = "github.com/acme/app"
	for remote, want := range map[string]string{
		"https://github.com/acme/app.git":                app,
		"https://someone:secret@github.com/Acme/App":     app,
		"git@github.com:acme/app.git":                    app,
		"ssh://git@github.com:22/acme/app/":              app,
		"https://github.com:443/acme/app.git":            app,
		"http://git.example.com:80/team/app":             "git.example.com/team/app",
		"https://git.example.com:8443/team/sub/app.git":  "git.example.com:8443/team/sub/app",
		"https://git.example.com:9443/team/sub/app.git":  "git.example.com:9443/team/sub/app",
		"ssh://git@git.example.com:2222/team/app.git":    "git.example.com/team/app",
		"ssh://git@ssh.github.com:443/acme/app.git":      app,
		"https://[2001:db8::1]:8443/team/app.git":        "[2001:db8::1]:8443/team/app",
		"git@ssh.dev.azure.com:v3/org/project/app":       "dev.azure.com/org/project/app",
		"https://org@dev.azure.com/org/project/_git/app": "dev.azure.com/org/project/app",
		"https://github.com/":                            "",
		"/srv/git/app.git":                               "",
		"file:///srv/git/app.git":                        "",
		"":                                               "",
	} {
		if got := repositoryName(remote); got != want {
			t.Errorf("repositoryName(%q) = %q, want %q", remote, got, want)
		}
	}
}

type answeringGit map[string]string

func (g answeringGit) Run(_ context.Context, cmd *Command) (Result, error) {
	for word, answer := range g {
		if cmd.Argv[len(cmd.Argv)-1] == word {
			return Result{Stdout: answer + "\n"}, nil
		}
	}
	return Result{ExitCode: 128}, nil
}

func TestARepositoryWithoutARemoteIsNamedByItsFolder(t *testing.T) {
	t.Parallel()
	const common = "/home/me/app/.git"
	for name, tc := range map[string]struct {
		git  answeringGit
		want string
	}{
		"a remote":        {answeringGit{"origin": "git@github.com:acme/app.git", "--git-common-dir": common}, "github.com/acme/app"},
		"none":            {answeringGit{"--git-common-dir": common}, common},
		"a folder's path": {answeringGit{"origin": "../app.git", "--git-common-dir": common}, common},
		"no git":          {nil, "/somewhere"},
	} {
		if got := RepositoryName(t.Context(), tc.git, "/somewhere"); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}
