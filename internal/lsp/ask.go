package lsp

import (
	"bytes"
	"context"
	"encoding/json"
	"strconv"
	"strings"
)

const askedPrefix = "verdict-"

type rpcReply struct {
	Error  *rpcError       `json:"error"`
	Result json.RawMessage `json:"result"`
}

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
