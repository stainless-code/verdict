package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/cli"
	"github.com/stainless-code/verdict/internal/lsp"
	"github.com/stainless-code/verdict/internal/testenv"
)

// TestLSPDispatchShape pins the registries the transport needs: lsp is a
// bare verb whose flags pass through, owns its help, and has no table handler
// (a handler would die on not-a-repo before --root was read).
func TestLSPDispatchShape(t *testing.T) {
	t.Parallel()
	if spec := verbIndex["lsp"]; spec == nil || spec.Run != nil {
		t.Fatal("lsp has a table handler; the transport must dispatch before resolveRepoRoot")
	}
	if !bareVerbs["lsp"] || !ownHelpVerbs["lsp"] {
		t.Fatalf("lsp bareVerbs=%v ownHelpVerbs=%v, want both", bareVerbs["lsp"], ownHelpVerbs["lsp"])
	}
	synopsis, _, _ := strings.Cut(usageText(), "\n")
	if !strings.Contains(synopsis, "|lsp") {
		t.Fatalf("synopsis misses lsp: %s", synopsis)
	}
}

// TestLSPHelpIsExitOK proves `verdict lsp --help` prints the transport
// contract on stdout with exit 0, before any root probe.
func TestLSPHelpIsExitOK(t *testing.T) {
	code, out, derr := runCapture(t, []string{"lsp", "--help"})
	if code != cli.ExitOK || derr != "" {
		t.Fatalf("lsp --help = exit %d stderr %q", code, derr)
	}
	for _, want := range []string{
		"usage: verdict lsp", "publishDiagnostics", "verdict.refresh", "never on didChange",
		"textDocument/hover", "textDocument/codeAction", "verdict.accept", "verdict.dismiss", "verdict.verify",
		"--root <dir>", "--bundle <name>", "--max-roots <n>", "--interval <duration>", "--no-watch",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("lsp --help misses %q:\n%s", want, out)
		}
	}
}

// TestLSPArgvRefusals pins every argv-shape refusal as exit 2 with its
// message: no flag is silently ignored and no bound is soft.
func TestLSPArgvRefusals(t *testing.T) {
	dir := t.TempDir()
	tooMany := []string{"lsp"}
	for range 3 {
		tooMany = append(tooMany, "--root", dir)
	}
	tooMany = append(tooMany, "--max-roots", "2")
	for _, tc := range []struct {
		want string
		args []string
	}{
		{"unknown flag '--bogus' for lsp", []string{"lsp", "--bogus"}},
		{"unknown flag '--allow-run' for lsp", []string{"lsp", "--allow-run"}},
		{"unknown flag '--interactive' for lsp", []string{"lsp", "--interactive"}},
		{"unknown flag '--operator' for lsp", []string{"lsp", "--operator"}},
		{"--check severe wants", []string{"lsp", "--check", "severe"}},
		{"--max-roots 17 is not a count from 1 to 16", []string{"lsp", "--max-roots", "17"}},
		{"--max-bundles 0 is not a positive count", []string{"lsp", "--max-bundles", "0"}},
		{"--interval wants a duration of at least 100ms", []string{"lsp", "--interval", "10ms"}},
		{"--sweep must be at least --interval", []string{"lsp", "--interval", "2s", "--sweep", "1s"}},
		{"--bundle wants a non-empty bundle name", []string{"lsp", "--bundle", ""}},
		{"3 --root values exceed --max-roots 2", tooMany},
	} {
		code, _, derr := runCapture(t, tc.args)
		if code != cli.ExitUsage || !strings.Contains(derr, tc.want) {
			t.Errorf("%v = exit %d stderr %q, want exit %d and %q", tc.args, code, derr, cli.ExitUsage, tc.want)
		}
	}
}

// TestLSPAcceptsReadOnly proves --read-only, the one write-posture flag every
// long-running surface takes, turns the lsp session read-only, while the
// retired spellings stay unknown there.
func TestLSPAcceptsReadOnly(t *testing.T) {
	out, errOut := mcpTempFiles(t)
	r := newRunner("lsp", "", "", out, errOut, os.Getenv)
	opts, code, done := parseLSPFlags(r, []string{"--read-only", "--no-watch"})
	if done || code != 0 {
		t.Fatalf("parseLSPFlags(--read-only) = done %v code %d, stderr %q", done, code, readOutput(t, errOut))
	}
	if !opts.noWatch {
		t.Error("--read-only swallowed the flag after it")
	}
	if !opts.readOnly {
		t.Error("--read-only left the session writable")
	}
	if writable, _, done := parseLSPFlags(r, nil); done || writable.readOnly {
		t.Errorf("no flag = readOnly %v, want a writable session", writable.readOnly)
	}
	if got := readOutput(t, errOut); got != "" {
		t.Errorf("--read-only wrote to stderr: %q", got)
	}
}

// TestLSPStartRefusals pins the typed start refusals: a --root that is not a
// directory, and a --bundle no served root carries.
func TestLSPStartRefusals(t *testing.T) {
	file := writeTempFile(t)
	code, out, derr := runCapture(t, []string{"lsp", "--root", file, "--json"})
	if code != cli.ExitRefused || !strings.Contains(out, `"code": "bad-root"`) {
		t.Fatalf("lsp --root <file> = exit %d\nstdout: %s\nstderr: %s", code, out, derr)
	}
	bare := t.TempDir()
	code, out, derr = runCapture(t, []string{"lsp", "--root", bare, "--json"})
	if code != cli.ExitRefused || !strings.Contains(out, `"code": "not-a-repo"`) ||
		!strings.Contains(out, "is not inside a git checkout") {
		t.Fatalf("lsp --root <non-checkout> = exit %d\nstdout: %s\nstderr: %s", code, out, derr)
	}
	// A real checkout: the query layer's trust gate asks git about its index,
	// which a bare .git directory cannot answer.
	repo := t.TempDir()
	cmd := exec.CommandContext(t.Context(), "git", "init", "-q")
	cmd.Dir, cmd.Env, cmd.WaitDelay = repo, testenv.Base(nil), time.Minute
	if gitOut, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, gitOut)
	}
	code, out, derr = runCapture(t, []string{"lsp", "--root", repo, "--bundle", "local-nope", "--json"})
	if code != cli.ExitRefused || !strings.Contains(out, `"code": "missing-bundle"`) ||
		!strings.Contains(out, "names no bundle under any served root — run verdict fetch-local") {
		t.Fatalf("lsp --bundle local-nope = exit %d\nstdout: %s\nstderr: %s", code, out, derr)
	}
}

// TestLSPSymlinkedRootIsRefused pins that --root resolves symlinks before the
// checkout guard: a link inside a checkout pointing outside every checkout
// refuses not-a-repo instead of serving the outside tree.
func TestLSPSymlinkedRootIsRefused(t *testing.T) {
	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(repo, "escape")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Skipf("symlinks are unavailable: %v", err)
	}
	code, out, derr := runCapture(t, []string{"lsp", "--root", link, "--json"})
	if code != cli.ExitRefused || !strings.Contains(out, `"code": "not-a-repo"`) || !strings.Contains(out, "it resolves to") {
		t.Fatalf("lsp --root <link out> = exit %d\nstdout: %s\nstderr: %s", code, out, derr)
	}
}

// TestLSPExitCodeContract pins the session-to-exit mapping: only a real
// cancel is 3.
func TestLSPExitCodeContract(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		err      error
		canceled bool
		want     int
	}{
		{nil, false, cli.ExitOK},
		{lsp.ErrExitWithoutShutdown, false, cli.ExitRefused},
		{errors.New("read stdin: broken"), false, cli.ExitRefused},
		{nil, true, cli.ExitBroke},
	} {
		if got := lspExitCode(tc.canceled, tc.err); got != tc.want {
			t.Errorf("lspExitCode(%v, %v) = %d, want %d", tc.canceled, tc.err, got, tc.want)
		}
	}
}

// TestManualEditorSnippetsStartAWritableSession parses the argv the manual's
// Neovim and Zed snippets launch: both still say `verdict lsp` and no flag,
// which starts a session that offers the write actions.
func TestManualEditorSnippetsStartAWritableSession(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "manual.md"))
	if err != nil {
		t.Fatal(err)
	}
	manual := strings.ReplaceAll(string(raw), "\r\n", "\n")
	for name, snippet := range map[string]string{
		"neovim": `vim.lsp.start({ name = "verdict", cmd = { "verdict", "lsp" }, root_dir = root })`,
		"zed":    `"binary": { "path": "verdict", "arguments": ["lsp"] }`,
	} {
		if !strings.Contains(manual, snippet) {
			t.Errorf("the manual's %s snippet changed; want %s", name, snippet)
		}
	}
	out, errOut := mcpTempFiles(t)
	opts, code, done := parseLSPFlags(newRunner("lsp", "", "", out, errOut, os.Getenv), nil)
	if done || code != 0 || opts.readOnly || len(opts.roots) != 0 {
		t.Fatalf("`verdict lsp` = done %v code %d readOnly %v roots %v", done, code, opts.readOnly, opts.roots)
	}
}
