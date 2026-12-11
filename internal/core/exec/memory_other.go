//go:build !linux && !darwin

package exec

import "context"

func processTable(context.Context) ([]processRow, error) {
	return nil, watchdogError("no process table reader on this platform")
}

func swappedBytes(int) int64 { return 0 }

func pinProcess(int, string, *launchMark) func(context.Context) {
	return func(context.Context) {}
}
