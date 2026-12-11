package adoptcore

import (
	"os"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/identity"
)

func TestScanPatchTwinsRefusesAStoreItCannotList(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.MkdirAll(".verdict", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(".verdict/state", []byte("not a directory"), 0o644); err != nil {
		t.Fatal(err)
	}
	st := &state{req: autoRequest("auto")}
	_, ref := st.scanPatchTwins(t.Context(), &identity.Identity{})
	if ref == nil || ref.Code != "corrupt-store" {
		t.Fatalf("scan over a file store = %v; want corrupt-store", ref)
	}
	if !strings.Contains(ref.Message, ".verdict/state") {
		t.Errorf("message = %q; want it to name the store", ref.Message)
	}
}

func TestLoadFromEntriesRefusesOutdatedStore(t *testing.T) {
	dir := t.TempDir()
	old := `[{"sig":"c111","status":"open","verification":[{"model":"a","verdict":"refuted"}]}]`
	if err := os.WriteFile(dir+"/findings.json", []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	st := &state{req: autoRequest("auto")}
	_, ref := st.loadFromEntries(dir)
	if ref == nil || ref.Code != "bundle-outdated" {
		t.Fatalf("loadFromEntries = %v, want bundle-outdated", ref)
	}
}
