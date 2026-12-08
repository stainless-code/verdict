package skill_test

import (
	"os"
	"testing"

	"github.com/stainless-code/verdict/internal/core/skill"
)

func TestARelativeHomeNamesNoSkillsDir(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	req := newRequest(t)
	req.Env = map[string]string{"HOME": "rel"}
	req.Agent = "claude"
	_, ref := skill.Install(t.Context(), req)
	if ref == nil || ref.Code != "skill-no-home" {
		t.Errorf("refusal = %v, want skill-no-home", ref)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Errorf("working directory = %v (%v), want it untouched", entries, err)
	}
}
