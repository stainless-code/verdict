package core

import (
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// CodeHostMismatch is the refusal for a call verdict cannot pin to the
// target's host.
const CodeHostMismatch = "host-mismatch"

type hostKey struct{}

// WithHost returns ctx carrying the target's code host (an authority from
// [URLAuthority] or [RemoteHost]). An empty host returns ctx unchanged.
func WithHost(ctx context.Context, host string) context.Context {
	if host == "" {
		return ctx
	}
	return context.WithValue(ctx, hostKey{}, host)
}

// HostOf is the host [WithHost] pinned on ctx, or "" when none was.
func HostOf(ctx context.Context) string {
	if host, ok := ctx.Value(hostKey{}).(string); ok {
		return host
	}
	return ""
}

// URLAuthority is u's lowercase host[:port] with the scheme's default port
// dropped.
func URLAuthority(u *url.URL) string {
	host := strings.ToLower(u.Host)
	switch {
	case u.Scheme == schemeHTTPS && u.Port() == "443", u.Scheme == schemeHTTP && u.Port() == "80":
		return strings.ToLower(u.Hostname())
	}
	return host
}

// EnvHostAuthority reads a host variable (a bare host or a URL) as a
// [URLAuthority]; "" when unset or unreadable.
func EnvHostAuthority(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !IsTargetURL(raw) {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return URLAuthority(u)
}

const (
	schemeHTTPS   = "https"
	schemeHTTP    = "http"
	schemeSep     = "://"
	exeSuffix     = ".exe"
	pathSep       = "/"
	ghHostedParts = 3
)

const (
	pinGH         = "gh"
	pinGlab       = "glab"
	pinAPI        = "api"
	pinHostname   = "--hostname"
	pinRepo       = "--repo"
	pinRepoR      = "-R"
	pinVersion    = "--version"
	pinAuth       = "auth"
	pinStatus     = "status"
	authStatusEnd = 3
)

// PinHostArgv qualifies one gh or glab argv with host, so the call reaches
// host whatever the environment's default host is.
//
// Anything the pin cannot make the only host the CLI reads refuses with
// [CodeHostMismatch]. Other tools and an empty host pass through.
func PinHostArgv(argv []string, host string) ([]string, *RefusalError) {
	return pinArgv(argv, host, false)
}

// ToolName is the tool an argv[0] runs: the file name without its directory or
// a Windows `.exe`.
func ToolName(argv0 string) string {
	base := filepath.Base(argv0)
	if len(base) > len(exeSuffix) && strings.EqualFold(base[len(base)-len(exeSuffix):], exeSuffix) {
		return base[:len(base)-len(exeSuffix)]
	}
	return base
}

// PinHostArgvIn is [PinHostArgv] for a runner that can read the environment the
// child inherits (getenv).
func PinHostArgvIn(argv []string, host string, getenv func(string) string) ([]string, *RefusalError) {
	if host == "" || len(argv) < 2 || ToolName(argv[0]) != pinGlab || !strings.Contains(host, ":") {
		return PinHostArgv(argv, host)
	}
	if ref := GlabDefaultConflict(host, getenv); ref != nil {
		return nil, ref
	}
	return pinArgv(argv, host, true)
}

func pinArgv(argv []string, host string, defaultHost bool) ([]string, *RefusalError) {
	if host == "" || len(argv) < 2 || argv[1] == pinVersion {
		return argv, nil
	}
	repoSub, qualify := "pr", qualifyGH
	switch ToolName(argv[0]) {
	case pinGH:
	case pinGlab:
		repoSub, qualify = "mr", glabQualifier(defaultHost)
	default:
		return argv, nil
	}
	if strings.Contains(host, ":") && !defaultHost {
		return nil, unpinnable(argv, host, argv[0]+"'s --hostname takes no port")
	}
	switch {
	case argv[1] == pinAPI:
		return pinAPICall(argv, host, defaultHost)
	case slices.Equal(argv[1:min(len(argv), authStatusEnd)], []string{pinAuth, pinStatus}):
		return pinAuthStatus(argv, host, defaultHost)
	case argv[1] == repoSub:
		return pinRepoFlag(argv, host, qualify)
	}
	return nil, unpinnable(argv, host, "verdict has no host-qualified form for it")
}

func pinAPICall(argv []string, host string, defaultHost bool) ([]string, *RefusalError) {
	if hostFlags(argv) > 0 || slices.ContainsFunc(argv, isRepoFlag) {
		return nil, unpinnable(argv, host, "it already names a host or repository flag")
	}
	if slices.ContainsFunc(argv[2:], func(a string) bool {
		lower := strings.ToLower(a)
		return strings.HasPrefix(lower, schemeHTTPS+"://") || strings.HasPrefix(lower, schemeHTTP+"://")
	}) {
		return nil, unpinnable(argv, host, "its endpoint is an absolute URL, which overrides --hostname")
	}
	if defaultHost {
		return argv, nil
	}
	return slices.Concat(argv[:2], []string{pinHostname, host}, argv[2:]), nil
}

func pinAuthStatus(argv []string, host string, defaultHost bool) ([]string, *RefusalError) {
	if slices.ContainsFunc(argv, func(a string) bool { return a == "-h" || strings.HasPrefix(a, "-h=") }) {
		return nil, unpinnable(argv, host, "it names a host in the short -h form")
	}
	if defaultHost {
		return keepUnpinnedAuthStatus(argv, host)
	}
	switch at := slices.Index(argv, pinHostname); {
	case hostFlags(argv) == 0:
		return slices.Concat(argv, []string{pinHostname, host}), nil
	case hostFlags(argv) == 1 && at >= 0 && at+1 < len(argv) && strings.EqualFold(argv[at+1], host):
		return argv, nil
	}
	return nil, unpinnable(argv, host, "it already names another --hostname")
}

func keepUnpinnedAuthStatus(argv []string, host string) ([]string, *RefusalError) {
	if hostFlags(argv) > 0 {
		return nil, unpinnable(argv, host, "it names a --hostname, which takes no port")
	}
	return argv, nil
}

func pinRepoFlag(argv []string, host string, qualify func(repo, host string) (string, bool)) ([]string, *RefusalError) {
	if hostFlags(argv) > 0 {
		return nil, unpinnable(argv, host, "it already names a --hostname")
	}
	if n := len(slices.DeleteFunc(slices.Clone(argv), func(a string) bool { return !isRepoFlag(a) })); n != 1 {
		return nil, unpinnable(argv, host, "it does not name exactly one repository")
	}
	out := slices.Clone(argv)
	at := slices.IndexFunc(out, func(a string) bool { return a == pinRepo || a == pinRepoR })
	if at < 0 || at+1 >= len(out) {
		return nil, unpinnable(argv, host, "its repository is not in the spaced --repo/-R form")
	}
	qualified, ok := qualify(out[at+1], host)
	if !ok {
		return nil, unpinnable(argv, host, fmt.Sprintf("its repository %q names another host", out[at+1]))
	}
	out[at+1] = qualified
	return out, nil
}

func hostFlags(argv []string) int {
	return len(slices.DeleteFunc(slices.Clone(argv), func(a string) bool {
		return a != pinHostname && !strings.HasPrefix(a, pinHostname+"=")
	}))
}

func isRepoFlag(a string) bool {
	return a == pinRepo || strings.HasPrefix(a, pinRepo+"=") || strings.HasPrefix(a, pinRepoR)
}

func qualifyGH(repo, host string) (string, bool) {
	switch parts := strings.Split(repo, "/"); len(parts) {
	case ghHostedParts - 1:
		return host + "/" + repo, true
	case ghHostedParts:
		return repo, strings.EqualFold(parts[0], host)
	}
	return "", false
}

func qualifyGlab(repo, host string) (string, bool) {
	if !IsTargetURL(repo) {
		return schemeHTTPS + "://" + host + "/" + repo, true
	}
	u, err := url.Parse(repo)
	return repo, err == nil && URLAuthority(u) == host
}

func glabQualifier(defaultHost bool) func(repo, host string) (string, bool) {
	if defaultHost {
		return unqualifyGlab
	}
	return qualifyGlab
}

// unqualifyGlab is [qualifyGlab] for a call that carries no host.
//
// glab reads a bare name with a colon, or with a dotted first segment of three
// or more, as HOST/OWNER/REPO (internal/glrepo/repo.go FromFullName, `case 2`).
func unqualifyGlab(repo, host string) (string, bool) {
	if !IsTargetURL(repo) {
		return repo, hostFreeRepo(repo)
	}
	u, err := url.Parse(repo)
	if err != nil || u.RawQuery != "" || u.Fragment != "" || URLAuthority(u) != host {
		return "", false
	}
	// `-R https://h:8443/a.b/g/p` would otherwise become `a.b/g/p`, which
	// glab reads as host a.b.
	path := strings.Trim(u.Path, pathSep)
	return path, hostFreeRepo(path)
}

func hostFreeRepo(repo string) bool {
	parts := strings.Split(repo, pathSep)
	if repo == "" || strings.ContainsAny(repo, ":@") || slices.Contains(parts, "") {
		return false
	}
	return len(parts) < ghHostedParts || !strings.Contains(parts[0], ".")
}

func unpinnable(argv []string, host, why string) *RefusalError {
	return &RefusalError{Code: CodeHostMismatch, Message: Msgf(
		"refusing `%s %s`: the target is on %s, but %s, so the call could reach the tool's default host instead",
		argv[0], argv[1], host, why)}
}

// glab reads its API server from CI_SERVER_FQDN under CI auto-login, otherwise
// from GITLAB_API_HOST, ahead of --hostname.
const (
	envGlabAPIHost   = "GITLAB_API_HOST"
	envGlabCILogin   = "GLAB_ENABLE_CI_AUTOLOGIN"
	envGitLabCI      = "GITLAB_CI"
	envCIServerFQDN  = "CI_SERVER_FQDN"
	glabEndpointNote = "glab sends API calls to that server instead of the pinned --hostname"
)

// GlabEndpointConflict refuses a glab call pinned to host when the environment
// glab inherits (read through getenv) points its API at another server.
func GlabEndpointConflict(host string, getenv func(string) string) *RefusalError {
	if host == "" {
		return nil
	}
	name := envGlabAPIHost
	if glabCIAutologin(getenv) {
		name = envCIServerFQDN
	}
	return endpointConflict(host, name, getenv)
}

func endpointConflict(host, name string, getenv func(string) string) *RefusalError {
	configured := EnvHostAuthority(getenv(name))
	if configured == "" || strings.EqualFold(configured, host) {
		return nil
	}
	return &RefusalError{Code: CodeHostMismatch, Message: Msgf(
		"the target is on %s, but %s names %s and %s; unset %s, or set it to %s",
		host, name, configured, glabEndpointNote, name, host)}
}

// glab's own CI auto-login test is the literal "true" on both variables
// (internal/config/config_mapping.go CIAutologinEnabled).
func glabCIAutologin(getenv func(string) string) bool {
	return truthy(getenv(envGlabCILogin)) && truthy(getenv(envGitLabCI))
}

const (
	envGitLabHost = "GITLAB_HOST"
	envGlabRepo   = "GITLAB_REPO"
)

// GlabDefaultConflict is nil when the environment glab inherits (read through
// getenv) makes glab's own default host exactly host, a host with a port: the
// one case a call to it can go unpinned.
//
// glab behavior this relies on:
//   - --hostname takes no port (internal/glinstance/host.go
//     HostnameValidator).
//   - GITLAB_HOST keeps its port in the default host (cmdutils/factory.go
//     NewFactory) and is read ahead of GITLAB_URI and GL_HOST
//     (config.GetFromEnvWithSource).
//   - GITLAB_API_HOST is spliced unparsed into
//     `<protocol>://<api_host>/api/v4/` (glinstance.APIEndpoint).
//   - Under CI auto-login, CI_SERVER_FQDN overrides GITLAB_HOST
//     (config_mapping.go ciAutologinEnvOverrides).
//   - GITLAB_REPO makes an api call with no -R take its host from that
//     repository (cmdutils/repo_override.go).
func GlabDefaultConflict(host string, getenv func(string) string) *RefusalError {
	configured := EnvHostAuthority(getenv(envGitLabHost))
	switch {
	case configured != host:
		return &RefusalError{Code: CodeHostMismatch, Message: Msgf(
			"the target is on %s, but glab's --hostname takes no port, so verdict can run glab for it only when "+
				"glab's own default host is exactly that, and GITLAB_HOST is %s; set GITLAB_HOST to %s",
			host, orUnset(configured), host)}
	case hostEnvHasPath(getenv(envGitLabHost)):
		return &RefusalError{Code: CodeHostMismatch, Message: Msgf(
			"the target is on %s, but GITLAB_HOST carries a path, which glab reads as a subfolder of its default "+
				"host; set GITLAB_HOST to %s alone", host, host)}
	case strings.TrimSpace(getenv(envGlabRepo)) != "":
		return &RefusalError{Code: CodeHostMismatch, Message: Msgf(
			"the target is on %s, but GITLAB_REPO is set and glab would take its host from that repository on a call "+
				"with no -R; unset GITLAB_REPO", host)}
	}
	if api := strings.TrimSpace(getenv(envGlabAPIHost)); api != "" && !strings.EqualFold(api, host) {
		return &RefusalError{Code: CodeHostMismatch, Message: Msgf(
			"the target is on %s, but GITLAB_API_HOST is %q and glab reads it as a bare host:port (a scheme or a "+
				"path makes it a different server or a subfolder) and %s; unset GITLAB_API_HOST, or set it to %s",
			host, api, glabEndpointNote, host)}
	}
	if fqdn := strings.TrimSpace(getenv(envCIServerFQDN)); glabCIAutologin(getenv) && !strings.EqualFold(fqdn, host) {
		return &RefusalError{Code: CodeHostMismatch, Message: Msgf(
			"the target is on %s, but under glab's CI auto-login its default host is CI_SERVER_FQDN (%s), "+
				"not GITLAB_HOST, and glab reads it as a bare host:port; set CI_SERVER_FQDN to %s", host, orUnset(fqdn), host)}
	}
	return nil
}

func orUnset(v string) string {
	if v == "" {
		return "unset"
	}
	return v
}

func hostEnvHasPath(raw string) bool {
	raw = strings.TrimSpace(raw)
	if !IsTargetURL(raw) {
		raw = schemeHTTPS + schemeSep + raw
	}
	u, err := url.Parse(raw)
	return err != nil || strings.Trim(u.Path, pathSep) != "" || u.RawQuery != "" || u.Fragment != ""
}

func truthy(v string) bool {
	b, err := strconv.ParseBool(strings.TrimSpace(v))
	return err == nil && b
}
