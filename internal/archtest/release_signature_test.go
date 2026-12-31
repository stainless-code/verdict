package archtest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const releaseVerifyStep = "      - name: Verify the published checksums signature"

const releaseAttestStep = "      - name: Attest build provenance"

const releaseGate = "        if: steps.release.outputs.current == 'true'"

const releaseSigningStep = "      - name: Create Release Pull Request or Publish to npm"

type contractCosign struct {
	Identity       string `json:"identity"`
	Issuer         string `json:"issuer"`
	IdentityRegexp string `json:"identityRegexp"`
	Trigger        string `json:"trigger"`
}

func TestReleaseVerifiesPublishedSignature(t *testing.T) {
	block := releaseJob(t)
	step := stepBlock(block, releaseVerifyStep)
	if step == nil {
		t.Fatal("release.yml has no step verifying the published signature: a mis-signed bundle ships ungraded")
	}
	checkVerifyStep(t, step)
	checkVerifyFollowsSigning(t, block)
	checkAttestFollowsVerify(t, block)
}

func checkVerifyStep(t *testing.T, step []string) {
	t.Helper()
	joined := strings.Join(step, "\n")
	for _, want := range []string{"cosign verify-blob", "--bundle"} {
		if !strings.Contains(joined, want) {
			t.Errorf("the verify step no longer runs %q", want)
		}
	}
	if !slices.Contains(step, releaseGate) {
		t.Errorf("the verify step lost its gate %q: a Version-PR run that signs nothing would fail it", releaseGate)
	}
	for _, pin := range certificatePins(t) {
		if !strings.Contains(joined, pin.want) {
			t.Errorf("the verify step does not pin the certificate %s (%q): an installer would reject what this job accepted",
				pin.name, pin.want)
		}
	}
}

func checkVerifyFollowsSigning(t *testing.T, block []string) {
	t.Helper()
	signAt := slices.Index(block, releaseSigningStep)
	if signAt < 0 {
		t.Fatalf("release.yml no longer has %q: the verify step would grade nothing",
			strings.TrimSpace(releaseSigningStep))
	}
	if slices.Index(block, releaseVerifyStep) < signAt {
		t.Error("the verify step runs before the signing step: it would grade a bundle that does not exist yet")
	}
}

// checkAttestFollowsVerify holds the attestation to the file whose signature
// was verified: a second run downloads it instead of building it.
func checkAttestFollowsVerify(t *testing.T, block []string) {
	t.Helper()
	step := stepBlock(block, releaseAttestStep)
	if !slices.Contains(step, releaseGate) {
		t.Errorf("the attest step lost its gate %q: it would attest a release of another commit", releaseGate)
	}
	if want := "          subject-path: ${{ runner.temp }}/signed/checksums.txt"; !slices.Contains(step, want) {
		t.Errorf("the attest step does not attest the verified download, %q", strings.TrimSpace(want))
	}
	if slices.Index(block, releaseAttestStep) < slices.Index(block, releaseVerifyStep) {
		t.Error("the attest step runs before the verify step: it would attest an unverified file")
	}
}

func certificatePins(t *testing.T) []struct{ name, want string } {
	t.Helper()
	cosign := readContractCosign(t)
	return []struct{ name, want string }{
		{"identity", `--certificate-identity "` + cosign.Identity + `"`},
		{"issuer", `--certificate-oidc-issuer "` + cosign.Issuer + `"`},
		{"trigger", "--certificate-github-workflow-trigger " + cosign.Trigger},
		{"workflow SHA", "--certificate-github-workflow-sha"},
	}
}

func TestContractCosignIdentityAgrees(t *testing.T) {
	cosign := readContractCosign(t)
	if cosign.Identity == "" || cosign.Issuer == "" || cosign.Trigger == "" {
		t.Fatalf("release/contract.json has an empty cosign pin: %+v", cosign)
	}
	re, err := regexp.Compile(cosign.IdentityRegexp)
	if err != nil {
		t.Fatalf("contract cosign.identityRegexp %q: %v", cosign.IdentityRegexp, err)
	}
	if !re.MatchString(cosign.Identity) {
		t.Errorf("contract cosign.identity %q is not matched by its own identityRegexp %q",
			cosign.Identity, cosign.IdentityRegexp)
	}
}

func releaseJob(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(moduleRoot(t), ".github", "workflows", "release.yml"))
	if err != nil {
		t.Fatalf("read release.yml: %v", err)
	}
	block := workflowJobs(t, "release.yml", string(raw))["release"]
	if len(block) == 0 {
		t.Fatal("release.yml has no release job: the signature gate would pass on nothing")
	}
	return block
}

func stepBlock(block []string, header string) []string {
	start := slices.Index(block, header)
	if start < 0 {
		return nil
	}
	end := start + 1
	for end < len(block) && !strings.HasPrefix(block[end], "      - name: ") {
		end++
	}
	return block[start:end]
}

func readContractCosign(t *testing.T) contractCosign {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(moduleRoot(t), "release", "contract.json"))
	if err != nil {
		t.Fatalf("read release/contract.json: %v", err)
	}
	var contract struct {
		Cosign contractCosign `json:"cosign"`
	}
	if err := json.Unmarshal(raw, &contract); err != nil {
		t.Fatalf("parse release/contract.json: %v", err)
	}
	return contract.Cosign
}
