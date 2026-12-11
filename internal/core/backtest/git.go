package backtest

import (
	"context"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/gitcmd"
	"github.com/stainless-code/verdict/internal/jq"
)

var errGitMissing = errors.New("git is not on PATH")

var errGitOutputCap = errors.New("output exceeded the capture cap")

func (st *state) git(ctx context.Context, dir string, args ...string) (string, int, string, error) {
	out, exit, stderr, truncated, err := st.gitCapped(ctx, commandOutputCap, dir, args...)
	if err != nil {
		return "", 0, "", err
	}
	if truncated {
		return "", 0, "", jq.Sealed("git "+args[0], errGitOutputCap)
	}
	return out, exit, stderr, nil
}

var gitPins = []string{
	"--literal-pathspecs",
	"-c", "core.quotepath=false",
	"-c", "color.ui=false",
	"-c", "log.showSignature=false",
}

var diffPins = []string{
	"--no-color",
	"--src-prefix=a/", "--dst-prefix=b/", "--diff-algorithm=myers",
}

var gitPinnedEnv = map[string]string{
	"GIT_CONFIG_NOSYSTEM":    "1",
	"GIT_CONFIG_GLOBAL":      os.DevNull,
	"GIT_PAGER":              "cat",
	"GIT_OPTIONAL_LOCKS":     "0",
	"GIT_TERMINAL_PROMPT":    "0",
	"GIT_NO_REPLACE_OBJECTS": "1",
	"LC_ALL":                 "C",
}

var gitInheritedRedirects = []string{
	"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY",
	"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_COMMON_DIR", "GIT_NAMESPACE",
	"GIT_PREFIX", "GIT_EXTERNAL_DIFF", "GIT_DIFF_OPTS",
}

func diffArgs(sub string, args ...string) []string {
	return slices.Concat([]string{sub}, diffPins, args)
}

var trustScopes = []string{"--system", "--global"}

func (st *state) readTrust(ctx context.Context) []string {
	var dirs []string
	for _, scope := range trustScopes {
		out, exit, err := st.gitUser(ctx, "config", scope, "--null", "--get-all", "safe.directory")
		if err != nil || exit != 0 {
			continue
		}
		dirs = append(dirs, splitTrust(out)...)
	}
	return dirs
}

func (st *state) gitUser(ctx context.Context, args ...string) (string, int, error) {
	cmd := &core.Command{
		Argv:      gitcmd.Argv("", args...),
		Env:       gitcmd.Env(gitUserEnv(st.snapshot())),
		OutputCap: commandOutputCap,
	}
	res, err := st.commander().Run(ctx, cmd)
	if err != nil {
		return "", 0, jq.Sealed("git config", err)
	}
	return res.Stdout, res.ExitCode, nil
}

func splitTrust(out string) []string {
	if out == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
}

func (st *state) trustArgs() []string {
	args := make([]string, 0, 2*len(st.trust))
	for _, dir := range st.trust {
		args = append(args, "-c", "safe.directory="+dir)
	}
	return args
}

func gitEnv(snapshot map[string]string) []string {
	return buildGitEnv(snapshot, false)
}

func gitUserEnv(snapshot map[string]string) []string {
	return buildGitEnv(snapshot, true)
}

func buildGitEnv(snapshot map[string]string, userConfig bool) []string {
	env := mergeGitEnv(snapshotEnv(snapshot, userConfig), userConfig)
	out := make([]string, 0, len(env))
	for _, name := range slices.Sorted(maps.Keys(env)) {
		out = append(out, name+"="+env[name])
	}
	return out
}

func snapshotEnv(snapshot map[string]string, userConfig bool) map[string]string {
	env := make(map[string]string, len(snapshot)+len(gitPinnedEnv))
	for name, value := range snapshot {
		if gitSnapDropped(name, userConfig) {
			continue
		}
		env[name] = value
	}
	return env
}

func mergeGitEnv(env map[string]string, userConfig bool) map[string]string {
	for name, value := range gitPinnedEnv {
		if userConfig && strings.HasPrefix(name, "GIT_CONFIG") {
			continue
		}
		env[name] = value
	}
	return env
}

func gitSnapDropped(name string, userConfig bool) bool {
	if slices.Contains(gitInheritedRedirects, name) {
		return true
	}
	return !userConfig && strings.HasPrefix(name, "GIT_CONFIG")
}

func (st *state) gitCapped(
	ctx context.Context, limit int, dir string, args ...string,
) (string, int, string, bool, error) {
	argv := gitcmd.Argv(dir, slices.Concat(st.trustArgs(), gitPins, args)...)
	cmd := &core.Command{Argv: argv, Env: gitcmd.Env(gitEnv(st.snapshot())), OutputCap: limit}
	res, err := st.commander().Run(ctx, cmd)
	if err != nil {
		if _, ok := errors.AsType[*core.MissingToolError](err); ok {
			return "", 0, "", false, errGitMissing //nolint:wrapcheck // sealed local sentinel
		}
		if _, ok := errors.AsType[*core.OutputCappedError](err); ok {
			return res.Stdout, res.ExitCode, res.Stderr, true, nil
		}
		return "", 0, "", false, jq.Sealed("git "+gitcmd.Subcommand(argv), err)
	}
	return res.Stdout, res.ExitCode, res.Stderr, res.StdoutTruncated, nil
}

func (st *state) snapshot() map[string]string {
	if st.rt == nil {
		return nil
	}
	return st.rt.Env
}

func (st *state) revParse(ctx context.Context, spec string) (string, bool) {
	out, exit, _, err := st.git(ctx, st.root, "rev-parse", "--verify", "--end-of-options", spec+"^{commit}")
	if err != nil || exit != 0 {
		return "", false
	}
	sha := strings.TrimSpace(firstLine(out))
	if !hexRe.MatchString(sha) {
		return "", false
	}
	return sha, true
}

func (st *state) isAncestor(ctx context.Context, a, b string) (bool, *core.RefusalError) {
	_, exit, stderr, err := st.git(ctx, st.root, "merge-base", "--is-ancestor", a, b)
	if err != nil {
		return false, st.gitFailure(ctx, err.Error())
	}
	switch exit {
	case 0:
		return true, nil
	case 1:
		return false, nil
	default:
		return false, st.gitFailure(ctx, "git merge-base failed: "+firstLine(stderr))
	}
}

func (st *state) parents(ctx context.Context, sha string) ([]string, *core.RefusalError) {
	out, exit, stderr, err := st.git(ctx, st.root, "rev-list", "--parents", "-n", "1", sha)
	if err != nil {
		return nil, st.gitFailure(ctx, err.Error())
	}
	if exit != 0 {
		return nil, st.gitFailure(ctx, "git rev-list failed for "+short(sha)+": "+firstLine(stderr))
	}
	fields := strings.Fields(firstLine(out))
	if len(fields) == 0 {
		return nil, st.refuse(codeBacktestFail, "git rev-list printed no commit for "+short(sha))
	}
	return fields[1:], nil
}

func (st *state) mergeBase(ctx context.Context, a, b string) (string, *core.RefusalError) {
	out, exit, stderr, err := st.git(ctx, st.root, "merge-base", a, b)
	if err != nil {
		return "", st.gitFailure(ctx, err.Error())
	}
	switch exit {
	case 0:
		return strings.TrimSpace(firstLine(out)), nil
	case 1:
		return "", nil
	default:
		return "", st.gitFailure(ctx, "git merge-base failed: "+firstLine(stderr))
	}
}

func (st *state) commitDate(ctx context.Context, sha string) (string, *core.RefusalError) {
	out, exit, stderr, err := st.git(ctx, st.root, diffArgs("show", "-s", "--format=%cI", sha)...)
	if err != nil {
		return "", st.gitFailure(ctx, err.Error())
	}
	if exit != 0 {
		return "", st.gitFailure(ctx, "git show failed for "+short(sha)+": "+firstLine(stderr))
	}
	at, err := time.Parse(time.RFC3339, strings.TrimSpace(firstLine(out)))
	if err != nil {
		return "", st.refuse(codeBacktestFail, "unreadable commit date for "+short(sha))
	}
	return at.UTC().Format(gitDateLayout), nil
}

func (st *state) commitBefore(ctx context.Context, until, cutoff string) (string, *core.RefusalError) {
	out, exit, stderr, err := st.git(ctx, st.root, "rev-list", "-1", "--before="+cutoff, until)
	if err != nil {
		return "", st.gitFailure(ctx, err.Error())
	}
	if exit != 0 {
		return "", st.gitFailure(ctx, "git rev-list failed: "+firstLine(stderr))
	}
	return strings.TrimSpace(firstLine(out)), nil
}

func (st *state) rootCommit(ctx context.Context, until string) (string, *core.RefusalError) {
	out, exit, stderr, err := st.git(ctx, st.root, "rev-list", "--max-parents=0", "--reverse", until)
	if err != nil {
		return "", st.gitFailure(ctx, err.Error())
	}
	if exit != 0 {
		return "", st.gitFailure(ctx, "git rev-list failed: "+firstLine(stderr))
	}
	return strings.TrimSpace(firstLine(out)), nil
}

func (st *state) subjectBody(ctx context.Context, sha string) (string, string, *core.RefusalError) {
	out, exit, stderr, err := st.git(ctx, st.root, diffArgs("show", "-s", "--format=%s%x00%b", sha)...)
	if err != nil {
		return "", "", st.gitFailure(ctx, err.Error())
	}
	if exit != 0 {
		return "", "", st.gitFailure(ctx, "git show failed for "+short(sha)+": "+firstLine(stderr))
	}
	subject, body, _ := strings.Cut(out, "\x00")
	return strings.TrimSpace(subject), strings.TrimSpace(body), nil
}
