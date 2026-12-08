package hostsandbox

import (
	"encoding/binary"
	"errors"
	"os"

	"github.com/stainless-code/verdict/internal/jq"
)

// A new network namespace holds no connection to a unix socket that has a path:
// a daemon's socket in any directory the launch can see still answers, read-only
// mount or not. [SocketFilter] refuses the socket that would connect to it.

// Classic BPF, as the kernel's seccomp reads it.
const (
	bpfLoad    = 0x20 // load a word of the call's data
	bpfEqual   = 0x15 // jump when equal to k
	bpfAtLeast = 0x35 // jump when at least k
	bpfAnd     = 0x54 // keep the bits of k
	bpfReturn  = 0x06

	seccompAllow = 0x7fff0000
	seccompKill  = 0x80000000
	seccompErrno = 0x00050000
	errnoEPERM   = 1
	errnoENOSYS  = 38

	// The offsets of the call's number, ABI and first two arguments.
	atNumber = 0
	atArch   = 4
	atFirst  = 16
	atSecond = 24

	// The socket families an empty network namespace already confines, and the
	// pair types whose ends cannot be pointed elsewhere.
	familyInet    = 2
	familyInet6   = 10
	familyNetlink = 16
	typeMask      = 0xf
	typeStream    = 1
	typeSeqpacket = 5

	ioURingSetup = 425
	// x32Bit marks the x32 calls of an x86-64 kernel, numbered apart.
	x32Bit = 0x40000000

	instructionBytes = 8
)

// The places the filter's jumps go.
const (
	toNative = "native"
	toSocket = "socket"
	toPair   = "pair"
	toRefuse = "refuse"
	toAllow  = "allow"
	toAbsent = "absent"
)

// seccompABI is one architecture's audit identifier and call numbers.
type seccompABI struct{ arch, socket, socketpair uint32 }

// seccompABIs are the architectures verdict releases for Linux.
var seccompABIs = map[string]seccompABI{
	"amd64": {arch: 0xc000003e, socket: 41, socketpair: 53},
	"arm64": {arch: 0xc00000b7, socket: 198, socketpair: 199},
}

// instruction is one BPF instruction; then and otherwise name where a jump
// goes, "" for the next one, and label names this one.
type instruction struct {
	label, then, otherwise string
	code                   uint16
	k                      uint32
}

// socketProgram is the filter for abi.
func socketProgram(abi seccompABI) []instruction {
	return []instruction{
		{code: bpfLoad, k: atArch},
		{code: bpfEqual, k: abi.arch, then: toNative},
		{code: bpfReturn, k: seccompKill},
		{label: toNative, code: bpfLoad, k: atNumber},
		{code: bpfAtLeast, k: x32Bit, then: toAbsent},
		// A ring creates and connects sockets without the calls below.
		{code: bpfEqual, k: ioURingSetup, then: toAbsent},
		{code: bpfEqual, k: abi.socket, then: toSocket},
		{code: bpfEqual, k: abi.socketpair, then: toPair},
		{code: bpfReturn, k: seccompAllow},
		{label: toSocket, code: bpfLoad, k: atFirst},
		{code: bpfEqual, k: familyInet, then: toAllow},
		{code: bpfEqual, k: familyInet6, then: toAllow},
		{code: bpfEqual, k: familyNetlink, then: toAllow, otherwise: toRefuse},
		{label: toPair, code: bpfLoad, k: atSecond},
		{code: bpfAnd, k: typeMask},
		{code: bpfEqual, k: typeStream, then: toAllow},
		{code: bpfEqual, k: typeSeqpacket, then: toAllow, otherwise: toRefuse},
		{label: toRefuse, code: bpfReturn, k: seccompErrno | errnoEPERM},
		{label: toAllow, code: bpfReturn, k: seccompAllow},
		{label: toAbsent, code: bpfReturn, k: seccompErrno | errnoENOSYS},
	}
}

// assemble encodes program, resolving each jump's label to the instructions it
// passes over.
func assemble(program []instruction) []byte {
	at := map[string]byte{}
	var next byte
	for _, in := range program {
		at[in.label] = next
		next++
	}
	out := make([]byte, 0, len(program)*instructionBytes)
	var here byte
	for _, in := range program {
		out = binary.LittleEndian.AppendUint16(out, in.code)
		out = append(out, skipped(at, here, in.then), skipped(at, here, in.otherwise))
		out = binary.LittleEndian.AppendUint32(out, in.k)
		here++
	}
	return out
}

// skipped is how far the instruction at from jumps to reach label, none for "".
func skipped(at map[string]byte, from byte, label string) byte {
	if label == "" {
		return 0
	}
	return at[label] - from - 1
}

// SocketFilter is a seccomp filter for bwrap's --seccomp, on an open
// descriptor the caller closes: a launch under it gets no unix socket, and no
// socket of a family that reaches outside its network namespace. goarch is the
// architecture the launch runs on.
func SocketFilter(goarch string) (*os.File, error) {
	abi, ok := seccompABIs[goarch]
	if !ok {
		return nil, jq.NewErrf("no socket filter for %s, so a launch could reach the host's unix sockets", goarch)
	}
	read, write, err := os.Pipe()
	if err != nil {
		return nil, jq.Sealed("open the socket filter", err)
	}
	// The filter is far smaller than a pipe holds, so the write cannot block.
	_, err = write.Write(assemble(socketProgram(abi)))
	if err = errors.Join(err, write.Close()); err != nil {
		_ = read.Close()
		return nil, jq.Sealed("write the socket filter", err)
	}
	return read, nil
}
