package verifycore_test

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	verifycore "github.com/stainless-code/verdict/internal/core/verify"
	"github.com/stainless-code/verdict/internal/testkit"
)

const (
	pinnedBundle = ".verdict/state/5201"
	otherBundle  = ".verdict/state/other"
)

func TestVerifyRefusesSymlinkedBundle(t *testing.T) {
	t.Chdir(t.TempDir())
	outside := t.TempDir()
	testkit.WriteFile(t, filepath.Join(outside, "patch.json"), `{"verifyCmd":"printf ok"}`)
	if err := os.MkdirAll(".verdict/state", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, pinnedBundle); err != nil {
		t.Fatal(err)
	}
	cmdr := &scriptCommander{res: core.Result{Stdout: "ok"}}
	_, ref := verifycore.Run(context.Background(), verifyRequest(&testkit.Collector{}, cmdr, "10", []string{"PATH=/bin"}, true))
	if ref == nil {
		t.Fatal("verify through a symlinked bundle succeeded, want a refusal")
	}
	if len(cmdr.got) != 0 {
		t.Errorf("refusal spawned %d commands", len(cmdr.got))
	}
	if _, err := os.Stat(filepath.Join(outside, "verify-receipt.json")); !os.IsNotExist(err) {
		t.Errorf("a receipt landed outside the repository (%v)", err)
	}
}

func TestVerifyBundleSwappedMidRun(t *testing.T) {
	for _, tc := range []struct {
		replace func(t *testing.T)
		name    string
	}{
		{replaceWithSymlink, "symlink-to-other-bundle"},
		{replaceWithDirectory, "fresh-directory"},
	} {
		t.Run(tc.name, func(t *testing.T) { checkSwapLeavesNoReceipt(t, tc.replace) })
	}
}

func replaceWithSymlink(t *testing.T) {
	t.Helper()
	if err := os.Symlink("other", pinnedBundle); err != nil {
		t.Fatal(err)
	}
}

func replaceWithDirectory(t *testing.T) {
	t.Helper()
	if err := os.Mkdir(pinnedBundle, 0o755); err != nil {
		t.Fatal(err)
	}
}

func trySwap(t *testing.T, dir string) (blocked bool) {
	t.Helper()
	err := os.Rename(dir, dir+".moved")
	if err != nil && runtime.GOOS == "windows" {
		return true
	}
	if err != nil {
		t.Fatal(err)
	}
	return false
}

func checkSwapLeavesNoReceipt(t *testing.T, replace func(t *testing.T)) {
	t.Helper()
	bundle(t, `{"verifyCmd":"printf ok"}`)
	testkit.WriteFile(t, pinnedBundle+"/verify-receipt.json", receiptAt(""))
	testkit.WriteFile(t, otherBundle+"/patch.json", `{"verifyCmd":"printf ok"}`)
	blocked := false
	cmdr := &scriptCommander{res: core.Result{Stdout: "ok"}, onRun: func() {
		if blocked = trySwap(t, pinnedBundle); !blocked {
			replace(t)
		}
	}}
	_, ref := verifycore.Run(context.Background(), verifyRequest(&testkit.Collector{}, cmdr, "10", []string{"PATH=/bin"}, true))
	if blocked {
		requireNoReceipt(t, otherBundle, pinnedBundle+".moved")
		return
	}
	if ref == nil || !strings.Contains(ref.Message, "changed while the command ran") {
		t.Fatalf("refusal = %v, want the changed-bundle refusal", ref)
	}
	requireNoReceipt(t, otherBundle, pinnedBundle+".moved", pinnedBundle)
}

func requireNoReceipt(t *testing.T, dirs ...string) {
	t.Helper()
	for _, dir := range dirs {
		if _, err := os.Stat(dir + "/verify-receipt.json"); !os.IsNotExist(err) {
			t.Errorf("%s/verify-receipt.json exists (%v), want no receipt anywhere", dir, err)
		}
	}
}

func TestVerifyReceiptKeepsSigReadFirst(t *testing.T) {
	bundle(t, `{"verifyCmd":"printf ok","findingSig":"c123456789abcdef"}`)
	cmdr := &scriptCommander{res: core.Result{Stdout: "ok"}, onRun: func() {
		testkit.WriteFile(t, pinnedBundle+"/patch.json", `{"verifyCmd":"printf ok"}`)
	}}
	if _, ref := verifycore.Run(context.Background(), verifyRequest(&testkit.Collector{}, cmdr, "10", []string{"PATH=/bin"}, true)); ref != nil {
		t.Fatalf("Run refusal: %v", ref)
	}
	checkReceiptFile(t, "c123456789abcdef")
}

func TestVerifyUnrecordableRunLeavesNoReceipt(t *testing.T) {
	bundle(t, `{"verifyCmd":"printf ok"}`)
	testkit.WriteFile(t, pinnedBundle+"/verify-receipt.json", receiptAt(""))
	cmdr := &scriptCommander{res: core.Result{Stdout: "ok"}, onRun: func() {
		testkit.WriteFile(t, pinnedBundle+"/patch.json", `not json`)
	}}
	_, ref := verifycore.Run(context.Background(), verifyRequest(&testkit.Collector{}, cmdr, "10", []string{"PATH=/bin"}, true))
	if ref == nil || ref.Code != "corrupt-store" {
		t.Fatalf("refusal = %v, want corrupt-store", ref)
	}
	if _, err := os.Stat(pinnedBundle + "/verify-receipt.json"); !os.IsNotExist(err) {
		t.Errorf("an earlier passing receipt survived a run that could not record (%v)", err)
	}
}

func TestVerifyGroupBundleSwappedMidRun(t *testing.T) {
	root := groupBundle(t)
	dir := filepath.Join(root, ".verdict", "state", "7")
	outside := t.TempDir()
	blocked := false
	cmdr := &groupCommander{out: "ok\n", onRun: func() {
		if blocked = trySwap(t, dir); !blocked {
			replaceWith(t, outside, dir)
		}
	}}
	_, ref := verifycore.Run(context.Background(), groupRequest(root, "group-a1", "go test ./...", cmdr))
	if !blocked && (ref == nil || !strings.Contains(ref.Message, "changed while the command ran")) {
		t.Fatalf("refusal = %v, want the changed-bundle refusal", ref)
	}
	requireNoGroupReceipt(t, outside, dir+".moved")
}

func replaceWith(t *testing.T, target, dir string) {
	t.Helper()
	if err := os.Symlink(target, dir); err != nil {
		t.Fatal(err)
	}
}

func requireNoGroupReceipt(t *testing.T, dirs ...string) {
	t.Helper()
	for _, d := range dirs {
		if _, err := os.Stat(filepath.Join(d, "validation-group-a1.json")); !os.IsNotExist(err) {
			t.Errorf("%s/validation-group-a1.json exists (%v), want no receipt written", d, err)
		}
	}
}

func TestVerifyRefusesEscapingPatchSymlink(t *testing.T) {
	t.Chdir(t.TempDir())
	outside := filepath.Join(t.TempDir(), "patch.json")
	testkit.WriteFile(t, outside, `{"verifyCmd":"printf ok"}`)
	if err := os.MkdirAll(pinnedBundle, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, pinnedBundle+"/patch.json"); err != nil {
		t.Fatal(err)
	}
	cmdr := &scriptCommander{res: core.Result{Stdout: "ok"}}
	_, ref := verifycore.Run(context.Background(), verifyRequest(&testkit.Collector{}, cmdr, "10", []string{"PATH=/bin"}, true))
	if ref == nil || ref.Code != "corrupt-store" {
		t.Fatalf("refusal = %v, want corrupt-store", ref)
	}
	if len(cmdr.got) != 0 || cmdr.gits != 0 {
		t.Errorf("an escaping patch.json ran %d commands and %d git reads, want none", len(cmdr.got), cmdr.gits)
	}
}

func TestVerifyGroupTailSanitizesBeforeTheCut(t *testing.T) {
	root := groupBundle(t)
	const suffix = "secretsuffix1234567890"
	out := strings.Repeat("x", 100) + " sk-ant-api03-ZZ" + suffix + " " + strings.Repeat(".", 4000-len(suffix)-1)
	cmdr := &groupCommander{out: out}
	if _, ref := verifycore.Run(context.Background(), groupRequest(root, "group-a1", "go test ./...", cmdr)); ref != nil {
		t.Fatalf("Run: %v", ref)
	}
	receipt, found, ref := verifycore.ReadValidationReceipt(filepath.Join(root, ".verdict", "state", "7"), "group-a1")
	if ref != nil || !found {
		t.Fatalf("receipt found=%v ref=%v", found, ref)
	}
	if strings.Contains(receipt.OutputTail, suffix) {
		t.Fatalf("tail keeps the cut credential's second half: %q", receipt.OutputTail[:64])
	}
}

func TestVerifyGroupRefusesOtherContent(t *testing.T) {
	root := groupBundle(t)
	cmdr := &groupCommander{out: "ok\n", worktree: strings.Repeat("0d1f", 10)}
	_, ref := verifycore.Run(context.Background(), groupRequest(root, "group-a1", "go test ./...", cmdr))
	if ref == nil || ref.Code != "head-mismatch" || !strings.Contains(ref.Message, "is not the reviewed commit") {
		t.Fatalf("refusal = %v, want head-mismatch naming the reviewed commit", ref)
	}
	if len(cmdr.runs) != 0 {
		t.Errorf("a content mismatch ran %d commands", len(cmdr.runs))
	}
	requireNoGroupReceipt(t, filepath.Join(root, ".verdict", "state", "7"))
}

func TestVerifyGroupRefusalCarriesCleanupWarning(t *testing.T) {
	root := groupBundle(t)
	cmdr := &groupCommander{out: "ok\n", worktree: strings.Repeat("0d1f", 10), stuck: true}
	_, ref := verifycore.Run(context.Background(), groupRequest(root, "group-a1", "go test ./...", cmdr))
	if ref == nil || ref.Code != "head-mismatch" {
		t.Fatalf("refusal = %v, want head-mismatch", ref)
	}
	requireCleanupWarning(t, ref.Warnings)
}

func requireCleanupWarning(t *testing.T, warnings []string) {
	t.Helper()
	if !slices.ContainsFunc(warnings, func(w string) bool { return strings.Contains(w, "snapshot cleanup") }) {
		t.Fatalf("warnings = %q, want the snapshot cleanup warning", warnings)
	}
}

func TestReadValidationReceiptRejectsTrailingData(t *testing.T) {
	root := groupBundle(t)
	if _, ref := verifycore.Run(context.Background(), groupRequest(root, "group-a1", "go test ./...",
		&groupCommander{out: "ok\n"})); ref != nil {
		t.Fatalf("Run: %v", ref)
	}
	path := filepath.Join(root, ".verdict", "state", "7", "validation-group-a1.json")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"passed":true}`); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	_, _, ref := verifycore.ReadValidationReceipt(filepath.Dir(path), "group-a1")
	if ref == nil || !strings.Contains(ref.Message, "trailing data after the receipt object") {
		t.Fatalf("read = %v, want the trailing-data refusal", ref)
	}
}
