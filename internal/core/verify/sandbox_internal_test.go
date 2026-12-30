package verifycore

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/hostsandbox"
	"github.com/stainless-code/verdict/internal/testenv"
)

func wantVarRunMount() []string {
	if info, err := os.Lstat("/var/run"); err == nil && info.IsDir() {
		return []string{"--tmpfs", "/var/run"}
	}
	return nil
}

func besideReplaced(dir string, args ...string) []string {
	if testenv.InReplacedRoot(dir) {
		return nil
	}
	return args
}

func wantBwrapArgv(t *testing.T, home string, binds ...string) []string {
	t.Helper()
	home, err := hostsandbox.ResolvePath(home)
	if err != nil {
		t.Fatal(err)
	}
	return slices.Concat(
		[]string{"bwrap", "--ro-bind", "/", "/"},
		besideReplaced(home, "--tmpfs", home),
		[]string{"--dev", "/dev", "--proc", "/proc", "--unshare-pid", "--cap-drop", "ALL", "--tmpfs", "/tmp", "--tmpfs", "/run"},
		wantVarRunMount(),
		binds,
		besideReplaced(home, "--remount-ro", home),
		[]string{"--unshare-net", "--new-session", "--die-with-parent", "--"},
	)
}

func TestSandboxArgvRefusesTheFilesystemRoot(t *testing.T) {
	_, ref := bwrapArgv(string(filepath.Separator), sandboxInputs{childEnv: []string{"HOME=" + t.TempDir()}})
	if ref == nil || ref.Code != codeSandboxUnavailable {
		t.Fatalf("ref = %v, want sandbox-unavailable", ref)
	}
	if !strings.Contains(ref.Message, "filesystem root") {
		t.Errorf("message = %q, want the root cause", ref.Message)
	}
}

func TestSandboxArgvMasksCredentialFiles(t *testing.T) {
	root := gitRoot(t)
	home := t.TempDir()
	home, err := filepath.EvalSymlinks(home)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".netrc"), []byte("machine example"), 0o600); err != nil {
		t.Fatal(err)
	}
	argv, ref := bwrapArgv(root, sandboxInputs{childEnv: []string{"HOME=" + home}})
	if ref != nil {
		t.Fatalf("bwrapArgv: %v", ref)
	}
	want := wantBwrapArgv(t, home,
		"--bind", root, root,
		"--ro-bind", filepath.Join(root, ".git"), filepath.Join(root, ".git"),
		"--ro-bind", "/dev/null", filepath.Join(home, ".netrc"),
	)
	if got := testenv.OwnView(argv, home); !slices.Equal(got, want) {
		t.Errorf("argv = %v, want %v", got, want)
	}
}

func TestSandboxMechanismRefusesHostsWithoutOne(t *testing.T) {
	for _, goos := range []string{"windows", "freebsd"} {
		mech, ref := sandboxMechanism(goos, t.TempDir(), homeInputs(t.TempDir()), false)
		if mech != nil || ref == nil || ref.Code != codeSandboxUnavailable {
			t.Fatalf("%s: mech=%v ref=%v, want sandbox-unavailable", goos, mech, ref)
		}
		if !strings.Contains(ref.Message, goos) {
			t.Errorf("%s: message = %q, want the OS named", goos, ref.Message)
		}
	}
}

func TestSandboxMechanismRoutesLinuxToBwrap(t *testing.T) {
	root := gitRoot(t)
	mech, ref := sandboxMechanism("linux", root, homeInputs(t.TempDir()), false)
	if ref != nil {
		t.Fatalf("sandboxMechanism: %v", ref)
	}
	if mech.tool != "bwrap" || mech.mechanism != sandboxMechanismBwrap || !slices.Contains(mech.prefix, "--unshare-net") {
		t.Errorf("mechanism = %+v, want bwrap with --unshare-net", mech)
	}
}

func TestSandboxMechanismUnshareNetIsAnExplicitOptIn(t *testing.T) {
	mech, ref := sandboxMechanism("linux", t.TempDir(), homeInputs(t.TempDir()), true)
	if ref != nil {
		t.Fatalf("sandboxMechanism: %v", ref)
	}
	want := []string{"unshare", "--user", "--map-root-user", "--net", "--"}
	if mech.tool != unshareTool || mech.mechanism != sandboxMechanismUnshareNet {
		t.Errorf("mechanism = %+v, want the unshare-net mechanism", mech)
	}
	if !slices.Equal(mech.prefix, want) {
		t.Errorf("prefix = %v, want %v", mech.prefix, want)
	}
	if !mech.networkOnly {
		t.Error("networkOnly = false, want true")
	}
	if slices.Contains(mech.prefix, bwrapTool) || slices.Contains(mech.prefix, "--tmpfs") {
		t.Errorf("prefix = %v, want no mount mechanism", mech.prefix)
	}
}

func TestSandboxNetworkOnlyRefusesOtherHosts(t *testing.T) {
	for _, goos := range []string{"darwin", "windows", "freebsd"} {
		checkNetworkOnlyRefusal(t, goos)
	}
}

func checkNetworkOnlyRefusal(t *testing.T, goos string) {
	t.Helper()
	mech, ref := sandboxMechanism(goos, t.TempDir(), homeInputs(t.TempDir()), true)
	if mech != nil || ref == nil || ref.Code != codeSandboxUnavailable {
		t.Fatalf("%s: mech=%v ref=%v, want sandbox-unavailable", goos, mech, ref)
	}
	for _, want := range []string{goos, "Linux", "unshare"} {
		if !strings.Contains(ref.Message, want) {
			t.Errorf("%s: message = %q, want %q named", goos, ref.Message, want)
		}
	}
}

// homeInputs names home as the child's and as the host's: without a host
// environment the sandbox reads the settings of whoever runs the test.
func homeInputs(home string) sandboxInputs {
	env := []string{"HOME=" + home}
	return sandboxInputs{childEnv: env, hostEnv: env}
}

func TestSeatbeltLiteralEscapesQuotesAndBackslashes(t *testing.T) {
	got, ref := seatbeltLiteral(`/tmp/a"b(c)\d`)
	if ref != nil {
		t.Fatalf("seatbeltLiteral: %v", ref)
	}
	const want = `"/tmp/a\"b(c)\\d"`
	if got != want {
		t.Errorf("literal = %s, want %s", got, want)
	}
	if _, ref := seatbeltLiteral("/tmp/a\nb"); ref == nil || ref.Code != codeSandboxUnavailable {
		t.Fatalf("newline ref = %v, want sandbox-unavailable", ref)
	}
	if _, ref := seatbeltLiteral("/tmp/a\tb"); ref == nil || ref.Code != codeSandboxUnavailable {
		t.Fatalf("tab ref = %v, want sandbox-unavailable", ref)
	}
}

func TestSandboxExecRefusesUnrepresentablePaths(t *testing.T) {
	home := t.TempDir()
	if _, ref := sandboxExecMechanism(t.TempDir(), homeInputs(home+"\n"), ""); ref == nil ||
		ref.Code != codeSandboxUnavailable || !strings.Contains(ref.Message, "control character") {
		t.Fatalf("newline HOME ref = %v, want a control-character refusal", ref)
	}
	if _, ref := sandboxExecMechanism(string(filepath.Separator), homeInputs(home), ""); ref == nil ||
		ref.Code != codeSandboxUnavailable || !strings.Contains(ref.Message, "filesystem root") {
		t.Fatalf("filesystem root ref = %v, want a filesystem-root refusal", ref)
	}
	if _, ref := sandboxExecMechanism(t.TempDir(), sandboxInputs{childEnv: []string{"PATH=/bin"}}, t.TempDir()); ref == nil ||
		ref.Code != codeSandboxUnavailable || !strings.Contains(ref.Message, "HOME") {
		t.Fatalf("missing HOME ref = %v, want the HOME cause", ref)
	}
}

func TestSandboxVarRunMountSkipsSymlinks(t *testing.T) {
	cases := []struct {
		name string
		want []string
		mode os.FileMode
		ok   bool
	}{
		{"directory", []string{"--tmpfs", "/var/run"}, os.ModeDir | 0o755, true},
		{"symlink", nil, os.ModeSymlink | 0o777, true},
		{"missing", nil, 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := sandboxVarRunMount(func(string) (os.FileMode, bool) { return tc.mode, tc.ok })
			if !slices.Equal(got, tc.want) {
				t.Errorf("mount = %v, want %v", got, tc.want)
			}
		})
	}
}

type probeCommander struct {
	res   core.Result
	calls int
}

func (c *probeCommander) Run(_ context.Context, _ *core.Command) (core.Result, error) {
	c.calls++
	return c.res, nil
}

func TestProbeNamesTheLinuxNamespaceRemedy(t *testing.T) {
	sb := &sandbox{tool: bwrapTool, prefix: []string{bwrapTool}}
	cmdr := &probeCommander{res: core.Result{
		ExitCode: 1,
		Stdout:   "bwrap: No permissions to creating new namespace, likely because the kernel does not allow non-privileged user namespaces.",
	}}
	ref := sb.probe(context.Background(), cmdr, "", nil)
	if ref == nil || ref.Code != codeSandboxUnavailable {
		t.Fatalf("ref = %v, want sandbox-unavailable", ref)
	}
	want := "sandbox unavailable: bwrap could not create the sandbox (exit 1: bwrap: No permissions to creating new namespace, " +
		"likely because the kernel does not allow non-privileged user namespaces.) — unprivileged user namespaces may be restricted"
	if ref.Message != want {
		t.Errorf("message = %q, want %q", ref.Message, want)
	}
	if cmdr.calls != 1 {
		t.Errorf("spawns = %d, want the lone probe", cmdr.calls)
	}
}

func TestProbeNamesTheUnshareRemedy(t *testing.T) {
	sb := &sandbox{tool: unshareTool, prefix: []string{unshareTool}}
	cmdr := &probeCommander{res: core.Result{ExitCode: 1, Stderr: "unshare: unshare failed: Operation not permitted"}}
	ref := sb.probe(context.Background(), cmdr, "", nil)
	if ref == nil || ref.Code != codeSandboxUnavailable {
		t.Fatalf("ref = %v, want sandbox-unavailable", ref)
	}
	if !strings.Contains(ref.Message, "unprivileged user namespaces may be restricted") ||
		!strings.Contains(ref.Message, "use --sandbox with bubblewrap for mount isolation") {
		t.Errorf("message = %q, want the namespace cause and the full-shape remedy", ref.Message)
	}
}

func TestProbeKeepsTheNamespaceRemedyOffMacOS(t *testing.T) {
	sb := &sandbox{tool: sandboxExecTool, prefix: []string{sandboxExecPath}}
	cmdr := &probeCommander{res: core.Result{ExitCode: 1, Stderr: "sandbox-exec: invalid profile"}}
	ref := sb.probe(context.Background(), cmdr, "", nil)
	if ref == nil || ref.Code != codeSandboxUnavailable {
		t.Fatalf("ref = %v, want sandbox-unavailable", ref)
	}
	if strings.Contains(ref.Message, "unprivileged user namespaces") {
		t.Errorf("message = %q, want no Linux namespace remedy on macOS", ref.Message)
	}
	if !strings.Contains(ref.Message, "invalid profile") {
		t.Errorf("message = %q, want sandbox-exec's own diagnostic", ref.Message)
	}
}

func TestSandboxChildEnvOverridesPrivateTemp(t *testing.T) {
	sb := &sandbox{env: []string{"TMPDIR=/private/run/tmp", "TMP=/private/run/tmp", "TEMP=/private/run/tmp"}}
	got := sb.childEnv([]string{"PATH=/bin", "TMPDIR=/host/tmp", "TMP=/host/tmp", "TEMP=/host/tmp", "HOME=/home/eval"})
	want := []string{"PATH=/bin", "HOME=/home/eval", "TMPDIR=/private/run/tmp", "TMP=/private/run/tmp", "TEMP=/private/run/tmp"}
	if !slices.Equal(got, want) {
		t.Errorf("childEnv = %v, want %v", got, want)
	}
}
