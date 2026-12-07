package egress

import "context"

// Tuning is [tuning], for the tests outside the package.
type Tuning = tuning

// Defaults is what Start runs with.
func Defaults() Tuning { return Tuning{Idle: tunnelIdle, MaxConns: maxConns} }

// StartTuned is Start with a test's tuning.
func StartTuned(ctx context.Context, cfg Config, tune Tuning) (*Proxy, error) {
	return start(ctx, cfg, tune)
}
