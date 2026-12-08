package hostsandbox

import (
	"encoding/binary"
	"errors"
	"io"
	"testing"
)

// decide runs the assembled filter over one system call, as the kernel would.
func decide(t *testing.T, filter []byte, arch, number, first, second uint32) uint32 {
	t.Helper()
	data := map[uint32]uint32{atArch: arch, atNumber: number, atFirst: first, atSecond: second}
	var word uint32
	for i := 0; i < len(filter)/instructionBytes; i++ {
		in := filter[i*instructionBytes:]
		code, k := binary.LittleEndian.Uint16(in), binary.LittleEndian.Uint32(in[4:])
		jump := func(taken bool) {
			if taken {
				i += int(in[2])
			} else {
				i += int(in[3])
			}
		}
		switch code {
		case bpfLoad:
			word = data[k]
		case bpfEqual:
			jump(word == k)
		case bpfAtLeast:
			jump(word >= k)
		case bpfAnd:
			word &= k
		case bpfReturn:
			return k
		default:
			t.Fatalf("instruction %d has code %#x", i, code)
		}
	}
	t.Fatal("the filter ran off its end")
	return 0
}

// filterCall is one system call and what the filter must answer.
type filterCall struct{ arch, number, first, second, want uint32 }

// filterCalls are the calls of one architecture's launch.
func filterCalls(abi seccompABI) map[string]filterCall {
	const (
		allow   = 0x7fff0000
		kill    = 0x80000000
		refused = 0x00050001
		absent  = 0x00050026
		unix    = 1
		vsock   = 40
		dgram   = 2
		cloexec = 0x80000
		read    = 0
	)
	calls := map[string]filterCall{
		"another call":     {number: read, want: allow},
		"a unix socket":    {number: abi.socket, first: unix, want: refused},
		"a vsock socket":   {number: abi.socket, first: vsock, want: refused},
		"an inet socket":   {number: abi.socket, first: 2, want: allow},
		"an inet6 socket":  {number: abi.socket, first: 10, want: allow},
		"a netlink socket": {number: abi.socket, first: 16, want: allow},
		"a stream pair":    {number: abi.socketpair, first: unix, second: 1 | cloexec, want: allow},
		"a seqpacket pair": {number: abi.socketpair, first: unix, second: 5, want: allow},
		"a datagram pair":  {number: abi.socketpair, first: unix, second: dgram | cloexec, want: refused},
		"a ring":           {number: 425, want: absent},
		"an x32 socket":    {number: 0x40000000 | abi.socket, first: unix, want: absent},
	}
	for name, call := range calls {
		call.arch = abi.arch
		calls[name] = call
	}
	calls["another architecture's"] = filterCall{arch: 0x40000003, number: read, want: kill}
	return calls
}

// assembled is the filter bwrap would read for goarch.
func assembled(t *testing.T, goarch string) []byte {
	t.Helper()
	file, err := SocketFilter(goarch)
	if err != nil {
		t.Fatal(err)
	}
	filter, err := io.ReadAll(file)
	if err = errors.Join(err, file.Close()); err != nil {
		t.Fatal(err)
	}
	return filter
}

func TestSocketFilter(t *testing.T) {
	t.Parallel()
	for goarch, abi := range seccompABIs {
		filter := assembled(t, goarch)
		for name, tc := range filterCalls(abi) {
			if got := decide(t, filter, tc.arch, tc.number, tc.first, tc.second); got != tc.want {
				t.Errorf("%s, %s: %#x, want %#x", goarch, name, got, tc.want)
			}
		}
	}
	if _, err := SocketFilter("riscv64"); err == nil {
		t.Error("an architecture with no filter got one")
	}
}
