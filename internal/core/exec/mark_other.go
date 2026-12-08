//go:build !darwin

package exec

import (
	"context"

	"github.com/stainless-code/verdict/internal/core"
)

// launchMark finds what a macOS sandbox launch left running. Elsewhere the
// launch's own namespace or job takes its processes with it.
type launchMark struct{}

func markLaunch(cmd *core.Command) (*core.Command, *launchMark, error) { return cmd, nil, nil }

func (*launchMark) holds(int) bool { return false }

func (*launchMark) end(context.Context, processReader) (bool, error) { return false, nil }

func (*launchMark) close() {}
