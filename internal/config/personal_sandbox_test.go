package config

import (
	"strconv"
	"strings"
	"testing"
)

// TestPersonalSandboxLoopbackPorts pins the review sandbox allowance shape:
// every listed port reads back in order, and an absent section lists nothing.
func TestPersonalSandboxLoopbackPorts(t *testing.T) {
	got, ref := ParsePersonal([]byte(`{"sandbox":{"loopback_ports":[11434,1234]}}`))
	if ref != nil {
		t.Fatalf("ParsePersonal: %v", ref)
	}
	if len(got.Sandbox.LoopbackPorts) != 2 ||
		got.Sandbox.LoopbackPorts[0] != 11434 || got.Sandbox.LoopbackPorts[1] != 1234 {
		t.Errorf("loopback ports = %v, want [11434 1234] in order", got.Sandbox.LoopbackPorts)
	}
	absent, ref := ParsePersonal([]byte(`{}`))
	if ref != nil {
		t.Fatalf("ParsePersonal: %v", ref)
	}
	if len(absent.Sandbox.LoopbackPorts) != 0 {
		t.Errorf("loopback ports = %v, want none without the section", absent.Sandbox.LoopbackPorts)
	}
}

// TestPersonalSandboxUnixSockets: each verb's allowance is its own, and
// neither is on unless written.
func TestPersonalSandboxUnixSockets(t *testing.T) {
	for give, want := range map[string][2]bool{
		`{}`:             {},
		`{"sandbox":{}}`: {},
		`{"sandbox":{"review_unix_sockets":true}}`: {true, false},
		`{"sandbox":{"verify_unix_sockets":true}}`: {false, true},
	} {
		got, ref := ParsePersonal([]byte(give))
		if ref != nil {
			t.Fatalf("ParsePersonal(%s): %v", give, ref)
		}
		if have := [2]bool{got.Sandbox.ReviewUnixSockets, got.Sandbox.VerifyUnixSockets}; have != want {
			t.Errorf("%s: review, verify = %v, want %v", give, have, want)
		}
	}
}

// cappedPorts renders a loopback_ports list of n distinct ports.
func cappedPorts(n int) string {
	ports := make([]string, 0, n)
	for i := range n {
		ports = append(ports, strconv.Itoa(1000+i))
	}
	return `{"sandbox":{"loopback_ports":[` + strings.Join(ports, ",") + `]}}`
}

// TestPersonalSandboxAcceptsAListAtTheCap pins the cap as inclusive: the
// refusal table only proves one entry past it.
func TestPersonalSandboxAcceptsAListAtTheCap(t *testing.T) {
	got, ref := ParsePersonal([]byte(cappedPorts(64)))
	if ref != nil {
		t.Fatalf("ParsePersonal: %v", ref)
	}
	if len(got.Sandbox.LoopbackPorts) != 64 {
		t.Errorf("loopback ports = %d entries, want 64", len(got.Sandbox.LoopbackPorts))
	}
}

// TestPersonalSandboxRefusals proves the allowance fails closed: a value that
// is not a port refuses bad-settings naming the key, so a typo narrows the
// allowance instead of widening it.
func TestPersonalSandboxRefusals(t *testing.T) {
	tests := []struct {
		name string
		give string
		want string
		code string
	}{
		{
			name: "a string port", give: `{"sandbox":{"loopback_ports":["11434"]}}`,
			want: "$.sandbox.loopback_ports[0]: want an integer, got string",
		},
		{
			name: "a fractional port", give: `{"sandbox":{"loopback_ports":[11434.5]}}`,
			want: "$.sandbox.loopback_ports[0]: want an integer, got 11434.5",
		},
		{
			name: "port zero", give: `{"sandbox":{"loopback_ports":[0]}}`,
			want: "$.sandbox.loopback_ports[0]: want an integer from 1 to 65535",
		},
		{
			name: "a port past the range", give: `{"sandbox":{"loopback_ports":[1234,65536]}}`,
			want: "$.sandbox.loopback_ports[1]: want an integer from 1 to 65535",
		},
		{
			name: "a negative port", give: `{"sandbox":{"loopback_ports":[-1]}}`,
			want: "$.sandbox.loopback_ports[0]: want an integer from 1 to 65535",
		},
		{
			name: "not an array", give: `{"sandbox":{"loopback_ports":11434}}`,
			want: "$.sandbox.loopback_ports: want an array, got number",
		},
		{
			name: "not an object", give: `{"sandbox":11434}`,
			want: "$.sandbox: want an object, got number",
		},
		// A nested unknown key keeps the typed sections' bad-config family, as
		// spend and privacy do.
		{
			name: "a misspelled key", give: `{"sandbox":{"loopback_port":[11434]}}`,
			want: "$.sandbox.loopback_port: unknown field", code: CodeBadConfig,
		},
		{
			name: "a quoted allowance", give: `{"sandbox":{"verify_unix_sockets":"true"}}`,
			want: "$.sandbox.verify_unix_sockets: want a boolean, got string",
		},
		{
			name: "a numbered allowance", give: `{"sandbox":{"review_unix_sockets":1}}`,
			want: "$.sandbox.review_unix_sockets: want a boolean, got number",
		},
		{
			name: "a list past the cap", give: cappedPorts(65),
			want: "$.sandbox.loopback_ports: 65 entries, over the cap of 64",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code := tc.code
			if code == "" {
				code = CodeBadSettings
			}
			checkPersonalRefusal(t, tc.give, code, tc.want)
		})
	}
}
