package target

import (
	"cmp"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
)

const (
	providerForgejo = "forgejo"
	envGitLabHost   = "GITLAB_HOST"
	envForgejoHost  = "FORGEJO_HOST"
)

func hostConflict(provider, host string, env map[string]string, q *Request) *core.RefusalError {
	switch {
	case host == "":
		return nil
	case provider == providerGitLab && strings.Contains(host, ":"):
		return glabPortConflict(host, env, q)
	case provider == providerGitHub && strings.Contains(host, ":"):
		return ghPortConflict(host, q)
	case provider == providerGitLab:
		return cmp.Or(gitlabPortConflict(host, core.EnvHostAuthority(env[envGitLabHost]), q),
			core.GlabEndpointConflict(host, func(name string) string { return env[name] }))
	case provider == providerForgejo:
		return forgejoConflict(host, core.EnvHostAuthority(env[envForgejoHost]))
	}
	return nil
}

func typedTarget(repo, number, provider string, q *Request) string {
	args := repo
	if !q.RepoOnly {
		args += " " + number
	}
	if providerFlagVerbs[q.Verb] {
		args += " --provider " + provider
	}
	return "pass " + args
}

func glabPortConflict(host string, env map[string]string, q *Request) *core.RefusalError {
	ref := core.GlabDefaultConflict(host, func(name string) string { return env[name] })
	if ref != nil {
		ref.Message = core.Msgf("%s; or, to let glab decide, %s",
			core.Trusted(ref.Message), core.Trusted(typedTarget("<group/project>", "<mr>", providerGitLab, q)))
	}
	return ref
}

func ghPortConflict(host string, q *Request) *core.RefusalError {
	return mismatch("the target is on %s, but gh's --hostname takes no port, so verdict cannot name that host "+
		"on a gh call and gh would pick its own (the working directory's remote, else GH_HOST, else github.com); "+
		"to let gh decide, %s", host, typedTarget("<owner/repo>", "<pr>", providerGitHub, q))
}

func forgejoConflict(host, configured string) *core.RefusalError {
	if configured == "" || configured == host {
		return nil
	}
	return mismatch("the target is on %s, but FORGEJO_HOST names %s and every Forgejo call goes there "+
		"with FORGEJO_TOKEN; set FORGEJO_HOST and FORGEJO_TOKEN for %s, or pass a target on %s",
		host, configured, host, configured)
}

func gitlabPortConflict(host, configured string, q *Request) *core.RefusalError {
	name, _, _ := strings.Cut(configured, ":")
	if configured == "" || configured == host || !strings.EqualFold(name, host) {
		return nil
	}
	return mismatch("the target is on %s (an ssh origin names no web port), but GITLAB_HOST names %s, the same "+
		"server on another port, and glab's --hostname cannot carry a port; to let glab decide, %s",
		host, configured, typedTarget("<group/project>", "<mr>", providerGitLab, q))
}

func mismatch(format string, a ...any) *core.RefusalError {
	return &core.RefusalError{Code: core.CodeHostMismatch, Message: core.Msgf(format, a...)}
}
