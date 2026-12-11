package verifycore

import "testing"

func TestExpectedCheckKeepsItsAttribution(t *testing.T) {
	t.Parallel()
	const finding, command = "c111111111111111111111111111111111111111", "go test ./..."
	named := &ExpectedCheck{Finding: finding, Command: command, Named: true}
	if ref := expectedRefusal(named, t.TempDir(), "", command); ref == nil || ref.Code != codeNoVerifyCmd {
		t.Errorf("named check with its name removed = %v, want %s", ref, codeNoVerifyCmd)
	}
	unnamed := &ExpectedCheck{Finding: finding, Command: command}
	if ref := expectedRefusal(unnamed, t.TempDir(), "", command); ref != nil {
		t.Errorf("unattributed check = %v, want it to run", ref)
	}
}
