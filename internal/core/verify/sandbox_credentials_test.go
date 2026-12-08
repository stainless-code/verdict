package verifycore

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/testenv"
)

// TestSandboxRefusesARootInsideACredentialPath keeps a reviewed root under a
// credential store from being either exposed or hidden: both platforms
// refuse before any profile or argv exists.
func TestSandboxRefusesARootInsideACredentialPath(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, ".config", "gh", "repo")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, goos := range []string{"linux", "darwin"} {
		mech, ref := sandboxMechanism(goos, root, homeInputs(home), false)
		if mech != nil || ref == nil || ref.Code != codeSandboxUnavailable {
			t.Fatalf("%s: mech=%v ref=%v, want sandbox-unavailable", goos, mech, ref)
		}
		want := "sandbox unavailable: the reviewed root " + root + " is inside the credential path " +
			filepath.Join(home, ".config", "gh") + "; refusing to expose or hide it"
		if ref.Message != want {
			t.Errorf("%s: message = %q, want %q", goos, ref.Message, want)
		}
	}
}

// TestSandboxArgvMasksAccountHomeAndRelocations proves the Linux table reaches
// past the child HOME: an existing store under the account home and one moved
// by a host-only relocation variable are both mounted away.
func TestSandboxArgvMasksAccountHomeAndRelocations(t *testing.T) {
	root := gitRoot(t)
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	child, account, moved := filepath.Join(base, "child"), filepath.Join(base, "account"), filepath.Join(base, "moved")
	for _, dir := range []string{child, account, moved, filepath.Join(account, ".ssh")} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(account, ".vault-token"), []byte("token"), 0o600); err != nil {
		t.Fatal(err)
	}
	argv, ref := bwrapArgv(root, sandboxInputs{
		childEnv:    []string{"HOME=" + child},
		hostEnv:     []string{"GH_CONFIG_DIR=" + moved},
		accountHome: account,
	})
	if ref != nil {
		t.Fatalf("bwrapArgv: %v", ref)
	}
	// base holds the moved store, so it is rebuilt with both homes in it, the
	// moved directory left out.
	want := slices.Concat(
		[]string{"bwrap", "--ro-bind", "/", "/"},
		besideReplaced(base, "--tmpfs", base, "--dir", account, "--dir", child),
		[]string{"--dev", "/dev", "--proc", "/proc", "--unshare-pid", "--cap-drop", "ALL", "--tmpfs", "/tmp", "--tmpfs", "/run"},
		wantVarRunMount(),
		[]string{
			"--bind", root, root,
			"--ro-bind", filepath.Join(root, ".git"), filepath.Join(root, ".git"),
			"--tmpfs", filepath.Join(account, ".ssh"),
			"--ro-bind", "/dev/null", filepath.Join(account, ".vault-token"),
			"--tmpfs", moved,
		},
		besideReplaced(base, "--remount-ro", base),
		[]string{"--unshare-net", "--new-session", "--die-with-parent", "--"},
	)
	if got := testenv.OwnView(argv, base); !slices.Equal(got, want) {
		t.Errorf("argv = %v, want %v", got, want)
	}
}

// TestRecordOutcomeNetworkOnlyIsNotSandboxed pins what `sandboxed` means in
// the stored record: the network-only mechanism is named, but a stale
// `sandboxed: true` from an earlier full run does not survive it, and a later
// full run overwrites the mechanism rather than keeping the older one.
func TestRecordOutcomeNetworkOnlyIsNotSandboxed(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, patchFile), []byte(`{"verifyCmd":"true","sandboxed":true,"sandboxMechanism":"bwrap"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	bundle, ref := openBundle(dir)
	if ref != nil {
		t.Fatalf("openBundle: %v", ref)
	}
	defer bundle.close()
	if ref := recordOutcome(bundle, "2026-01-01T00:00:00Z", 0, false, "", unshareNetMechanism()); ref != nil {
		t.Fatalf("recordOutcome: %v", ref)
	}
	const wantNetworkOnly = `{
  "verifyCmd": "true",
  "sandboxMechanism": "unshare-net",
  "verifyExit": 0,
  "verifiedAt": "2026-01-01T00:00:00Z",
  "timedOut": false,
  "verifiedTail": ""
}
`
	if got := readPatchRecord(t, dir); got != wantNetworkOnly {
		t.Errorf("network-only record =\n%s\nwant\n%s", got, wantNetworkOnly)
	}
	full := &sandbox{tool: sandboxExecTool, mechanism: sandboxMechanismSandboxExec}
	if ref := recordOutcome(bundle, "2026-01-01T00:00:01Z", 0, false, "", full); ref != nil {
		t.Fatalf("recordOutcome: %v", ref)
	}
	if got := readPatchRecord(t, dir); !strings.Contains(got, `"sandboxMechanism": "sandbox-exec"`) || !strings.Contains(got, `"sandboxed": true`) {
		t.Errorf("full record = %s, want sandboxed true and the sandbox-exec mechanism", got)
	}
}

func readPatchRecord(t *testing.T, dir string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, patchFile))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// TestReleaseSandboxWarnsOnCleanupFailure proves a stranded private tree is
// reported on the warnings channel instead of being dropped.
func TestReleaseSandboxWarnsOnCleanupFailure(t *testing.T) {
	st := &state{req: &Request{}}
	st.releaseSandbox(&sandbox{cleanup: func() error { return errors.New("remove /p: permission denied") }})
	want := []string{"sandbox cleanup: the private directory could not be fully removed " +
		"(remove /p: permission denied); remove it by hand"}
	if !slices.Equal(st.warnings, want) {
		t.Errorf("warnings = %q, want %q", st.warnings, want)
	}
	st.releaseSandbox(nil)
	if len(st.warnings) != 1 {
		t.Errorf("a nil sandbox warned: %q", st.warnings)
	}
}

// TestProbeSpawnErrorNamesTheMechanismTool keeps a runner that cannot spawn
// from naming the wrong tool: each mechanism names what it needs and the
// alternative boundary.
func TestProbeSpawnErrorNamesTheMechanismTool(t *testing.T) {
	spawn := errors.New("executable file not found in $PATH")
	for _, tc := range []struct{ tool, want string }{
		{bwrapTool, "sandbox unavailable: bwrap could not start (executable file not found in $PATH) — " +
			"--sandbox on Linux needs bubblewrap (bwrap) on PATH; install it, " +
			"or pass --sandbox-network-only to accept network isolation alone"},
		{unshareTool, "sandbox unavailable: unshare could not start (executable file not found in $PATH) — " +
			"--sandbox-network-only needs util-linux unshare on PATH; install it, " +
			"or use --sandbox with bubblewrap for the full shape"},
		{sandboxExecTool, "sandbox unavailable: sandbox-exec could not start (executable file not found in $PATH) — " +
			"--sandbox on macOS needs the built-in /usr/bin/sandbox-exec; " +
			"restore it, or run the bwrap recipe in a Linux VM or container"},
	} {
		sb := &sandbox{tool: tc.tool, prefix: []string{tc.tool}}
		ref := sb.probe(context.Background(), errCommander{err: spawn}, "", nil)
		if ref == nil || ref.Message != tc.want {
			t.Errorf("%s: ref = %v, want %q", tc.tool, ref, tc.want)
		}
	}
}

type errCommander struct{ err error }

func (c errCommander) Run(context.Context, *core.Command) (core.Result, error) {
	return core.Result{}, c.err
}

// TestSandboxRefusesARootHoldingACredential proves the writable root is never
// a directory a credential is in or can appear in: its bind would show what
// the host writes there during the command.
func TestSandboxRefusesARootHoldingACredential(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "home")
	for _, root := range []string{home, base} {
		mustSandboxFS(t, os.MkdirAll(filepath.Join(root, ".git"), 0o755))
		writeGitPointer(t, filepath.Join(root, ".git", "HEAD"), "ref: refs/heads/main\n")
		argv, ref := bwrapArgv(root, homeInputs(home))
		want := "the reviewed root " + root + " holds the credential path " + home
		if ref == nil || ref.Code != codeSandboxUnavailable || !strings.Contains(ref.Message, want) {
			t.Errorf("root %s: argv = %v, ref = %v; want %q", root, argv, ref, want)
		}
	}
}

// TestSandboxArgvCoversAStoreInsideAStoreOnce: the inner one is listed first,
// and a remount of it after the outer cover would find no mount.
func TestSandboxArgvCoversAStoreInsideAStoreOnce(t *testing.T) {
	root := gitRoot(t)
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, outer := filepath.Join(base, "home"), filepath.Join(base, "secrets")
	inner := filepath.Join(outer, "child")
	writeSandboxDirs(t, home, inner)
	argv, ref := bwrapArgv(root, sandboxInputs{
		childEnv: []string{"HOME=" + home},
		hostEnv:  []string{"GH_CONFIG_DIR=" + inner, "DOCKER_CONFIG=" + outer},
	})
	if ref != nil {
		t.Fatalf("bwrapArgv: %v", ref)
	}
	if got, want := coversWithin(argv, outer), []string{"--tmpfs", outer, "--remount-ro", outer}; !slices.Equal(got, want) {
		t.Errorf("covers = %q, want %q", got, want)
	}
}

// coversWithin is the directory covers and remounts argv makes at or below dir.
func coversWithin(argv []string, dir string) []string {
	var got []string
	for i, arg := range argv[:len(argv)-1] {
		if (arg == "--tmpfs" || arg == "--remount-ro") && hostsandbox.Within(argv[i+1], dir) {
			got = append(got, arg, argv[i+1])
		}
	}
	return got
}

func writeSandboxDirs(t *testing.T, dirs ...string) {
	t.Helper()
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
}
