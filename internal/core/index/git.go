package indexcore

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/gitcmd"
)

var gitPins = []string{
	"--literal-pathspecs",
	"-c", "core.quotepath=false",
	"-c", "color.ui=false",
	"-c", "diff.renames=false",
	"-c", "log.showSignature=false",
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

// trustScopes are git's protected config scopes: safe.directory is honored
// from these and from the command line, never from the repository itself.
var trustScopes = []string{"--system", "--global"}

const (
	batchHeaderFields = 3
	lsTreeFields      = 4
	lsTreeSizeIndex   = 3
	decimalBase       = 10
	trustOutputCap    = 64 << 10
	shortSHA          = 12
	newline           = "\n"
)

const gitOutputCap = 97 << 20

var shaRe = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

func (st *state) commander() core.Commander {
	if st.req.Runtime == nil {
		return nil
	}
	return st.req.Commander
}

func (st *state) snapshot() map[string]string {
	if st.req.Runtime == nil {
		return nil
	}
	return st.req.Env
}

func (st *state) git(ctx context.Context, dir string, args ...string) (string, int, string, error) {
	return st.gitCapped(ctx, gitOutputCap, dir, args...)
}

func (st *state) gitCapped(
	ctx context.Context, limit int, dir string, args ...string,
) (string, int, string, error) {
	cmdr := st.commander()
	if cmdr == nil {
		return "", 0, "", &core.RefusalError{Code: codeIndexFailed, Message: "index needs a command runner"}
	}
	argv := gitcmd.Argv(dir, slices.Concat(st.trustArgs(), gitPins, args)...)
	res, err := cmdr.Run(ctx, &core.Command{Argv: argv, Env: gitcmd.Env(st.gitEnv(false)), OutputCap: limit})
	if err != nil {
		if _, ok := errors.AsType[*core.MissingToolError](err); ok {
			return "", 0, "", &core.RefusalError{Code: "missing-tool", Message: "git is not on PATH"}
		}
		if capErr, ok := errors.AsType[*core.OutputCappedError](err); ok {
			return "", 0, "", &core.RefusalError{
				Code: codeIndexCapped, Message: core.Msgf("%s", capMessage("git output", capErr)),
			}
		}
		return "", 0, "", &core.RefusalError{Code: codeIndexFailed, Message: core.Msgf("git %s failed: %s", args[0], err.Error())}
	}
	return res.Stdout, res.ExitCode, res.Stderr, nil
}

func asRefusal(err error) *core.RefusalError {
	if ref, ok := errors.AsType[*core.RefusalError](err); ok {
		return ref
	}
	return &core.RefusalError{Code: codeIndexFailed, Message: core.Msgf("%v", err)}
}

func (st *state) gitBatch(ctx context.Context, dir string, blobs []string) (map[string][]byte, *core.RefusalError) {
	if len(blobs) == 0 {
		return map[string][]byte{}, nil
	}
	cmdr := st.commander()
	if cmdr == nil {
		return nil, &core.RefusalError{Code: codeIndexFailed, Message: "index needs a command runner"}
	}
	argv := gitcmd.Argv(dir, slices.Concat(st.trustArgs(), gitPins, []string{"cat-file", "--batch"})...)
	stdin := strings.NewReader(strings.Join(blobs, newline) + newline)
	env := gitcmd.Env(st.gitEnv(false))
	res, err := cmdr.Run(ctx, &core.Command{Argv: argv, Env: env, OutputCap: gitOutputCap, Stdin: stdin})
	if err != nil {
		return nil, batchRefusal(err)
	}
	if res.ExitCode != 0 {
		return nil, &core.RefusalError{Code: codeIndexFailed, Message: core.Msgf("git cat-file failed: %s", firstLine(res.Stderr))}
	}
	objects, ref := parseBatch(res.Stdout)
	if ref != nil {
		return nil, ref
	}
	return objects, nil
}

func batchRefusal(err error) *core.RefusalError {
	if _, ok := errors.AsType[*core.MissingToolError](err); ok {
		return &core.RefusalError{Code: "missing-tool", Message: "git is not on PATH"}
	}
	if capErr, ok := errors.AsType[*core.OutputCappedError](err); ok {
		return &core.RefusalError{Code: codeIndexCapped, Message: core.Msgf("%s", capMessage("git cat-file output", capErr))}
	}
	return &core.RefusalError{Code: codeIndexFailed, Message: core.Msgf("git cat-file failed: %s", err.Error())}
}

func capMessage(subject string, capErr *core.OutputCappedError) string {
	if capErr.ReadBytes <= 0 {
		return fmt.Sprintf("%s exceeded the %d-byte capture cap", subject, gitOutputCap)
	}
	return fmt.Sprintf("%s exceeded the %d-byte capture cap after %d bytes",
		subject, capErr.Limit, capErr.ReadBytes)
}

//nolint:revive // the git stream and environment matrix reads as one block
func parseBatch(stream string) (map[string][]byte, *core.RefusalError) {
	objects := make(map[string][]byte)
	rest := stream
	for rest != "" {
		header, after, ok := strings.Cut(rest, newline)
		if !ok {
			return nil, &core.RefusalError{Code: codeIndexCorrupt, Message: "git cat-file returned a truncated header"}
		}
		fields := strings.Fields(header)
		if len(fields) < batchHeaderFields || fields[1] != "blob" {
			return nil, &core.RefusalError{Code: codeIndexCorrupt, Message: "git cat-file returned an unexpected record"}
		}
		size, ok := atoi(fields[2])
		if !ok || size < 0 || size > len(after) {
			return nil, &core.RefusalError{Code: codeIndexCorrupt, Message: "git cat-file returned a truncated blob"}
		}
		objects[fields[0]] = []byte(after[:size])
		if size == len(after) {
			rest = ""
			continue
		}
		if after[size] != newline[0] {
			return nil, &core.RefusalError{Code: codeIndexCorrupt, Message: "git cat-file returned a malformed blob"}
		}
		rest = after[size+1:]
	}
	return objects, nil
}

func atoi(s string) (int, bool) {
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, false
		}
		n = n*decimalBase + int(r-'0')
		if n < 0 {
			return 0, false
		}
	}
	return n, true
}

//nolint:revive // the git stream and environment matrix reads as one block
func (st *state) gitEnv(userConfig bool) []string {
	env := make(map[string]string)
	for name, value := range st.snapshot() {
		if slices.Contains(gitInheritedRedirects, name) {
			continue
		}
		if !userConfig && strings.HasPrefix(name, "GIT_CONFIG") {
			continue
		}
		env[name] = value
	}
	for name, value := range gitPinnedEnv {
		if userConfig && strings.HasPrefix(name, "GIT_CONFIG") {
			continue
		}
		env[name] = value
	}
	out := make([]string, 0, len(env))
	for _, name := range slices.Sorted(maps.Keys(env)) {
		out = append(out, name+"="+env[name])
	}
	return out
}

func (st *state) readTrust(ctx context.Context, dir string) []string {
	cmdr := st.commander()
	if cmdr == nil {
		return nil
	}
	var dirs []string
	for _, scope := range trustScopes {
		argv := gitcmd.Argv(dir, "config", scope, "--null", "--get-all", "safe.directory")
		res, err := cmdr.Run(ctx, &core.Command{Argv: argv, Env: gitcmd.Env(st.gitEnv(true)), OutputCap: trustOutputCap})
		if err != nil || res.ExitCode != 0 || res.Stdout == "" {
			continue
		}
		dirs = append(dirs, strings.Split(strings.TrimSuffix(res.Stdout, "\x00"), "\x00")...)
	}
	return dirs
}

func (st *state) trustArgs() []string {
	args := make([]string, 0, 2*len(st.trust))
	for _, dir := range st.trust {
		args = append(args, "-c", "safe.directory="+dir)
	}
	return args
}

func (st *state) resolveTree(ctx context.Context, dir, ref string) (string, *core.RefusalError) {
	return st.revParse(ctx, dir, ref+"^{tree}", "tree")
}

func (st *state) resolveCommit(ctx context.Context, dir, ref string) (string, *core.RefusalError) {
	return st.revParse(ctx, dir, ref+"^{commit}", "commit")
}

func (st *state) revParse(ctx context.Context, dir, spec, kind string) (string, *core.RefusalError) {
	out, exit, stderr, err := st.git(ctx, dir, "rev-parse", "--verify", "--end-of-options", spec)
	if err != nil {
		return "", asRefusal(err)
	}
	if exit != 0 {
		return "", &core.RefusalError{Code: "bad-at", Message: core.Msgf("cannot resolve %s: %s", spec, firstLine(stderr))}
	}
	sha := strings.TrimSpace(firstLine(out))
	if !shaRe.MatchString(sha) {
		return "", &core.RefusalError{Code: "bad-at", Message: core.Msgf("cannot resolve %s to a %s", spec, kind)}
	}
	return sha, nil
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), newline)
	return line
}

func short(sha string) string {
	if len(sha) <= shortSHA {
		return sha
	}
	return sha[:shortSHA]
}

type treeEntry struct {
	Path string
	Blob string
	Mode string
	Size int64
}

func (st *state) lsTree(ctx context.Context, dir, tree string) ([]treeEntry, *core.RefusalError) {
	out, exit, stderr, err := st.git(ctx, dir, "ls-tree", "-r", "-l", "-z", tree)
	if err != nil {
		return nil, asRefusal(err)
	}
	if exit != 0 {
		return nil, &core.RefusalError{Code: codeIndexFailed, Message: core.Msgf("git ls-tree failed: %s", firstLine(stderr))}
	}
	return parseLsTree(out)
}

//nolint:revive // the git stream and environment matrix reads as one block
func parseLsTree(out string) ([]treeEntry, *core.RefusalError) {
	var entries []treeEntry
	for record := range strings.SplitSeq(out, "\x00") {
		if record == "" {
			continue
		}
		meta, path, ok := strings.Cut(record, "\t")
		if !ok {
			return nil, &core.RefusalError{Code: codeIndexFailed, Message: "git ls-tree returned a malformed record"}
		}
		fields := strings.Fields(meta)
		if len(fields) != lsTreeFields || fields[1] != "blob" {
			continue
		}
		size, ok := atoi(fields[lsTreeSizeIndex])
		if !ok {
			continue
		}
		entries = append(entries, treeEntry{Mode: fields[0], Blob: fields[2], Size: int64(size), Path: path})
	}
	return entries, nil
}

//nolint:revive // the git stream and environment matrix reads as one block
func (st *state) readModule(ctx context.Context, dir string, entries []treeEntry) string {
	for _, e := range entries {
		if e.Path != "go.mod" {
			continue
		}
		out, exit, _, err := st.git(ctx, dir, "cat-file", "blob", e.Blob)
		if err != nil || exit != 0 {
			return ""
		}
		for line := range strings.SplitSeq(out, newline) {
			rest, ok := strings.CutPrefix(strings.TrimSpace(line), "module ")
			if ok {
				return strings.TrimSpace(rest)
			}
		}
	}
	return ""
}
