package egress

import (
	"context"
	"net/http"
)

// Tuning is [tuning], for the tests outside the package.
type Tuning = tuning

// Defaults is what Start runs with.
func Defaults() Tuning { return Tuning{Idle: tunnelIdle, MaxConns: maxConns} }

// Wrap puts wrap around the proxy's handler, so a test can hold a request
// between its arrival and the tunnel's setup. Call it before the first
// connection.
func Wrap(p *Proxy, wrap func(http.Handler) http.Handler) {
	p.server.Handler = wrap(p.server.Handler)
}

// StartTuned is Start with a test's tuning.
func StartTuned(ctx context.Context, cfg Config, tune Tuning) (*Proxy, error) {
	return start(ctx, cfg, tune)
}
