package recordcore_test

import (
	"path/filepath"
	"testing"

	"github.com/stainless-code/verdict/internal/config"
	"github.com/stainless-code/verdict/internal/controls"
	"github.com/stainless-code/verdict/internal/readcommon"
)

func seedControls(t *testing.T, bundleDir string) {
	t.Helper()
	base := readcommon.BundleBase(bundleDir, nil)
	if base == "" {
		return
	}
	snap, ref := controls.Resolve(t.Context(), nil, &controls.Request{
		Root: filepath.Join(bundleDir, "..", "..", ".."), BundleDir: bundleDir, BaseSHA: base, AllowHead: true,
	})
	if ref != nil {
		t.Fatalf("seed controls: %v", ref)
	}
	rs := &config.RunState{
		BaseSHA:    base,
		Trusted:    true,
		CapturedAt: "2026-11-02T12:00:00Z",
		Evidence:   config.Evidence{SchemaVersion: "1", BaseSHA: base, Plan: config.Plan{Status: config.PendingStatus}},
		Resolved:   &config.Resolved{Plan: config.Plan{Status: config.PendingStatus}},
		Inventory:  config.InventoryHashes(snap),
	}
	if serr := config.WriteRunState(bundleDir, rs); serr != nil {
		t.Fatalf("seed run state: %v", serr)
	}
}
