// Package childenv gives every process verdict starts a home that is
// absolute. A tool joins an unset or relative HOME to the directory it runs
// in, which can be the checkout under review: `gh` then reads, and writes,
// that tree's `.config/gh`.
package childenv

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/jq"
)

const (
	envHome    = "HOME"
	envProfile = "USERPROFILE"
	windows    = "windows"
	setTo      = "="
)

// baseDirs are the XDG directories tools prefer to HOME, and the global git
// config file. The specification says a relative XDG directory is ignored;
// `gh` and `git` read it all the same.
var baseDirs = []string{"XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "GIT_CONFIG_GLOBAL"}

// placed is every variable that names where a child reads its home, config
// or logins: baseDirs and each credential store's relocation variable.
var placed = append(slices.Clone(baseDirs), hostsandbox.RelocationVars()...)

// Apply settles the environment cmd is about to start with, so call it once
// Env and Dir are set. A HOME that is unset or relative becomes the account's
// home from the user database, and a relative XDG base directory, or a
// relative value of any variable that relocates a tool's config or logins
// (GH_CONFIG_DIR, CODEX_HOME, CLAUDE_CONFIG_DIR, …), is dropped.
// An environment that needs neither is left as it is. With no home to give,
// it returns an error and cmd must not start.
func Apply(cmd *exec.Cmd) error {
	env, changed, err := settle(cmd.Environ(), runtime.GOOS, hostsandbox.AccountHome)
	if changed {
		cmd.Env = env
	}
	return err
}

func settle(env []string, goos string, account func() string) (out []string, changed bool, err error) {
	out = slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		name, value, _ := strings.Cut(kv, setTo)
		return slices.ContainsFunc(placed, func(dir string) bool { return same(name, dir, goos) }) &&
			relative(value)
	})
	changed = len(out) != len(env)
	home := lookup(out, envHome, goos)
	// Windows sets USERPROFILE, not HOME, and git reads HOMEDRIVE and
	// HOMEPATH ahead of it, so adding a HOME there would move its config.
	if filepath.IsAbs(home) || goos == windows && home == "" && filepath.IsAbs(lookup(out, envProfile, goos)) {
		return out, changed, nil
	}
	dir := account()
	if !filepath.IsAbs(dir) {
		reason := "HOME is unset"
		if home != "" {
			reason = `HOME "` + home + `" is not an absolute path`
		}
		return nil, false, jq.NewErrf("%s, and the user database names no home directory for this account, "+
			"so nothing is started: set HOME to your home directory", reason)
	}
	out = slices.DeleteFunc(out, func(kv string) bool {
		name, _, _ := strings.Cut(kv, setTo)
		return same(name, envHome, goos)
	})
	return append(out, envHome+setTo+dir), true, nil
}

// relative reports whether any entry of value, a path or a path list such as
// KUBECONFIG, would resolve against the directory the child runs in.
func relative(value string) bool {
	return slices.ContainsFunc(filepath.SplitList(value), func(entry string) bool {
		return entry != "" && !filepath.IsAbs(entry)
	})
}

// lookup is the value the child reads for name: the last entry wins.
func lookup(env []string, name, goos string) string {
	value := ""
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, setTo); ok && same(k, name, goos) {
			value = v
		}
	}
	return value
}

// same compares variable names the way the OS does: Windows ignores case.
func same(a, b, goos string) bool {
	if goos == windows {
		return strings.EqualFold(a, b)
	}
	return a == b
}
