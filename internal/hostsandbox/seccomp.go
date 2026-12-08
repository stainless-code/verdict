package hostsandbox

import (
	"encoding/binary"
	"errors"
	"os"
	"slices"

	"github.com/stainless-code/verdict/internal/jq"
)

// A new network namespace holds no connection to a unix socket that has a path:
// a daemon's socket in any directory the launch can see still answers, read-only
// mount or not. A kernel keyring holds logins no mount can hide. And memory a
// launch keeps outside its processes' resident pages (an anonymous file, a
// shared segment, a tmpfs of its own) is memory no cap on those processes
// counts. [SeccompFilter] refuses the calls that make each.

// Classic BPF, as the kernel's seccomp reads it.
const (
	bpfLoad    = 0x20 // load a word of the call's data
	bpfEqual   = 0x15 // jump when equal to k
	bpfAtLeast = 0x35 // jump when at least k
	bpfAnyBit  = 0x45 // jump when a bit of k is set
	bpfAnd     = 0x54 // keep the bits of k
	bpfReturn  = 0x06

	seccompAllow = 0x7fff0000
	seccompKill  = 0x80000000
	seccompErrno = 0x00050000
	errnoEPERM   = 1
	errnoENOSYS  = 38

	// The offsets of the call's number, ABI and first, second and fourth
	// arguments.
	atNumber = 0
	atArch   = 4
	atFirst  = 16
	atSecond = 24
	atFourth = 40

	// The socket families an empty network namespace already confines, and the
	// pair types whose ends cannot be pointed elsewhere.
	familyUnix    = 1
	familyInet    = 2
	familyInet6   = 10
	familyNetlink = 16
	typeMask      = 0xf
	typeStream    = 1
	typeSeqpacket = 5

	// mmap's flags. MAP_SHARED and MAP_SHARED_VALIDATE both hold the shared
	// bit, which MAP_PRIVATE does not.
	mapSharedBit = 0x01
	mapAnonymous = 0x20
	mapHugeTLB   = 0x40000

	// cloneNewUser makes a user namespace, whose first process may mount a
	// memory filesystem of any size.
	cloneNewUser = 0x10000000

	// The calls numbered alike on every architecture.
	openTree     = 428
	moveMount    = 429
	fsOpen       = 430
	fsConfig     = 431
	fsMount      = 432
	fsPick       = 433
	ioURingSetup = 425
	clone3       = 435
	mountSetattr = 442
	memfdSecret  = 447
	// x32Bit marks the x32 calls of an x86-64 kernel, numbered apart.
	x32Bit = 0x40000000

	instructionBytes = 8
)

// The places the filter's jumps go.
const (
	toNative = "native"
	toSocket = "socket"
	toPair   = "pair"
	toMap    = "map"
	toAnon   = "anon"
	toClone  = "clone"
	toRefuse = "refuse"
	toAllow  = "allow"
	toAbsent = "absent"
)

// Rules is what one launch may do. The zero value is a review or verify
// launch: no unix socket, no other socket that leaves its network namespace,
// and no kernel keyring.
type Rules struct {
	// UnixSockets is the operator's allowance: the launch makes unix sockets,
	// and so reaches every one in its view.
	UnixSockets bool
	// CountedMemory also refuses memory no cap on the launch's processes
	// counts, and the namespaces and mounts that would make some: what a
	// process extension runs under.
	CountedMemory bool
}

// seccompABI is one architecture's audit identifier and call numbers.
type seccompABI struct {
	// keyrings are the kernel keyring calls.
	keyrings []uint32
	// uncounted are the calls with no use under [Rules.CountedMemory] whatever
	// their arguments: System V shared memory, queues and semaphores, which
	// outlive the process that made them, vmsplice, whose pages a pipe keeps
	// once they are unmapped, the calls that mount or change namespaces, and
	// bpf's maps.
	uncounted                                          []uint32
	arch, socket, socketpair, mmap, clone, memfdCreate uint32
}

// seccompABIs are the architectures verdict releases for Linux.
var seccompABIs = map[string]seccompABI{
	"amd64": {
		arch: 0xc000003e, socket: 41, socketpair: 53, mmap: 9, clone: 56, memfdCreate: 319,
		keyrings: []uint32{248, 249, 250}, // add_key, request_key, keyctl
		uncounted: []uint32{
			29, 30, 31, 67, // shmget, shmat, shmctl, shmdt
			68, 69, 70, 71, // msgget, msgsnd, msgrcv, msgctl
			64, 65, 66, 220, // semget, semop, semctl, semtimedop
			278, 272, 308, 165, 166, 155, 321, // vmsplice, unshare, setns, mount, umount2, pivot_root, bpf
		},
	},
	"arm64": {
		arch: 0xc00000b7, socket: 198, socketpair: 199, mmap: 222, clone: 220, memfdCreate: 279,
		keyrings: []uint32{217, 218, 219}, // add_key, request_key, keyctl
		uncounted: []uint32{
			194, 196, 195, 197, // shmget, shmat, shmctl, shmdt
			186, 189, 188, 187, // msgget, msgsnd, msgrcv, msgctl
			190, 193, 191, 192, // semget, semop, semctl, semtimedop
			75, 97, 268, 40, 39, 41, 280, // vmsplice, unshare, setns, mount, umount2, pivot_root, bpf
		},
	},
}

// instruction is one BPF instruction; then and otherwise name where a jump
// goes, "" for the next one, and label names this one.
type instruction struct {
	label, then, otherwise string
	code                   uint16
	k                      uint32
}

// filterProgram is the filter for abi under rules.
func filterProgram(abi seccompABI, rules Rules) []instruction {
	program := []instruction{
		{code: bpfLoad, k: atArch},
		{code: bpfEqual, k: abi.arch, then: toNative},
		{code: bpfReturn, k: seccompKill},
		{label: toNative, code: bpfLoad, k: atNumber},
		{code: bpfAtLeast, k: x32Bit, then: toAbsent},
	}
	// Absent, so a caller falls back. A ring creates and connects sockets
	// without the calls below.
	absent, refused := []uint32{ioURingSetup}, abi.keyrings
	checked := []instruction{{code: bpfEqual, k: abi.socket, then: toSocket}}
	if !rules.UnixSockets {
		checked = append(checked, instruction{code: bpfEqual, k: abi.socketpair, then: toPair})
	}
	if rules.CountedMemory {
		// clone3 passes its flags where no filter can read them, and the other
		// two make files that live in memory alone.
		absent = append(absent, clone3, abi.memfdCreate, memfdSecret)
		mounts := []uint32{openTree, moveMount, fsOpen, fsConfig, fsMount, fsPick, mountSetattr}
		refused = slices.Concat(refused, abi.uncounted, mounts)
		checked = append(checked,
			instruction{code: bpfEqual, k: abi.mmap, then: toMap},
			instruction{code: bpfEqual, k: abi.clone, then: toClone})
	}
	for _, number := range absent {
		program = append(program, instruction{code: bpfEqual, k: number, then: toAbsent})
	}
	for _, number := range refused {
		program = append(program, instruction{code: bpfEqual, k: number, then: toRefuse})
	}
	program = append(append(program, checked...), instruction{code: bpfReturn, k: seccompAllow})
	program = append(program, socketRules(rules)...)
	if rules.CountedMemory {
		program = append(program, memoryRules()...)
	}
	return append(program,
		instruction{label: toRefuse, code: bpfReturn, k: seccompErrno | errnoEPERM},
		instruction{label: toAllow, code: bpfReturn, k: seccompAllow},
		instruction{label: toAbsent, code: bpfReturn, k: seccompErrno | errnoENOSYS},
	)
}

// socketRules judge socket by its family and, without unix sockets,
// socketpair by its type.
func socketRules(rules Rules) []instruction {
	families := []uint32{familyInet, familyInet6, familyNetlink}
	if rules.UnixSockets {
		families = append(families, familyUnix)
	}
	program := []instruction{{label: toSocket, code: bpfLoad, k: atFirst}}
	for _, family := range families {
		program = append(program, instruction{code: bpfEqual, k: family, then: toAllow})
	}
	program[len(program)-1].otherwise = toRefuse
	if rules.UnixSockets {
		return program
	}
	return append(program,
		instruction{label: toPair, code: bpfLoad, k: atSecond},
		instruction{code: bpfAnd, k: typeMask},
		instruction{code: bpfEqual, k: typeStream, then: toAllow},
		instruction{code: bpfEqual, k: typeSeqpacket, then: toAllow, otherwise: toRefuse},
	)
}

// memoryRules judge mmap and clone by their flags. Shared anonymous memory
// stays allocated after its pages leave the process, and huge pages are never
// counted as resident.
func memoryRules() []instruction {
	return []instruction{
		{label: toMap, code: bpfLoad, k: atFourth},
		{code: bpfAnyBit, k: mapHugeTLB, then: toRefuse},
		{code: bpfAnyBit, k: mapAnonymous, then: toAnon, otherwise: toAllow},
		{label: toAnon, code: bpfAnyBit, k: mapSharedBit, then: toRefuse, otherwise: toAllow},
		{label: toClone, code: bpfLoad, k: atFirst},
		{code: bpfAnyBit, k: cloneNewUser, then: toRefuse, otherwise: toAllow},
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

// SeccompFilter is the filter for bwrap's --seccomp under rules, on an open
// descriptor the caller closes; goarch is the architecture the launch runs on.
// [NewGate] adds it to every launch it holds.
func SeccompFilter(goarch string, rules Rules) (*os.File, error) {
	abi, ok := seccompABIs[goarch]
	if !ok {
		return nil, jq.NewErrf("no system call filter for %s, so a launch could reach the host's unix sockets "+
			"and kernel keyrings", goarch)
	}
	read, write, err := os.Pipe()
	if err != nil {
		return nil, jq.Sealed("open the system call filter", err)
	}
	// The filter is far smaller than a pipe holds, so the write cannot block.
	_, err = write.Write(assemble(filterProgram(abi, rules)))
	if err = errors.Join(err, write.Close()); err != nil {
		_ = read.Close()
		return nil, jq.Sealed("write the system call filter", err)
	}
	return read, nil
}
