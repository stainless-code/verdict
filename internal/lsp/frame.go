package lsp

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"strconv"
	"strings"
)

const (
	maxFrameBytes    = 16 << 20
	maxHeaderBytes   = 8 << 10
	initialBodyBytes = 64 << 10
	maxLengthDigits  = 8
	headerLength     = "content-length"
	headerSep        = ":"
	headerPrefix     = "Content-Length: "
	headerEnd        = "\r\n\r\n"
	decimalBase      = 10
)

type frameKindError string

func (k frameKindError) Error() string { return string(k) }

const (
	errFrameHeader   frameKindError = "malformed frame header"
	errFrameTooLarge frameKindError = "frame exceeds the 16 MiB cap"
)

type frameError struct {
	kind   frameKindError
	detail string
}

func (e *frameError) Error() string { return e.kind.Error() + ": " + e.detail }

func (e *frameError) Unwrap() error { return e.kind }

func headerErr(detail string) error { return &frameError{kind: errFrameHeader, detail: detail} }

type ioError struct {
	err error
	op  string
}

func (e *ioError) Error() string { return e.op + ": " + e.err.Error() }

func (e *ioError) Unwrap() error { return e.err }

func readFrame(r *bufio.Reader) ([]byte, error) {
	length, err := readHeaders(r)
	if err != nil {
		return nil, err
	}
	var body bytes.Buffer
	body.Grow(min(length, initialBodyBytes))
	n, err := io.CopyN(&body, r, int64(length))
	if err != nil {
		if errors.Is(err, io.EOF) && n < int64(length) {
			return nil, io.ErrUnexpectedEOF
		}
		return nil, &ioError{op: "read frame body", err: err}
	}
	return body.Bytes(), nil
}

type headerBlock struct {
	length int
	seen   int
	lines  int
}

func readHeaders(r *bufio.Reader) (int, error) {
	block := headerBlock{length: -1}
	for {
		line, err := readHeaderLine(r, &block.seen)
		if err != nil {
			return 0, eofIn(err, block.lines == 0 && line == "")
		}
		end, err := block.take(line)
		if err != nil || end {
			return block.result(err)
		}
	}
}

func (b *headerBlock) take(line string) (bool, error) {
	if line == "" {
		return b.lines > 0, nil
	}
	b.lines++
	return false, b.add(line)
}

func (b *headerBlock) result(err error) (int, error) {
	if err != nil {
		return 0, err
	}
	if b.length < 0 {
		return 0, headerErr("missing Content-Length")
	}
	return b.length, nil
}

func eofIn(err error, between bool) error {
	if !errors.Is(err, io.EOF) {
		return err
	}
	if between {
		return io.EOF
	}
	return io.ErrUnexpectedEOF
}

func (b *headerBlock) add(line string) error {
	name, value, ok := strings.Cut(line, headerSep)
	if !ok {
		return headerErr("header line without a colon")
	}
	if !strings.EqualFold(strings.TrimSpace(name), headerLength) {
		return nil
	}
	if b.length >= 0 {
		return headerErr("duplicate Content-Length")
	}
	n, err := parseLength(strings.TrimSpace(value))
	if err != nil {
		return err
	}
	b.length = n
	return nil
}

func readHeaderLine(r *bufio.Reader, seen *int) (string, error) {
	var line []byte
	for {
		chunk, err := r.ReadSlice('\n')
		*seen += len(chunk)
		if *seen > maxHeaderBytes {
			return "", headerErr("header block exceeds 8 KiB")
		}
		line = append(line, chunk...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		text := string(bytes.TrimRight(line, "\r\n"))
		if err != nil {
			return text, &ioError{op: "read frame header", err: err}
		}
		return text, nil
	}
}

func parseLength(value string) (int, error) {
	if value == "" || strings.Trim(value, "0123456789") != "" {
		return 0, headerErr("non-numeric Content-Length " + strconv.Quote(value))
	}
	if len(value) > maxLengthDigits {
		return 0, &frameError{kind: errFrameTooLarge, detail: "Content-Length " + value}
	}
	n, err := strconv.Atoi(value)
	if err != nil || n > maxFrameBytes {
		return 0, &frameError{kind: errFrameTooLarge, detail: "Content-Length " + value}
	}
	return n, nil
}

func encodeFrame(body []byte) []byte {
	out := make([]byte, 0, len(body)+len(headerPrefix)+len(headerEnd)+maxLengthDigits)
	out = append(out, headerPrefix...)
	out = strconv.AppendInt(out, int64(len(body)), decimalBase)
	out = append(out, headerEnd...)
	return append(out, body...)
}
