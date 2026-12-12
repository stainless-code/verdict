package mcp

import (
	"encoding/json"
	"testing"

	verifycore "github.com/stainless-code/verdict/internal/core/verify"
)

func TestVerifySandboxArgumentDecodes(t *testing.T) {
	a, err := newArgs(json.RawMessage(`{"sandbox":true}`))
	if err != nil {
		t.Fatal(err)
	}
	req := &verifycore.Request{}
	decodeVerify(req, a)
	if err := a.done(); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !req.Sandbox {
		t.Error("req.Sandbox = false, want true")
	}
}

func TestVerifySandboxNetworkOnlyArgumentDecodes(t *testing.T) {
	a, err := newArgs(json.RawMessage(`{"sandboxNetworkOnly":true}`))
	if err != nil {
		t.Fatal(err)
	}
	req := &verifycore.Request{}
	decodeVerify(req, a)
	if err := a.done(); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if req.Sandbox || !req.SandboxNetworkOnly {
		t.Errorf("req sandbox/networkOnly = %v/%v, want false/true", req.Sandbox, req.SandboxNetworkOnly)
	}
}
