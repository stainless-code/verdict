//go:build !linux && !darwin

package exec

import (
	"context"

	"github.com/stainless-code/verdict/internal/core"
)

// launchMark finds what a sandbox launch started. There is no sandbox here: a
// job takes its processes with it.
type launchMark struct{}

func markLaunch(cmd *core.Command) (*core.Command, *launchMark, error) { return cmd, nil, nil }

func (*launchMark) holds(int) bool { return false }

func (*launchMark) learn(int, string) bool { return false }

func (*launchMark) end(context.Context, processReader) (bool, error) { return false, nil }

func (*launchMark) close() {}
