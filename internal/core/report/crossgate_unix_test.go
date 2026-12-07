//go:build unix

package reportcore_test

import (
	"context"
	"syscall"
	"testing"

	"github.com/stainless-code/verdict/internal/core"
	reportcore "github.com/stainless-code/verdict/internal/core/report"
	"github.com/stainless-code/verdict/internal/testenv"
)

// TestCrossGateFIFOInputNeverBlocks proves a sealed input swapped for a FIFO
// with no writer is named instead of waited on.
func TestCrossGateFIFOInputNeverBlocks(t *testing.T) {
	incompleteBundle(t, crossEntryJSON("important", ""))
	if err := syscall.Mkfifo(crossStore+"/context.txt", 0o600); err != nil {
		t.Fatal(err)
	}
	var resp *reportcore.Response
	var ref *core.RefusalError
	done := make(chan struct{})
	go func() {
		defer close(done)
		resp, ref = reportcore.Run(context.Background(), crossRequest())
	}()
	testenv.Until(t, func() bool {
		select {
		case <-done:
			return true
		default:
			return false
		}
	})
	if ref != nil {
		t.Fatalf("Run refusal: %v", ref)
	}
	assertBlockedGate(t, resp, "context.txt cannot be read")
}
