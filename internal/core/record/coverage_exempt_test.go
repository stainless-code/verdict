package recordcore_test

import (
	"strings"
	"testing"
)

const generatedTypeScriptDiff = "diff --git a/notes.txt b/notes.txt\nindex 1111111..2222222 100644\n" +
	"--- a/notes.txt\n+++ b/notes.txt\n@@ -1,3 +1,3 @@\n top\n-old line\n+new line\n bottom\n" +
	"diff --git a/clients/ts/src/refusal-codes.gen.ts b/clients/ts/src/refusal-codes.gen.ts\n" +
	"index 3333333..4444444 100644\n--- a/clients/ts/src/refusal-codes.gen.ts\n" +
	"+++ b/clients/ts/src/refusal-codes.gen.ts\n@@ -1,3 +1,3 @@\n top\n-old line\n+new line\n bottom\n"

func TestMergeCoverageExemptsGeneratedTypeScript(t *testing.T) {
	coverageBundle(t, generatedTypeScriptDiff, coverageReview("notes.txt", `"coverage":[{"file":"notes.txt","ranges":"all"}],`))
	if ref := runCoverage(t, false, false); ref != nil {
		t.Fatalf("record refused: %+v", ref)
	}
	cov, ok := decodeObject(t, ".verdict/state/"+coverageSlug+"/record.json")["coverage"].(map[string]any)
	if !ok {
		t.Fatalf("record.json carries no coverage receipt")
	}
	if cov["percent"] != float64(100) || cov["gaps"] != float64(0) || cov["exempt"] != float64(1) {
		t.Errorf("coverage receipt = %+v, want percent 100, gaps 0, exempt 1", cov)
	}
}

func TestMergeCoverageGatePassesWhenEveryFileIsExempt(t *testing.T) {
	coverageBundle(t, generatedDiff, coverageReview("dist/app.min.js", `"coverage":[{"file":"dist/app.min.js","ranges":"all"}],`))
	body, warns, err := mergeCoverage(t, true)
	if err != nil {
		t.Fatalf("exemption-only bundle refused: %v", err)
	}
	for _, w := range warns {
		if strings.Contains(w, "coverage:") {
			t.Errorf("exemption-only bundle warned about coverage: %q", w)
		}
	}
	if strings.Contains(body, coverageLinePrefix) {
		t.Errorf("exemption-only bundle added a coverage body line:\n%s", body)
	}
}

func TestMergeCoverageGatePassesOnEmptyAttestationOfNothing(t *testing.T) {
	coverageBundle(t, generatedDiff, coverageReview("dist/app.min.js", `"coverage":[],`))
	if _, _, err := mergeCoverage(t, true); err != nil {
		t.Fatalf("empty attestation of an exemption-only bundle refused: %v", err)
	}
}
