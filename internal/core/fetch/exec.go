package fetchcore

import (
	"fmt"
	"strings"

	"github.com/stainless-code/verdict/internal/atomic"
	"github.com/stainless-code/verdict/internal/noblock"
)

func writeErrFile(path, stderr string) error {
	if err := atomic.WriteErrSidecar(path, []byte(stderr)); err != nil {
		return &fetchWriteError{path: path, err: err}
	}
	return nil
}

type fetchWriteError struct {
	err  error
	path string
}

func (e *fetchWriteError) Error() string {
	return "could not write " + e.path + ": " + e.err.Error()
}

func (e *fetchWriteError) Unwrap() error {
	return e.err
}

type internalError struct{ msg string }

func (e *internalError) Error() string { return e.msg }

func internalErrorf(format string, args ...any) *internalError {
	return &internalError{msg: fmt.Sprintf(format, args...)}
}

func headBytes(s string, n int) string {
	b := []byte(s)
	if len(b) > n {
		b = b[:n]
	}
	return strings.TrimRight(string(b), newline)
}

func readOptional(path string) string {
	raw, err := noblock.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(raw)
}

const compareErrHeadBytes = 300
