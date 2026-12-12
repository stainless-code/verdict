package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/core"
	coreexec "github.com/stainless-code/verdict/internal/core/exec"
	"github.com/stainless-code/verdict/internal/gitcmd"
	"github.com/stainless-code/verdict/internal/jq"
)

type grader interface {
	version(ctx context.Context) (string, error)
	promptPrefix(ctx context.Context) (prefix, nonce string, err error)
	record(ctx context.Context, slug string) ([]string, error)
	dryRun(ctx context.Context, slug string) (DryRunResult, error)
	calibrate(ctx context.Context, slug string) (json.RawMessage, error)
	trend(ctx context.Context) (json.RawMessage, error)
}

type envelope struct {
	Error    *envelopeError  `json:"error"`
	Data     json.RawMessage `json:"data"`
	Warnings []string        `json:"warnings"`
}

type envelopeError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type tool struct {
	bin  string
	repo string
	root string
	work string
}

func (t tool) promptPrefix(ctx context.Context) (string, string, error) {
	dir := filepath.Join(t.work, prefixDir)
	if err := seedPrefixRepo(ctx, t.root, dir); err != nil {
		return "", "", err
	}
	dump, err := inDir(dir, func() (string, error) { return t.renderDump(ctx) })
	if err != nil {
		return "", "", err
	}
	prefix, nonce, err := splitTrustedPrefix(dump)
	if err != nil {
		return "", "", err
	}
	workflow, err := os.ReadFile(filepath.Join(t.root, prefixPrompts, "prompts", "review.md"))
	if err != nil {
		return "", "", jq.NewErrf("bench review workflow: %s", err)
	}
	boundary := strings.Index(prefix, trustBoundary)
	if boundary < 0 {
		return "", "", jq.NewErr("prompt dump: trust boundary missing from the trusted half")
	}
	return prefix[:boundary] + string(workflow) + prefix[boundary:], nonce, nil
}

func (t tool) renderDump(ctx context.Context) (string, error) {
	env, err := t.json(ctx, "fetch-local", t.repo, prefixName, "--show-prompts")
	if err != nil {
		return "", err
	}
	var data struct {
		Dump string `json:"prompt_dump"`
	}
	if err := json.Unmarshal(env.Data, &data); err != nil {
		return "", jq.NewErrf("fetch-local: prompt_dump: %s", err)
	}
	if data.Dump == "" {
		return "", jq.NewErr("fetch-local: prompt_dump is empty")
	}
	return data.Dump, nil
}

func seedPrefixRepo(ctx context.Context, root, dir string) error {
	if err := copyPrompts(root, dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return jq.NewErrf("prompt prefix: %s", err)
	}
	if err := atomic.WriteFile(filepath.Join(dir, prefixScaffold), []byte("base\n")); err != nil {
		return jq.NewErrf("prompt prefix: %s", err)
	}
	git := gitIn(dir)
	for _, argv := range [][]string{
		{"init", "-q"},
		{"add", "-A"},
		{"commit", "-qm", "prefix"},
	} {
		if err := git(ctx, argv...); err != nil {
			return err
		}
	}
	if err := atomic.WriteFile(filepath.Join(dir, prefixScaffold), []byte("base\nchange\n")); err != nil {
		return jq.NewErrf("prompt prefix: %s", err)
	}
	return nil
}

const (
	gitEmailName   = "bench@example.com"
	gitDisplayName = "verdict bench"
)

func gitIn(dir string) func(context.Context, ...string) error {
	return func(ctx context.Context, argv ...string) error {
		full := append([]string{
			"-c", "user.email=" + gitEmailName,
			"-c", "user.name=" + gitDisplayName,
			"-c", "commit.gpgsign=false",
		}, argv...)
		res, err := coreexec.Runner{}.Run(ctx, &core.Command{Argv: gitcmd.Argv(dir, full...), Env: gitcmd.Env(toolEnv())})
		if err != nil {
			return jq.NewErrf("git %s: %s", argv[0], err)
		}
		if res.ExitCode != 0 {
			return jq.NewErrf("git %s: exit %d (stderr: %s)", argv[0], res.ExitCode, excerpt(res.Stderr))
		}
		return nil
	}
}

func inDir[T any](dir string, fn func() (T, error)) (T, error) {
	var zero T
	wd, err := os.Getwd()
	if err != nil {
		return zero, jq.NewErrf("chdir: %s", err)
	}
	if err := os.Chdir(dir); err != nil {
		return zero, jq.NewErrf("chdir %s: %s", dir, err)
	}
	out, fnErr := fn()
	if err := os.Chdir(wd); err != nil {
		return zero, jq.NewErrf("chdir back: %s", err)
	}
	return out, fnErr
}

func (t tool) record(ctx context.Context, slug string) ([]string, error) {
	env, err := t.json(ctx, "record", t.repo, slug)
	return env.Warnings, err
}

func (t tool) calibrate(ctx context.Context, slug string) (json.RawMessage, error) {
	env, err := t.json(ctx, "calibrate", t.repo, slug)
	if err != nil {
		return nil, err
	}
	if len(env.Data) == 0 {
		return nil, jq.NewErr("calibrate: envelope carries no data")
	}
	return env.Data, nil
}

func (t tool) trend(ctx context.Context) (json.RawMessage, error) {
	env, err := t.json(ctx, "trend", t.repo)
	if err != nil {
		return nil, err
	}
	var data struct {
		Corpus json.RawMessage `json:"corpus"`
	}
	if err := json.Unmarshal(env.Data, &data); err != nil {
		return nil, jq.NewErrf("trend: data: %s", err)
	}
	return data.Corpus, nil
}

func (t tool) json(ctx context.Context, argv ...string) (envelope, error) {
	full := append([]string{t.bin}, argv...)
	full = append(full, jsonFlag)
	res, err := coreexec.Runner{}.Run(ctx, &core.Command{Argv: full, Env: toolEnv()})
	if err != nil {
		return envelope{}, jq.NewErrf("%s: %s", argv[0], err)
	}
	var env envelope
	if len(res.Stdout) > 0 {
		if err := json.Unmarshal([]byte(res.Stdout), &env); err != nil {
			return envelope{}, jq.NewErrf("%s: unreadable envelope: %s (stderr: %s)", argv[0], err, excerpt(res.Stderr))
		}
	}
	if env.Error != nil {
		return env, jq.NewErrf("%s: %s: %s", argv[0], env.Error.Code, env.Error.Message)
	}
	if res.ExitCode != 0 {
		return env, jq.NewErrf("%s: exit %d (stderr: %s)", argv[0], res.ExitCode, excerpt(res.Stderr))
	}
	return env, nil
}

func toolEnv() []string {
	return withoutPrefixes([]string{
		"REVIEW_", "GH_", "GITHUB_", "VERDICT_BENCH_", "BENCH_", "GIT_",
	})
}

func withoutPrefixes(drop []string) []string {
	env := os.Environ()
	kept := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, ok := strings.Cut(kv, "=")
		if ok && hasAnyPrefix(name, drop) {
			continue
		}
		kept = append(kept, kv)
	}
	return kept
}

func hasAnyPrefix(name string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

func excerpt(s string) string {
	s = strings.TrimSpace(strings.Join(strings.Fields(s), " "))
	const limit = 240
	if len(s) > limit {
		return s[:limit] + "…"
	}
	if s == "" {
		return "none"
	}
	return s
}

func (t tool) version(ctx context.Context) (string, error) {
	res, err := coreexec.Runner{}.Run(ctx, &core.Command{Argv: []string{t.bin, "--version"}, Env: toolEnv()})
	if err != nil {
		return "", jq.NewErrf("tool version: %s", err)
	}
	if res.ExitCode != 0 || strings.TrimSpace(res.Stdout) == "" {
		return "", jq.NewErr("tool version was not recorded")
	}
	return strings.TrimSpace(res.Stdout), nil
}

const jsonFlag = "--json"
