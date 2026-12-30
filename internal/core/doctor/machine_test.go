package doctorcore

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/testkit"
)

func host(goos string, onPath []string, knobs map[string]string, works bool, output string) *machine {
	return &machine{
		exists: func(path string) bool { _, there := knobs[path]; return there },
		goos:   goos,
		look: func(name string) (string, error) {
			if slices.Contains(onPath, name) {
				return name, nil
			}
			return "", errors.New("not found")
		},
		read:  func(path string) string { return knobs[path] },
		probe: func([]string) (string, bool) { return output, works },
	}
}

func TestSandboxRowNamesTheCommandThatHelps(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		host *machine
		want string
		ok   bool
	}{
		{
			name: "linux works", host: host("linux", []string{"bwrap"}, nil, true, ""),
			ok: true, want: "bubblewrap works",
		},
		{
			name: "debian without bubblewrap", host: host("linux", []string{"apt-get"}, nil, false, ""),
			want: "missing — run needs bubblewrap: sudo apt-get install -y bubblewrap",
		},
		{
			name: "arch without bubblewrap", host: host("linux", []string{"pacman"}, nil, false, ""),
			want: "missing — run needs bubblewrap: sudo pacman -S --needed bubblewrap",
		},
		{
			name: "ubuntu 24.04 keeps user namespaces",
			host: host("linux", []string{"bwrap"},
				map[string]string{"/proc/sys/kernel/apparmor_restrict_unprivileged_userns": "1"}, false, "bwrap: denied"),
			want: "blocked — this kernel lets bubblewrap make no user namespace. Add Ubuntu's AppArmor profile " +
				"for bubblewrap, which opens them for bubblewrap alone: " + loadProfile,
		},
		{
			name: "a container on ubuntu 24.04",
			host: host("linux", []string{"bwrap"},
				map[string]string{"/proc/sys/kernel/apparmor_restrict_unprivileged_userns": "1", "/.dockerenv": ""}, false, "bwrap: denied"),
			want: "blocked — this is a container, and it lets bubblewrap make no namespaces (bwrap: denied). No command in " +
				"it helps: run verdict outside it, or see " + runnerDocs,
		},
		{
			name: "user namespaces are allowed and bubblewrap still fails",
			host: host("linux", []string{"bwrap"},
				map[string]string{"/proc/sys/user/max_user_namespaces": "1000"}, false, "bwrap: denied\nmore"),
			want: "blocked — bubblewrap cannot make its namespaces (bwrap: denied). See " + runnerDocs,
		},
		{
			name: "macos works", host: host("darwin", []string{"/usr/bin/sandbox-exec"}, nil, true, ""),
			ok: true, want: "sandbox-exec works",
		},
		{
			name: "macos inside a sandbox",
			host: host("darwin", []string{"/usr/bin/sandbox-exec"}, nil, false, "sandbox_apply: Operation not permitted"),
			want: "blocked — sandbox-exec cannot start (sandbox_apply: Operation not permitted). macOS nests no " +
				"sandbox: run verdict from a plain terminal",
		},
		{
			name: "macos without sandbox-exec", host: host("darwin", nil, nil, false, ""),
			want: "missing — macOS ships /usr/bin/sandbox-exec. Reinstall macOS over itself: softwareupdate --fetch-full-installer",
		},
		{
			name: "windows", host: host("windows", nil, nil, false, ""),
			want: "missing — windows has no OS sandbox for a review, so run refuses. Review from Linux on this " +
				"machine: wsl --install, then install verdict and the agent in it",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got, ok := tc.host.sandbox(); got != tc.want || ok != tc.ok {
				t.Errorf("sandbox row = %v %q\nwant %v %q", ok, got, tc.ok, tc.want)
			}
		})
	}
}

func TestAgentRowNamesTheCommandThatHelps(t *testing.T) {
	t.Parallel()
	const unix = "missing — run needs an agent CLI on PATH. Install one, such as claude: curl -fsSL https://claude.ai/install.sh | bash"
	for _, tc := range []struct {
		name string
		host *machine
		want string
		ok   bool
	}{
		{name: "none on linux", host: host("linux", nil, nil, false, ""), want: unix},
		{name: "none on macos", host: host("darwin", nil, nil, false, ""), want: unix},
		{
			name: "none on windows", host: host("windows", nil, nil, false, ""),
			want: "missing — run needs an agent CLI on PATH. Install one, such as claude: irm https://claude.ai/install.ps1 | iex",
		},
		{
			name: "two", host: host("linux", []string{"claude", "codex"}, nil, false, ""),
			ok: true, want: "claude, codex on PATH",
		},
		{
			name: "one the linux sandbox has no proxy for", host: host("linux", []string{"cursor-agent"}, nil, false, ""),
			want: "cursor on PATH, but not verified to reach its model from the Linux review sandbox — install claude: " +
				"curl -fsSL https://claude.ai/install.sh | bash",
		},
		{
			name: "the same one on macos", host: host("darwin", []string{"cursor-agent"}, nil, false, ""),
			ok: true, want: "cursor on PATH",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got, ok := tc.host.agent(); got != tc.want || ok != tc.ok {
				t.Errorf("agent row = %v %q\nwant %v %q", ok, got, tc.ok, tc.want)
			}
		})
	}
}

func TestStaleWorkflowNamesAnOlderGeneratedFile(t *testing.T) {
	t.Parallel()
	const header = "# Generated by `verdict init --ci forgejo`. Review before committing.\n"
	for _, tc := range []struct{ name, body, want string }{
		{
			"written before the sandbox step", header,
			".forgejo/workflows/verdict-review.yml does not prepare the review sandbox on a Linux runner. Print a new one with " +
				"the flags this file was made with, and copy its sandbox step into yours: verdict init --ci forgejo --agent <name> --print",
		},
		{"current", header + "sandbox_works() {\n", ""},
		{"written by hand", "jobs: {}\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			testkit.WriteFile(t, filepath.Join(root, ".forgejo", "workflows", "verdict-review.yml"), tc.body)
			if got := staleWorkflow(root); got != tc.want {
				t.Errorf("got  %q\nwant %q", got, tc.want)
			}
		})
	}
}

// Installing the package would turn on every profile in it.
func TestProfileCommandAddsOneFile(t *testing.T) {
	t.Parallel()
	if strings.Contains(loadProfile, "install -y") || strings.Count(loadProfile, "/etc/apparmor.d/") != 2 ||
		strings.Count(loadProfile, "sudo ") != 2 {
		t.Errorf("the command does more than add one profile: %s", loadProfile)
	}
}
