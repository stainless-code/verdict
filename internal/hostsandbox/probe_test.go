package hostsandbox

import (
	"slices"
	"testing"
	"time"
)

func TestTheProbesTimeGrowsWithTheMounts(t *testing.T) {
	t.Parallel()
	for mounts, want := range map[int]time.Duration{
		0: ProbeTime, promptMounts: ProbeTime, 1500: ProbeTime + 39*time.Second, 2700: ProbeTime + 75*time.Second,
	} {
		// The text of a link neither ends the options nor is a mount.
		argv := []string{"bwrap", symlinkOption, "--", "/repo/a"}
		argv = append(argv, slices.Repeat([]string{symlinkOption, Tmpfs, "/repo/b"}, 300)...)
		argv = append(argv, slices.Repeat([]string{ROBind, "/dev/null", "/repo/.env"}, mounts)...)
		argv = append(argv, "--", "sh", "-c", "true", Tmpfs, Tmpfs)
		if got := ProbeTimeOf(argv); got != want {
			t.Errorf("%d mounts get %s, want %s", mounts, got, want)
		}
	}
	shared := append([]string{"bwrap"}, slices.Repeat([]string{roBindFDOption, "7", "/repo/deps"}, 1500)...)
	if got, want := ProbeTimeOf(shared), ProbeTime+39*time.Second; got != want {
		t.Errorf("1500 shared folders get %s, want %s", got, want)
	}
	if got := ProbeTimeOf([]string{"sandbox-exec", "-p", "(version 1)", "true"}); got != ProbeTime {
		t.Errorf("a launch without mounts gets %s, want %s", got, ProbeTime)
	}
}
