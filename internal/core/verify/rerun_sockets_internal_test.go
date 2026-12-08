package verifycore

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	"github.com/stainless-code/verdict/internal/hostsandbox"
)

// TestReplayOpensNoSocketsItsRecordKeptShut: a record without the field kept
// them shut, as one made before the field existed counts too.
func TestReplayOpensNoSocketsItsRecordKeptShut(t *testing.T) {
	t.Parallel()
	shut := core.VerifyRun{SandboxMechanism: "bwrap"}
	seatbelt := core.VerifyRun{SandboxMechanism: "sandbox-exec"}
	open := core.VerifyRun{SandboxMechanism: "bwrap", SandboxUnixSockets: true}
	for name, tc := range map[string]struct {
		goos    string
		refused string
		checks  []core.VerifyRun
		setting bool
	}{
		"shut then, open now":        {goos: "linux", checks: []core.VerifyRun{shut}, setting: true, refused: "patch.json check"},
		"seatbelt then, open now":    {goos: "linux", checks: []core.VerifyRun{seatbelt}, setting: true, refused: "patch.json check"},
		"one group of two was shut":  {goos: "linux", checks: []core.VerifyRun{open, {Group: "g2", SandboxMechanism: "bwrap"}}, setting: true, refused: "group g2"},
		"open then and now":          {goos: "linux", checks: []core.VerifyRun{open}, setting: true},
		"shut then and now":          {goos: "linux", checks: []core.VerifyRun{shut}},
		"unwrapped then":             {goos: "linux", checks: []core.VerifyRun{{}}, setting: true},
		"network only then":          {goos: "linux", checks: []core.VerifyRun{{SandboxMechanism: "unshare-net"}}, setting: true},
		"macOS reads no such opt-in": {goos: "darwin", checks: []core.VerifyRun{shut}, setting: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ref := broaderSockets(tc.goos, replayWithSetting(t, tc.setting), tc.checks)
			requireBroaderSockets(t, ref, tc.refused)
		})
	}
}

// replayWithSetting is a sandboxed re-run by an operator whose settings have
// verify's unix socket allowance as given.
func replayWithSetting(t *testing.T, open bool) *Request {
	t.Helper()
	home := t.TempDir()
	dir := filepath.Join(home, ".config", "verdict")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	settings := `{"sandbox":{"verify_unix_sockets":` + strconv.FormatBool(open) + `}}`
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(settings), 0o600); err != nil {
		t.Fatal(err)
	}
	req := &Request{Sandbox: true}
	req.Environ = []string{"HOME=" + home, "USERPROFILE=" + home}
	return req
}

// requireBroaderSockets wants no refusal for "", else one naming check.
func requireBroaderSockets(t *testing.T, ref *core.RefusalError, check string) {
	t.Helper()
	if check == "" {
		if ref != nil {
			t.Errorf("refused: %s", ref.Message)
		}
		return
	}
	if ref == nil || ref.Code != codePostureBroader || !strings.Contains(ref.Message, check) {
		t.Errorf("ref = %+v, want %s naming the %s", ref, codePostureBroader, check)
	}
}

// TestReplayHoldsTheRulesEachWrapperTook pins the check made after each
// wrapper is built: a setting opened after the up-front check still refuses a
// check its record kept shut.
func TestReplayHoldsTheRulesEachWrapperTook(t *testing.T) {
	t.Parallel()
	open := &sandbox{rules: hostsandbox.Rules{UnixSockets: true}}
	for name, tc := range map[string]struct {
		recorded *core.VerifyRun
		sb       *sandbox
		refused  string
	}{
		"shut then, open now":  {recorded: &core.VerifyRun{Group: "g1", SandboxMechanism: "bwrap"}, sb: open, refused: "group g1"},
		"open then and now":    {recorded: &core.VerifyRun{SandboxMechanism: "bwrap", SandboxUnixSockets: true}, sb: open},
		"shut then and now":    {recorded: &core.VerifyRun{SandboxMechanism: "bwrap"}, sb: &sandbox{}},
		"network only then":    {recorded: &core.VerifyRun{SandboxMechanism: "unshare-net"}, sb: open},
		"not a replay":         {sb: open},
		"no wrapper this time": {recorded: &core.VerifyRun{SandboxMechanism: "bwrap"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			st := &state{req: &Request{replay: tc.recorded}}
			requireBroaderSockets(t, st.socketsWidened(tc.sb), tc.refused)
		})
	}
}
