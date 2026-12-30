// Package gitcmd builds every git command verdict runs, so none of them runs
// a program the reviewed content chose.
//
// A checkout under review is untrusted: its tree can set `core.hooksPath` to
// an in-tree directory (husky, lefthook), and its `.gitattributes` can route
// files through any clean, smudge, or process filter, textconv, or external
// diff driver the operator configured — git-lfs among them, which a PR's
// `.lfsconfig` can point at a URL of its choosing. A variable a parent git
// exported (inside a hook, or under `git -c`) can retarget a call at another
// repository or index, or turn hooks back on through GIT_CONFIG_PARAMETERS.
//
// [Argv] and [Env] close all of that for every call: the repository is named
// with -C, no hook and no fsmonitor program runs, a diff runs no external
// diff or textconv driver, and of the inherited GIT_* variables only the few
// that change nothing it reads get through. Clean and process
// filters still run where git needs them to read a working tree as git
// itself sees it (status, a working-tree diff, add); a call that writes a
// working tree, or cleans one into the blobs a receipt names, passes
// [FilterOptions] so no filter runs at all.
//
// The package is a leaf: it imports no other repository package, so the
// contract root and every service can build their git calls here.
package gitcmd

import (
	"os"
	"slices"
	"strconv"
	"strings"
)

const bin = "git"

const (
	optRepo    = "-C"
	optConfig  = "-c"
	setTo      = "="
	off        = "false"
	noExtDiff  = "--no-ext-diff"
	noTextconv = "--no-textconv"
	rootPrefix = 3
)

var safety = []string{
	"core.hooksPath", os.DevNull,
	"core.fsmonitor", off,
}

// rendering settles the operator's settings that change what a diff shows or
// how it is written: verdict parses what git prints, and one of them,
// diff.relative, leaves out all that is outside the current directory. How much
// context a change gets and which algorithm finds it stay the operator's.
var rendering = []string{
	"color.diff", off,
	"diff.dstPrefix", "b/",
	"diff.mnemonicPrefix", off,
	"diff.noPrefix", off,
	"diff.orderFile", os.DevNull,
	"diff.relative", off,
	"diff.renames", "true",
	"diff.srcPrefix", "a/",
	"diff.submodule", "short",
	"diff.suppressBlankEmpty", off,
}

var diffSafety = map[string][]string{
	"diff":  {noExtDiff, noTextconv},
	"log":   {noExtDiff, noTextconv},
	"show":  {noExtDiff, noTextconv},
	"blame": {noTextconv},
}

// passed are the only GIT_* variables that reach git from the environment: how
// it reaches a remote and signs in, where it looks for settings and where it
// stops looking, whom it names, and what it logs. Every other one is dropped,
// also those of a later git: GIT_DIR points it at another repository,
// GIT_LITERAL_PATHSPECS makes it read no path pattern, GIT_EXTERNAL_DIFF and
// GIT_DIFF_OPTS change what a diff shows.
var passed = []string{
	"GIT_ALLOW_PROTOCOL", "GIT_ASKPASS", "GIT_CEILING_DIRECTORIES", "GIT_CONFIG_COUNT", "GIT_CONFIG_GLOBAL",
	"GIT_CONFIG_NOSYSTEM", "GIT_CONFIG_SYSTEM", "GIT_CURL_VERBOSE", "GIT_DISCOVERY_ACROSS_FILESYSTEM",
	"GIT_NO_LAZY_FETCH", "GIT_NO_REPLACE_OBJECTS", "GIT_OPTIONAL_LOCKS", "GIT_PAGER", "GIT_PROTOCOL_FROM_USER",
	"GIT_PROXY_COMMAND", "GIT_SSH", "GIT_SSH_COMMAND", "GIT_SSH_VARIANT", "GIT_TERMINAL_PROMPT",
	// It only makes git refuse a repository.
	"GIT_TEST_ASSUME_DIFFERENT_OWNER",
}

var passedPrefixes = []string{
	"GIT_AUTHOR_", "GIT_COMMITTER_", "GIT_CONFIG_KEY_", "GIT_CONFIG_VALUE_", "GIT_HTTP_", "GIT_LFS_", "GIT_SSL_",
	"GIT_TRACE",
}

var transportHelpers = []string{"GIT_ASKPASS", "SSH_ASKPASS", "GIT_SSH", "GIT_SSH_COMMAND", "GIT_PROXY_COMMAND"}

// Inherited reports a variable [Env] drops from every call. Names match
// whatever their case: Windows reads them that way.
func Inherited(name string) bool {
	name = strings.ToUpper(name)
	return strings.HasPrefix(name, "GIT_") && !slices.Contains(passed, name) &&
		!slices.ContainsFunc(passedPrefixes, func(prefix string) bool { return strings.HasPrefix(name, prefix) })
}

// TransportHelper reports a variable that names a transport helper program,
// for a call that must not reach the network with the operator's own.
func TransportHelper(name string) bool { return slices.Contains(transportHelpers, name) }

// Argv returns `git -C <root> <options> -c core.hooksPath=… -c
// core.fsmonitor=false <subcommand> [diff flags] <rest>` for args, which may
// open with global options of the caller's own (`-c key=value`,
// `--literal-pathspecs`) before the subcommand. The safety settings follow
// the caller's options, so the last -c wins for them; a subcommand that
// renders content gets --no-ext-diff and --no-textconv (blame, which takes
// no external diff, gets --no-textconv). An empty root names the current
// directory.
func Argv(root string, args ...string) []string {
	if root == "" {
		root = "."
	}
	at := subcommandIndex(args)
	argv := slices.Concat([]string{bin, optRepo, root}, args[:at], safetyOptions())
	if at < len(args) {
		sub := args[at]
		argv = slices.Concat(argv, []string{sub}, diffSafety[sub], args[at+1:])
	}
	return argv
}

// Env returns base — the process environment when base is nil — without the
// [Inherited] variables, with the safety
// settings appended through GIT_CONFIG_COUNT after any entries base already
// carries. [Argv] sets them again as -c options, which outrank the
// environment; both are set so neither alone is load-bearing.
func Env(base []string) []string {
	if base == nil {
		base = os.Environ()
	}
	env := slices.DeleteFunc(slices.Clone(base), func(e string) bool {
		name, _, _ := strings.Cut(e, setTo)
		return Inherited(name)
	})
	return WithConfig(env, safety...)
}

// ReviewEnv is [Env] for the calls that read a reviewed change: whatever the
// operator's settings, they show all of it, and in the format verdict parses.
func ReviewEnv() []string { return Env(WithConfig(os.Environ(), rendering...)) }

// WithConfig appends key/value pairs to env as command-scope configuration
// through GIT_CONFIG_COUNT, after the entries env already carries.
func WithConfig(env []string, kv ...string) []string {
	count := configCount(env)
	for i := 0; i+1 < len(kv); i += 2 {
		n := strconv.Itoa(count + i/2)
		env = append(env, "GIT_CONFIG_KEY_"+n+setTo+kv[i], "GIT_CONFIG_VALUE_"+n+setTo+kv[i+1])
	}
	return append(env, "GIT_CONFIG_COUNT="+strconv.Itoa(count+len(kv)/2))
}

func configCount(env []string) int {
	count := 0
	for _, e := range env {
		v, ok := strings.CutPrefix(e, "GIT_CONFIG_COUNT=")
		if n, err := strconv.Atoi(v); ok && err == nil && n > 0 {
			count = n
		}
	}
	return count
}

// ListFilters are the args that list the configured filter drivers' keys,
// NUL-terminated, for [FilterOptions]. git exits 1 when there are none.
var ListFilters = []string{"config", "-z", "--name-only", "--get-regexp", `^filter\.`}

// FilterOptions turns a [ListFilters] listing into the global options that
// switch every listed driver off for one call: an empty clean, smudge, and
// process command is no filter, and required=false lets a file whose driver
// is off pass through as its blob bytes (or, cleaned, as its working-tree
// bytes). A call that writes a working tree from reviewed content, or cleans
// a checkout into blobs, passes them, so it runs no filter program — git-lfs
// included — that the content's attributes select. A driver is only
// ever named by configuration, which the reviewed tree cannot write, so the
// listing names every driver an attribute could reach.
func FilterOptions(listing string) []string {
	var opts []string
	for _, d := range FilterDrivers(listing) {
		key := "filter." + d + "."
		opts = append(opts,
			optConfig, key+"clean"+setTo, optConfig, key+"smudge"+setTo, optConfig, key+"process"+setTo,
			optConfig, key+"required"+setTo+"false")
	}
	return opts
}

// FilterDrivers names the drivers a [ListFilters] listing configures, in
// listing order.
func FilterDrivers(listing string) []string {
	var drivers []string
	for key := range strings.SplitSeq(listing, "\x00") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(key), "filter.")
		dot := strings.LastIndexByte(rest, '.')
		if !ok || dot <= 0 || slices.Contains(drivers, rest[:dot]) {
			continue
		}
		drivers = append(drivers, rest[:dot])
	}
	return drivers
}

// Split undoes [Argv]: it returns the root and the caller's own args, without
// the settings and flags Argv added. ok is false for an argv Argv did not
// build, so a test seam that answers on the caller's args can also require
// that every git call it sees carries the safety settings.
func Split(argv []string) (root string, args []string, ok bool) {
	if len(argv) < rootPrefix || argv[0] != bin || argv[1] != optRepo {
		return "", nil, false
	}
	root, rest := argv[rootPrefix-1], argv[rootPrefix:]
	opts := safetyOptions()
	at := subcommandIndex(rest)
	if at < len(opts) || !slices.Equal(rest[at-len(opts):at], opts) {
		return "", nil, false
	}
	args = slices.Concat(rest[:at-len(opts)], rest[at:])
	if at == len(rest) {
		return root, args, true
	}
	sub := at - len(opts)
	flags := diffSafety[args[sub]]
	tail := args[sub+1:]
	if len(tail) < len(flags) || !slices.Equal(tail[:len(flags)], flags) {
		return "", nil, false
	}
	return root, slices.Concat(args[:sub+1], tail[len(flags):]), true
}

// Subcommand names the subcommand an [Argv] argv runs, for error text.
func Subcommand(argv []string) string {
	if _, args, ok := Split(argv); ok {
		if at := subcommandIndex(args); at < len(args) {
			return args[at]
		}
	}
	return bin
}

func safetyOptions() []string {
	opts := make([]string, 0, len(safety))
	for i := 0; i+1 < len(safety); i += 2 {
		opts = append(opts, optConfig, safety[i]+setTo+safety[i+1])
	}
	return opts
}

func subcommandIndex(args []string) int {
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == optConfig || args[i] == optRepo:
			i++
		case args[i] == "--version" || !strings.HasPrefix(args[i], "-"):
			return i
		}
	}
	return len(args)
}
