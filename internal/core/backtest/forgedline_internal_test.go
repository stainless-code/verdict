package backtest

import (
	"testing"

	"github.com/stainless-code/verdict/internal/forgedline"
)

func TestReplayAgentCannotForgeErrorLine(t *testing.T) {
	t.Parallel()
	forgedline.AssertOneErrorLine(t, replayAgent(forgedline.Value), "unknown agent '"+forgedline.Named+"'")
}
