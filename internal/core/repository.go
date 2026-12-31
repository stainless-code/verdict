package core

import (
	"context"
	"net/url"
	"strings"

	"github.com/stainless-code/verdict/internal/gitcmd"
)

// RepositoryName is what the repository in root is called in the record of a
// month's spend: the host and path of its origin, the same for each clone and
// for ssh and https. One without such a remote is called by its git folder,
// which all its worktrees share, and what is no repository by its own path.
func RepositoryName(ctx context.Context, cmdr Commander, root string) string {
	if name := repositoryName(gitLine(ctx, cmdr, root, "remote", "get-url", "origin")); name != "" {
		return name
	}
	if common := gitLine(ctx, cmdr, root, "rev-parse", "--path-format=absolute", "--git-common-dir"); common != "" {
		return common
	}
	return root
}

func gitLine(ctx context.Context, cmdr Commander, root string, args ...string) string {
	if cmdr == nil {
		return ""
	}
	res, err := cmdr.Run(ctx, &Command{Argv: gitcmd.Argv(root, args...), Env: gitcmd.Env(nil)})
	if err != nil || res.ExitCode != 0 || res.StdoutTruncated {
		return ""
	}
	return strings.TrimSpace(res.Stdout)
}

// repositoryName folds the case, since no host has two repositories that
// differ in it only. It never holds the credentials of a URL.
func repositoryName(remote string) string {
	host := remoteHost(remote)
	if host == "" {
		return ""
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if !strings.Contains(remote, "://") {
		remote = scpRemote(remote)
	}
	u, err := url.Parse(remote)
	if err != nil {
		return ""
	}
	repo := strings.TrimSuffix(strings.Trim(u.Path, slash), ".git")
	if host = strings.TrimPrefix(host, "ssh."); host == azureHost {
		repo = strings.Replace(strings.TrimPrefix(repo, "v3/"), "/_git/", slash, 1)
	}
	if repo == "" {
		return ""
	}
	return strings.ToLower(host + webPort(u) + slash + repo)
}

// webPort is the port that tells two servers on one host apart, "" for the
// usual one. That of ssh does not count: one server has it beside its port for
// https, and a repository must not have a limit for each way to reach it.
func webPort(u *url.URL) string {
	usual := map[string]string{schemeHTTP: "80", schemeHTTPS: "443"}[u.Scheme]
	if port := u.Port(); usual != "" && port != "" && port != usual {
		return ":" + port
	}
	return ""
}
