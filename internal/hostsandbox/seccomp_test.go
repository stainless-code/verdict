package hostsandbox

import (
	"encoding/binary"
	"errors"
	"io"
	"slices"
	"testing"
)

// decide runs the assembled filter over one system call, as the kernel would.
func decide(t *testing.T, filter []byte, call *filterCall) uint32 {
	t.Helper()
	data := map[uint32]uint32{
		atArch: call.arch, atNumber: call.number, atFirst: call.first, atSecond: call.second, atFourth: call.fourth,
	}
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
		case bpfAnyBit:
			jump(word&k != 0)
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
type filterCall struct{ arch, number, first, second, fourth, want uint32 }

// memoryCalls are each architecture's numbers for the calls that would hold
// memory no cap counts or reach a kernel keyring, as the kernel's own tables
// list them.
var memoryCalls = map[uint32]map[string]uint32{
	0xc000003e: {
		"shmget": 29, "shmat": 30, "shmctl": 31, "shmdt": 67, "msgget": 68, "msgsnd": 69, "msgrcv": 70,
		"msgctl": 71, "semget": 64, "semop": 65, "semctl": 66, "semtimedop": 220, "unshare": 272, "setns": 308,
		"mount": 165, "umount2": 166, "pivot_root": 155, "bpf": 321, "open_tree": 428, "move_mount": 429,
		"fsopen": 430, "fsconfig": 431, "fsmount": 432, "fspick": 433, "mount_setattr": 442,
		"memfd_create": 319, "memfd_secret": 447, "vmsplice": 278,
		"add_key": 248, "request_key": 249, "keyctl": 250,
	},
	0xc00000b7: {
		"shmget": 194, "shmat": 196, "shmctl": 195, "shmdt": 197, "msgget": 186, "msgsnd": 189, "msgrcv": 188,
		"msgctl": 187, "semget": 190, "semop": 193, "semctl": 191, "semtimedop": 192, "unshare": 97, "setns": 268,
		"mount": 40, "umount2": 39, "pivot_root": 41, "bpf": 280, "open_tree": 428, "move_mount": 429,
		"fsopen": 430, "fsconfig": 431, "fsmount": 432, "fspick": 433, "mount_setattr": 442,
		"memfd_create": 279, "memfd_secret": 447, "vmsplice": 75,
		"add_key": 217, "request_key": 218, "keyctl": 219,
	},
}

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

		// mmap's flags are its fourth argument.
		"a private anonymous map": {number: abi.mmap, fourth: 0x22, want: allow},
		"a shared file map":       {number: abi.mmap, fourth: 0x01, want: allow},
		"a private file map":      {number: abi.mmap, fourth: 0x02, want: allow},
		"a shared anonymous map":  {number: abi.mmap, fourth: 0x21, want: refused},
		"a validated shared map":  {number: abi.mmap, fourth: 0x23, want: refused},
		"a huge page map":         {number: abi.mmap, fourth: 0x40022, want: refused},

		"a thread":             {number: abi.clone, first: 0x3d0f00, want: allow},
		"a new user namespace": {number: abi.clone, first: 0x10000011, want: refused},
		"clone3":               {number: 435, want: absent},
	}
	for name, number := range memoryCalls[abi.arch] {
		calls[name] = filterCall{number: number, want: refused}
	}
	for _, name := range []string{"memfd_create", "memfd_secret"} {
		calls[name] = filterCall{number: memoryCalls[abi.arch][name], want: absent}
	}
	for name, call := range calls {
		call.arch = abi.arch
		calls[name] = call
	}
	calls["another architecture's"] = filterCall{arch: 0x40000003, number: read, want: kill}
	return calls
}

// assembled is the filter bwrap would read for goarch under rules.
func assembled(t *testing.T, goarch string, rules Rules) []byte {
	t.Helper()
	file, err := SeccompFilter(goarch, rules)
	if err != nil {
		t.Fatal(err)
	}
	filter, err := io.ReadAll(file)
	if err = errors.Join(err, file.Close()); err != nil {
		t.Fatal(err)
	}
	return filter
}

func TestSeccompFilter(t *testing.T) {
	t.Parallel()
	for goarch, abi := range seccompABIs {
		filter := assembled(t, goarch, Rules{CountedMemory: true})
		for name, tc := range filterCalls(abi) {
			if got := decide(t, filter, &tc); got != tc.want {
				t.Errorf("%s, %s: %#x, want %#x", goarch, name, got, tc.want)
			}
		}
	}
	if _, err := SeccompFilter("riscv64", Rules{}); err == nil {
		t.Error("an architecture with no filter got one")
	}
}

// reviewCalls are what a review or verify launch's filter answers: sockets and
// keyrings as an extension's does, and none of the memory rules, which would
// break the test suites and runtimes those launches run.
func reviewCalls(abi seccompABI, unixSockets bool) map[string]filterCall {
	const (
		allow   = 0x7fff0000
		refused = 0x00050001
	)
	calls := filterCalls(abi)
	uncounted := []string{
		"a shared anonymous map", "a validated shared map", "a huge page map", "a new user namespace",
		"clone3", "memfd_create", "memfd_secret",
	}
	for name := range memoryCalls[abi.arch] {
		if name != "add_key" && name != "request_key" && name != "keyctl" {
			uncounted = append(uncounted, name)
		}
	}
	opened := []string{}
	if unixSockets {
		opened = []string{"a unix socket", "a datagram pair"}
	}
	for _, name := range slices.Concat(uncounted, opened) {
		call := calls[name]
		call.want = allow
		calls[name] = call
	}
	// The operator's allowance is unix sockets alone.
	vsock := calls["a vsock socket"]
	vsock.want = refused
	calls["a vsock socket"] = vsock
	return calls
}

func TestSeccompFilterForReviewAndVerify(t *testing.T) {
	t.Parallel()
	for goarch, abi := range seccompABIs {
		checkReviewCalls(t, goarch, abi, false)
		checkReviewCalls(t, goarch, abi, true)
	}
}

func checkReviewCalls(t *testing.T, goarch string, abi seccompABI, unixSockets bool) {
	t.Helper()
	filter := assembled(t, goarch, Rules{UnixSockets: unixSockets})
	for name, tc := range reviewCalls(abi, unixSockets) {
		if got := decide(t, filter, &tc); got != tc.want {
			t.Errorf("%s, unix sockets %v, %s: %#x, want %#x", goarch, unixSockets, name, got, tc.want)
		}
	}
}
