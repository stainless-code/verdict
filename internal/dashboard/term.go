package dashboard

import (
	"context"
	"io"
	"sync"
)

const (
	escEnterAlt   = "\x1b[?1049h"
	escLeaveAlt   = "\x1b[?1049l"
	escHideCursor = "\x1b[?25l"
	escShowCursor = "\x1b[?25h"
	escSyncBegin  = "\x1b[?2026h"
	escSyncEnd    = "\x1b[?2026l"
)

const readTickDeciseconds = 1

type startError string

// Error renders the sentinel.
func (e startError) Error() string { return string(e) }

var (
	errNoTTY   error = startError("dashboard: stdin and stdout must both be a terminal")
	errNoVT    error = startError("dashboard: this console does not accept virtual-terminal sequences")
	errRestore error = startError("dashboard: could not restore the terminal mode; run `reset` or `stty sane`")
)

type tty interface {
	size() (cols, rows int, err error)
	read(p []byte) (int, error)
	resized() bool
	stopRequested() bool
	suspend(ctx context.Context) error
	restore() error
}

func keepSize(lastCols, lastRows, cols, rows int, ok bool) (int, int) {
	if !ok || cols <= 0 || rows <= 0 {
		return lastCols, lastRows
	}
	return cols, rows
}

type session struct {
	term tty
	out  io.Writer
	err  error
	once sync.Once
}

func (s *session) enter() error {
	_, err := io.WriteString(s.out, escEnterAlt+escHideCursor)
	return err //nolint:wrapcheck // the loop reports the terminal write as is
}

func (s *session) leave() error {
	_, err := io.WriteString(s.out, escShowCursor+escSyncEnd+escLeaveAlt)
	return err //nolint:wrapcheck // the loop reports the terminal write as is
}

func (s *session) suspend(ctx context.Context) error {
	if err := s.leave(); err != nil {
		return err
	}
	if err := s.term.suspend(ctx); err != nil {
		return err
	}
	return s.enter()
}

func (s *session) restore() error {
	s.once.Do(func() {
		werr := s.leave()
		s.err = s.term.restore()
		if s.err == nil {
			s.err = werr
		}
	})
	return s.err
}
