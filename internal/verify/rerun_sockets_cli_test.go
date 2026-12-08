//go:build !windows

package verify_test

// `verify --rerun --sandbox` keeps the unix socket posture its record had,
// under the real sandbox.

import (
	"runtime"
	"slices"
	"strconv"
	"testing"

	"github.com/stainless-code/verdict/internal/testenv"
)

// socketSettings is the environment of an operator whose settings have verify's
// unix socket allowance as given.
func socketSettings(t *testing.T, open bool) map[string]string {
	t.Helper()
	dir := t.TempDir()
	writeTreeFile(t, dir, "verdict/settings.json",
		`{"sandbox":{"verify_unix_sockets":`+strconv.FormatBool(open)+`}}`)
	return map[string]string{"XDG_CONFIG_HOME": dir}
}

// socketRepo proposes a command that passes only where it can make a unix
// socket, which only the allowance lets a sandboxed one do.
func socketRepo(t *testing.T) string {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("only the Linux sandbox reads the allowance")
	}
	root := committedRepo(t)
	writeTreeFile(t, root, "probe.py", "import socket\nsocket.socket(socket.AF_UNIX)\n")
	gitOrFatal(t, root, "add", "probe.py")
	gitOrFatal(t, root, "commit", "-q", "-m", "probe")
	writeTreeFile(t, root, bundleRel+"patch.json", `{"verifyCmd":"python3 -I probe.py"}`)
	return root
}

// TestRerunRefusesSocketsItsRecordKeptShut: turning the allowance on later
// gives an already recorded command no socket it did not have.
func TestRerunRefusesSocketsItsRecordKeptShut(t *testing.T) {
	root := socketRepo(t)
	first := jsonVerify(t, root, socketSettings(t, false), "--sandbox")
	sandboxMissing(t, first)
	requireStatus(t, first, "fail", 1)

	got := jsonVerify(t, root, socketSettings(t, true), "--rerun", "--sandbox")
	requireRefusal(t, got, "posture-broader", "sandbox.verify_unix_sockets")
	if after := readHistory(t, root); len(after.Runs) != 1 {
		t.Errorf("a refused re-run recorded %d runs", len(after.Runs))
	}
}

// TestRerunRunsWithoutSocketsItsRecordHad: the record is a ceiling, not a
// grant, so the setting turned off since keeps the sockets shut.
func TestRerunRunsWithoutSocketsItsRecordHad(t *testing.T) {
	root := socketRepo(t)
	first := jsonVerify(t, root, socketSettings(t, true), "--sandbox")
	sandboxMissing(t, first)
	requireStatus(t, first, "fresh-pass", 0)
	same := jsonVerify(t, root, socketSettings(t, true), "--rerun", "--sandbox")
	requireStatus(t, same, "fresh-pass", 0)
	if len(same.Data.Checks[0].PostureDiffers) != 0 {
		t.Errorf("postureDiffers = %q, want none", same.Data.Checks[0].PostureDiffers)
	}

	got := jsonVerify(t, root, socketSettings(t, false), "--rerun", "--sandbox")
	requireStatus(t, got, "fail", 1)
	want := []string{"unix sockets were open then and are not now"}
	if !slices.Equal(got.Data.Checks[0].PostureDiffers, want) {
		t.Errorf("postureDiffers = %q, want %q", got.Data.Checks[0].PostureDiffers, want)
	}
}

// TestRerunGroupRecordsItsSockets: a group run's record carries the allowance
// too, so replaying it under the same settings is no broader.
func TestRerunGroupRecordsItsSockets(t *testing.T) {
	if runtime.GOOS != "linux" {
		testenv.SkipMechanismf(t, "only the Linux sandbox reads the allowance")
	}
	root, _, _ := setupCLIGroupRepo(t)
	first := jsonVerify(t, root, socketSettings(t, true),
		"--sandbox", "--group", "group-a1", "--command", "grep -q root marker.txt")
	sandboxMissing(t, first)
	requireStatus(t, first, "fresh-pass", 0)
	requireStatus(t, jsonVerify(t, root, socketSettings(t, true), "--rerun", "--sandbox"), "fresh-pass", 0)
}
