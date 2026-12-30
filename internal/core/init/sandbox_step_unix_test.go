//go:build unix

package initcore

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/testkit"
)

// runner is a Linux machine made of stubs, which note what was asked of them.
type runner struct {
	// installed and loaded say whether bubblewrap is there, and whether it may
	// make namespaces, before the step.
	installed, allowed bool
	// restricts is Ubuntu 24.04, container a job in one, and noDetect a machine
	// without systemd-detect-virt.
	restricts, container, noDetect bool
	// noSudo asks for a password, noApt is another distribution, and noNetwork
	// a machine that finds no package.
	noSudo, noApt, noNetwork bool
	// noNet is a kernel that refuses bubblewrap a network of its own.
	noNet bool
	mac   bool
}

const (
	stubLog  = "#!/bin/sh\necho \"${0##*/} $*\" >>\"$STATE/log\"\n"
	stubSudo = stubLog + "[ \"$1\" = -n ] && shift\n[ ! -e \"$STATE/no-sudo\" ] || exit 1\nexec \"$@\"\n"
	stubApt  = stubLog + "[ ! -e \"$STATE/no-network\" ] || exit 100\n" +
		"case \"$1\" in install) cp \"$STATE/bwrap\" \"$BIN/bwrap\" ;; download) : >apparmor-profiles_4_all.deb ;; esac\n"
	stubDpkg = stubLog + "mkdir -p \"$3/usr/share/apparmor/extra-profiles\" && " +
		": >\"$3/usr/share/apparmor/extra-profiles/bwrap-userns-restrict\"\n"
	stubParser = stubLog + "[ -e \"$2\" ] && : >\"$STATE/allowed\"\n"
	stubBwrap  = stubLog + "[ ! -e \"$STATE/no-net\" ] || case \"$*\" in *--unshare-net*) exit 1 ;; esac\n[ -e \"$STATE/allowed\" ]\n"
	stubVirt   = stubLog + "[ -e \"$STATE/container\" ]\n"
)

// ready runs the step on the machine and returns how it ended, what it said and
// what it asked of the tools.
func (r *runner) ready(t *testing.T) (ok bool, said, asked string) {
	t.Helper()
	bin, state, tmp := t.TempDir(), t.TempDir(), t.TempDir()
	r.furnish(t, state)
	r.equip(t, bin)
	script := strings.NewReplacer(
		"/proc/sys/kernel/apparmor_restrict_unprivileged_userns", filepath.Join(state, "restriction"),
		"-d /run/systemd/system", "-e "+filepath.Join(state, "systemd"),
	).Replace(SandboxSetup(hostGitHub))
	cmd := exec.CommandContext(t.Context(), filepath.Join(bin, "bash"), "-eo", "pipefail", "-c", script)
	cmd.Env = []string{"PATH=" + bin, "BIN=" + bin, "STATE=" + state, "TMPDIR=" + tmp}
	out, err := cmd.CombinedOutput()
	log, _ := os.ReadFile(filepath.Join(state, "log")) //nolint:errcheck // no log is an empty one
	if left, _ := os.ReadDir(tmp); len(left) > 0 {     //nolint:errcheck // nothing to read is nothing left
		t.Errorf("the step leaves %v behind", left)
	}
	return err == nil, string(out), string(log)
}

// furnish writes what the stubs and the step read of the machine.
func (r *runner) furnish(t *testing.T, state string) {
	t.Helper()
	for name, there := range map[string]bool{
		"allowed": r.allowed, "container": r.container, "no-sudo": r.noSudo, "no-network": r.noNetwork, "no-net": r.noNet,
		"systemd": true,
	} {
		if there {
			testkit.WriteFile(t, filepath.Join(state, name), "")
		}
	}
	testkit.WriteFile(t, filepath.Join(state, "restriction"), map[bool]string{true: "1\n", false: "0\n"}[r.restricts])
	plant(t, filepath.Join(state, "bwrap"), stubBwrap)
}

// equip makes the only folder on the PATH of the step.
func (r *runner) equip(t *testing.T, bin string) {
	t.Helper()
	stubs := map[string]string{
		"sudo": stubSudo, "apt-get": stubApt, "dpkg-deb": stubDpkg, "apparmor_parser": stubParser,
		"systemd-detect-virt": stubVirt, "bwrap": stubBwrap, "sysctl": stubLog,
		"id": "#!/bin/sh\necho 1000\n", "uname": "#!/bin/sh\necho " + map[bool]string{true: "Darwin", false: "Linux"}[r.mac] + "\n",
	}
	missing := map[string]bool{"bwrap": !r.installed, "apt-get": r.noApt, "systemd-detect-virt": r.noDetect}
	maps.DeleteFunc(stubs, func(name, _ string) bool { return missing[name] })
	for name, body := range stubs {
		plant(t, filepath.Join(bin, name), body)
	}
	for _, tool := range []string{"bash", "cat", "cp", "mkdir", "mktemp", "rm", "sh"} {
		path, err := exec.LookPath(tool)
		if err == nil {
			err = os.Symlink(path, filepath.Join(bin, tool))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

func plant(t *testing.T, path, body string) {
	t.Helper()
	testkit.WriteFile(t, path, body)
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestSandboxStepPreparesARunner(t *testing.T) {
	t.Parallel()
	const install, load = "apt-get install -y -qq bubblewrap", "apparmor_parser -r"
	for name, tc := range map[string]struct {
		says      string
		asks, not []string
		host      runner
		fails     bool
	}{
		"it works already": {host: runner{installed: true, allowed: true}, not: []string{"sudo", "apt-get"}},
		"macOS":            {host: runner{mac: true}, not: []string{"bwrap", "sudo", "apt-get"}},
		"no bubblewrap":    {host: runner{allowed: true}, asks: []string{install}, not: []string{load}},
		"Ubuntu 24.04":     {host: runner{restricts: true}, asks: []string{install, load}, not: []string{"sysctl"}},
		"Ubuntu 24.04, bubblewrap installed": {
			host: runner{installed: true, restricts: true}, asks: []string{load}, not: []string{"install", "sysctl"},
		},
		"a container on Ubuntu 24.04": {
			host: runner{restricts: true, container: true}, asks: []string{install}, not: []string{load}, fails: true,
			says: "lacks a bubblewrap that may make namespaces.",
		},
		"nothing tells a container apart": {
			host: runner{installed: true, restricts: true, noDetect: true}, not: []string{load}, fails: true,
			says: "lacks a bubblewrap that may make namespaces.",
		},
		"no network of its own": {
			host: runner{installed: true, allowed: true, noNet: true}, not: []string{load}, fails: true,
			says: "lacks a bubblewrap that may make namespaces.",
		},
		"sudo asks for a password": {
			host: runner{noSudo: true}, fails: true, says: "lacks the bubblewrap package, and this job could not install it.",
		},
		"another distribution": {
			host: runner{noApt: true}, fails: true, not: []string{"sudo"},
			says: "lacks the bubblewrap package, which this step installs with apt-get alone.",
		},
		"the profile cannot be loaded": {
			host: runner{installed: true, restricts: true, noNetwork: true}, fails: true,
			says: "lacks Ubuntu's AppArmor profile for bubblewrap, and this job could not load it.",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ok, said, asked := tc.host.ready(t)
			if ok == tc.fails || !strings.Contains(said, tc.says) {
				t.Errorf("ready = %t, said %q; want failure = %t with %q", ok, said, tc.fails, tc.says)
			}
			requireCommands(t, asked, tc.asks, tc.not)
		})
	}
}

func requireCommands(t *testing.T, asked string, want, not []string) {
	t.Helper()
	for _, call := range want {
		if !strings.Contains(asked, call) {
			t.Errorf("the step never ran %q:\n%s", call, asked)
		}
	}
	for _, call := range not {
		if strings.Contains(asked, call) {
			t.Errorf("the step ran %q:\n%s", call, asked)
		}
	}
}

// Each host's message names a way on that exists there.
func TestSandboxStepSpeaksOfItsOwnHost(t *testing.T) {
	t.Parallel()
	for host, own := range map[string]string{hostGitHub: "GitHub-hosted", hostGitLab: "[runners.docker]", hostForgejo: ":host"} {
		step := SandboxSetup(host)
		if !strings.Contains(step, own) || host != hostGitHub && strings.Contains(step, "GitHub-hosted") {
			t.Errorf("%s: the step does not name %q, or names another host's runner:\n%s", host, own, step)
		}
	}
}
