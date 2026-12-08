package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSkillForceHintRoundTrips proves the --force re-run a refusal names is the
// command the operator ran: running it reaches the target that refused.
func TestSkillForceHintRoundTrips(t *testing.T) {
	for name, tc := range map[string]forceHint{
		"install agent": {
			args: []string{"skill", "install", "--agent", "claude"},
			want: "verdict skill install --agent claude --force",
		},
		"install two agents": {
			args: []string{"skill", "install", "--agent=cursor", "--agent", "claude"},
			want: "verdict skill install --agent cursor --agent claude --force",
		},
		"install detect": {
			args: []string{"skill", "install", "--detect"},
			want: "verdict skill install --detect --force",
		},
		"install json": {
			args: []string{"skill", "install", "--agent", "claude", "--json"},
			want: "verdict skill install --agent claude --force --json",
		},
		"uninstall agent": {
			args: []string{"skill", "uninstall", "--agent", "claude"},
			want: "verdict skill uninstall --agent claude --force",
		},
	} {
		t.Run(name, func(t *testing.T) { assertForceHintRuns(t, tc) })
	}
}

// forceHint is one refused command and the one its refusal must name.
type forceHint struct {
	want string
	args []string
}

// assertForceHintRuns refuses the command over a foreign skill, then runs the
// command the refusal names.
func assertForceHintRuns(t *testing.T, tc forceHint) {
	t.Helper()
	hermeticEnv(t)
	setTestVersion(t)
	target := filepath.Join(os.Getenv("HOME"), ".claude", "skills", "verdict")
	foreignSkill(t, target)
	code, out, stderr := runCapture(t, tc.args)
	if code == 0 {
		t.Fatalf("%v did not refuse:\n%s%s", tc.args, out, stderr)
	}
	if said := out + stderr; !strings.Contains(said, "re-run `"+tc.want+"` to ") {
		t.Fatalf("refusal does not name %q:\n%s", tc.want, said)
	}
	code, out, stderr = runCapture(t, strings.Fields(tc.want)[1:])
	if code != 0 {
		t.Fatalf("%q exit = %d:\n%s%s", tc.want, code, out, stderr)
	}
	_, err := os.Stat(filepath.Join(target, "NOTICE.md"))
	if removed := tc.args[1] == "uninstall"; removed != os.IsNotExist(err) {
		t.Errorf("%q left NOTICE.md stat = %v", tc.want, err)
	}
}

// TestSkillForceHintQuotesADir proves a --dir the shell would split comes back
// as one argument, in the hint and in the re-enter line.
func TestSkillForceHintQuotesADir(t *testing.T) {
	hermeticEnv(t)
	setTestVersion(t)
	dir := filepath.Join(t.TempDir(), "my skills")
	foreignSkill(t, filepath.Join(dir, "verdict"))
	_, _, stderr := runCapture(t, []string{"skill", "install", "--dir", dir})
	for _, want := range []string{
		"re-run `verdict skill install --dir '" + dir + "' --force` to ",
		"re-enter: verdict skill install --dir '" + dir + "'\n",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, stderr)
		}
	}
}

// foreignSkill seeds a skill dir no verdict receipt owns.
func foreignSkill(t *testing.T, target string) {
	t.Helper()
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "NOTICE.md"), []byte("someone else's\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}
