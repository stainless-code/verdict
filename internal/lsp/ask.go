package lsp

import (
	"bytes"
	"context"
	"encoding/json"
	"strconv"
	"strings"
)

// askedPrefix marks the ids of this server's own requests, so a reply is never
// mistaken for a malformed request, even one that arrives after its wait ended.
const askedPrefix = "verdict-"

// rpcReply is the client's answer to a request this server sent.
type rpcReply struct {
	Error  *rpcError       `json:"error"`
	Result json.RawMessage `json:"result"`
}

// ask sends one server-to-client request and waits for the reply. The caller
// runs on its own goroutine: the read loop is what delivers the answer.
func (s *Server) ask(ctx context.Context, method string, params any) (rpcReply, error) {
	s.callMu.Lock()
	s.askedSeq++
	id := askedPrefix + strconv.Itoa(s.askedSeq)
	wait := make(chan rpcReply, 1)
	s.asked[id] = wait
	s.callMu.Unlock()
	defer func() {
		s.callMu.Lock()
		delete(s.asked, id)
		s.callMu.Unlock()
	}()
	s.writeMessage(rpcRequest{JSONRPC: jsonRPCVersion, ID: id, Method: method, Params: params})
	select {
	case reply := <-wait:
		return reply, nil
	case <-ctx.Done():
		return rpcReply{}, &ioError{op: method, err: ctx.Err()}
	}
}

// deliverReply hands a client's response to the request waiting for it, and
// reports whether the body was one.
func (s *Server) deliverReply(body []byte) bool {
	var wire struct {
		Method string `json:"method"`
		ID     string `json:"id"`
		rpcReply
	}
	trimmed := bytes.TrimSpace(body)
	if json.Unmarshal(trimmed, &wire) != nil || wire.Method != "" || !strings.HasPrefix(wire.ID, askedPrefix) {
		return false
	}
	s.callMu.Lock()
	wait := s.asked[wire.ID]
	delete(s.asked, wire.ID)
	s.callMu.Unlock()
	if wait != nil {
		wait <- wire.rpcReply
	}
	return true
}
