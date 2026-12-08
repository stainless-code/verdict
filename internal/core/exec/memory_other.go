//go:build !linux && !darwin

package exec

import "context"

// processTable has no reader on this platform, so a memory cap refuses.
func processTable(context.Context) ([]processRow, error) {
	return nil, watchdogError("no process table reader on this platform")
}

// swappedBytes has nothing to read.
func swappedBytes(int) int64 { return 0 }

// pinProcess has nothing to end where no process is listed.
func pinProcess(int, string, *launchMark) func(context.Context) {
	return func(context.Context) {}
}
