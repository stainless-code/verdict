package schemagen

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/textproto"
	"strconv"
	"testing"
	"time"

	"github.com/stainless-code/verdict/internal/lsp"
)

// lspPeer is the client end of one in-process language server session. Its
// frames are drained as they arrive: the pipes are unbuffered, so a client
// that only read between its own writes would deadlock on a notification.
type lspPeer struct {
	in     io.Writer
	t      *testing.T
	frames chan lspFrame
	id     int
}

type lspFrame struct {
	ID     *int            `json:"id"`
	Method string          `json:"method"`
	Result json.RawMessage `json:"result"`
	Error  json.RawMessage `json:"error"`
}

func drainLSP(out io.Reader, frames chan<- lspFrame) {
	defer close(frames)
	reader := textproto.NewReader(bufio.NewReader(out))
	for {
		frame, err := readLSPFrame(reader)
		if err != nil {
			return
		}
		frames <- frame
	}
}

func readLSPFrame(reader *textproto.Reader) (frame lspFrame, err error) {
	header, err := reader.ReadMIMEHeader()
	if err != nil {
		return frame, err
	}
	size, err := strconv.Atoi(header.Get("Content-Length"))
	if err != nil {
		return frame, err
	}
	body := make([]byte, size)
	if _, err := io.ReadFull(reader.R, body); err != nil {
		return frame, err
	}
	return frame, json.Unmarshal(body, &frame)
}

func (p *lspPeer) send(message map[string]any) {
	p.t.Helper()
	body, err := json.Marshal(message)
	if err != nil {
		p.t.Fatal(err)
	}
	if _, err := io.WriteString(p.in, "Content-Length: "+strconv.Itoa(len(body))+"\r\n\r\n"+string(body)); err != nil {
		p.t.Fatal(err)
	}
}

// call sends one request and returns its result.
func (p *lspPeer) call(method string, params any) json.RawMessage {
	p.t.Helper()
	p.id++
	p.send(map[string]any{"jsonrpc": "2.0", "id": p.id, "method": method, "params": params})
	frame := p.answer(method)
	if frame.Error != nil {
		p.t.Fatalf("%s: %s", method, frame.Error)
	}
	return frame.Result
}

// answer waits for the response to the last request, passing over
// notifications.
func (p *lspPeer) answer(method string) lspFrame {
	p.t.Helper()
	deadline := time.After(time.Minute)
	for {
		select {
		case frame, open := <-p.frames:
			if !open || p.answers(frame) {
				return p.opened(method, frame, open)
			}
		case <-deadline:
			p.t.Fatalf("%s: no answer", method)
		}
	}
}

func (p *lspPeer) answers(frame lspFrame) bool {
	return frame.Method == "" && frame.ID != nil && *frame.ID == p.id
}

func (p *lspPeer) opened(method string, frame lspFrame, open bool) lspFrame {
	p.t.Helper()
	if !open {
		p.t.Fatalf("%s: the server closed its output", method)
	}
	return frame
}

func startLSPPeer(t *testing.T, root string) *lspPeer {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	server := lsp.New(&lsp.Config{Version: "1.2.3", Roots: []string{root}, NoWatch: true, ReadOnly: true})
	go func() {
		err := server.ServeInterruptible(ctx, inR, outW)
		done <- errors.Join(err, outW.Close())
	}()
	frames := make(chan lspFrame, 256)
	go drainLSP(outR, frames)
	t.Cleanup(func() {
		cancel()
		if err := inW.Close(); err != nil {
			t.Error(err)
		}
		for range frames {
		}
		if err := <-done; err != nil {
			t.Log(err)
		}
	})
	return &lspPeer{t: t, in: inW, frames: frames}
}

// lspList runs one list command and holds its answer to the published
// profile.
func lspList(t *testing.T, doc map[string]any, peer *lspPeer, name string, arguments ...any) map[string]any {
	t.Helper()
	raw := peer.call("workspace/executeCommand", map[string]any{"command": name, "arguments": arguments})
	envelope, ok := decodeWire(t, raw).(map[string]any)
	if !ok {
		t.Fatalf("%s: %s", name, raw)
	}
	validateWire(t, doc, "$", doc, envelope)
	data, ok := envelope["data"].(map[string]any)
	if !ok {
		t.Fatalf("%s: no data in %s", name, raw)
	}
	validateDataProfile(t, doc, "lsp", data)
	return data
}

// oneOf is the only element of a list member.
func oneOf(t *testing.T, data map[string]any, key string) map[string]any {
	t.Helper()
	list, ok := data[key].([]any)
	if !ok || len(list) != 1 {
		t.Fatalf("%s = %v; want one element", key, data[key])
	}
	element, ok := list[0].(map[string]any)
	if !ok {
		t.Fatalf("%s[0] = %v", key, list[0])
	}
	return element
}

// TestRuntimeLSPListEnvelopesValidate runs the three list commands through a
// real session.
func TestRuntimeLSPListEnvelopesValidate(t *testing.T) {
	doc := loadSchemaDocument(t, "envelope.schema.json")
	root, _ := serveConformanceLayer(t)
	writeFixture(t, root+"/.verdict/state/4232/threads.json",
		`{"schema_version":"1","provider":"github","pr":4232,"head_sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",`+
			`"fetched_at":"2026-01-01T00:00:00Z","threads":[{"id":"T_1","path":"a.go","line":1,"start_line":null,`+
			`"side":"RIGHT","resolved":false,"outdated":false,"url":null,"author":"ana","author_kind":"human",`+
			`"finding_sig":null,"kind":"review-comment","comments":[]}]}`)
	peer := startLSPPeer(t, root)
	peer.call("initialize", map[string]any{"capabilities": map[string]any{}})
	peer.send(map[string]any{"jsonrpc": "2.0", "method": "initialized", "params": map[string]any{}})

	row := oneOf(t, lspList(t, doc, peer, lsp.CommandBundles), "rows")
	argument := map[string]any{"root": row["root"], "bundle": "4232"}
	oneOf(t, lspList(t, doc, peer, lsp.CommandFindings, argument), "files")
	oneOf(t, lspList(t, doc, peer, lsp.CommandThreads, argument), "threads")
}
