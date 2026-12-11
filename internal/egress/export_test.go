package egress

import (
	"context"
	"net/http"
)

type Tuning = tuning

func Defaults() Tuning { return Tuning{Idle: tunnelIdle, MaxConns: maxConns} }

func Wrap(p *Proxy, wrap func(http.Handler) http.Handler) {
	p.server.Handler = wrap(p.server.Handler)
}

func StartTuned(ctx context.Context, cfg Config, tune Tuning) (*Proxy, error) {
	return start(ctx, cfg, tune)
}
