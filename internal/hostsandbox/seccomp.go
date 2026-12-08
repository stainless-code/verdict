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
// mount or not. And memory a launch keeps outside its processes' resident pages
// (an anonymous file, a shared segment, a tmpfs of its own) is memory no cap on
// those processes counts. [SeccompFilter] refuses the calls that make either.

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

// seccompABI is one architecture's audit identifier and call numbers.
type seccompABI struct {
	// refused are the calls with no use here whatever their arguments: System V
	// shared memory, queues and semaphores, which outlive the process that made
	// them, vmsplice, whose pages a pipe keeps once they are unmapped, the calls
	// that mount or change namespaces, bpf's maps, and the kernel keyrings,
	// which hold logins no mount can hide.
	refused                                            []uint32
	arch, socket, socketpair, mmap, clone, memfdCreate uint32
}

// seccompABIs are the architectures verdict releases for Linux.
var seccompABIs = map[string]seccompABI{
	"amd64": {
		arch: 0xc000003e, socket: 41, socketpair: 53, mmap: 9, clone: 56, memfdCreate: 319,
		refused: []uint32{
			29, 30, 31, 67, // shmget, shmat, shmctl, shmdt
			68, 69, 70, 71, // msgget, msgsnd, msgrcv, msgctl
			64, 65, 66, 220, // semget, semop, semctl, semtimedop
			278, 272, 308, 165, 166, 155, 321, // vmsplice, unshare, setns, mount, umount2, pivot_root, bpf
			248, 249, 250, // add_key, request_key, keyctl
		},
	},
	"arm64": {
		arch: 0xc00000b7, socket: 198, socketpair: 199, mmap: 222, clone: 220, memfdCreate: 279,
		refused: []uint32{
			194, 196, 195, 197, // shmget, shmat, shmctl, shmdt
			186, 189, 188, 187, // msgget, msgsnd, msgrcv, msgctl
			190, 193, 191, 192, // semget, semop, semctl, semtimedop
			75, 97, 268, 40, 39, 41, 280, // vmsplice, unshare, setns, mount, umount2, pivot_root, bpf
			217, 218, 219, // add_key, request_key, keyctl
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

// filterProgram is the filter for abi.
func filterProgram(abi seccompABI) []instruction {
	program := []instruction{
		{code: bpfLoad, k: atArch},
		{code: bpfEqual, k: abi.arch, then: toNative},
		{code: bpfReturn, k: seccompKill},
		{label: toNative, code: bpfLoad, k: atNumber},
		{code: bpfAtLeast, k: x32Bit, then: toAbsent},
	}
	// Absent, so a caller falls back: a ring creates and connects sockets
	// without the calls below, clone3 passes its flags where no filter can read
	// them, and the other two make files that live in memory alone.
	for _, number := range []uint32{ioURingSetup, clone3, abi.memfdCreate, memfdSecret} {
		program = append(program, instruction{code: bpfEqual, k: number, then: toAbsent})
	}
	mounts := []uint32{openTree, moveMount, fsOpen, fsConfig, fsMount, fsPick, mountSetattr}
	for _, number := range slices.Concat(abi.refused, mounts) {
		program = append(program, instruction{code: bpfEqual, k: number, then: toRefuse})
	}
	return append(program,
		instruction{code: bpfEqual, k: abi.socket, then: toSocket},
		instruction{code: bpfEqual, k: abi.socketpair, then: toPair},
		instruction{code: bpfEqual, k: abi.mmap, then: toMap},
		instruction{code: bpfEqual, k: abi.clone, then: toClone},
		instruction{code: bpfReturn, k: seccompAllow},
		instruction{label: toSocket, code: bpfLoad, k: atFirst},
		instruction{code: bpfEqual, k: familyInet, then: toAllow},
		instruction{code: bpfEqual, k: familyInet6, then: toAllow},
		instruction{code: bpfEqual, k: familyNetlink, then: toAllow, otherwise: toRefuse},
		instruction{label: toPair, code: bpfLoad, k: atSecond},
		instruction{code: bpfAnd, k: typeMask},
		instruction{code: bpfEqual, k: typeStream, then: toAllow},
		instruction{code: bpfEqual, k: typeSeqpacket, then: toAllow, otherwise: toRefuse},
		// Shared anonymous memory stays allocated after its pages leave the
		// process, and huge pages are never counted as resident.
		instruction{label: toMap, code: bpfLoad, k: atFourth},
		instruction{code: bpfAnyBit, k: mapHugeTLB, then: toRefuse},
		instruction{code: bpfAnyBit, k: mapAnonymous, then: toAnon, otherwise: toAllow},
		instruction{label: toAnon, code: bpfAnyBit, k: mapSharedBit, then: toRefuse, otherwise: toAllow},
		instruction{label: toClone, code: bpfLoad, k: atFirst},
		instruction{code: bpfAnyBit, k: cloneNewUser, then: toRefuse, otherwise: toAllow},
		instruction{label: toRefuse, code: bpfReturn, k: seccompErrno | errnoEPERM},
		instruction{label: toAllow, code: bpfReturn, k: seccompAllow},
		instruction{label: toAbsent, code: bpfReturn, k: seccompErrno | errnoENOSYS},
	)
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

// SeccompFilter is a seccomp filter for bwrap's --seccomp, on an open
// descriptor the caller closes: a launch under it gets no unix socket, no
// socket of a family that reaches outside its network namespace, no shared
// memory but a file's, and no namespace or mount of its own. goarch is the
// architecture the launch runs on.
func SeccompFilter(goarch string) (*os.File, error) {
	abi, ok := seccompABIs[goarch]
	if !ok {
		return nil, jq.NewErrf("no system call filter for %s, so a launch could reach the host's unix sockets "+
			"and pass its memory limit", goarch)
	}
	read, write, err := os.Pipe()
	if err != nil {
		return nil, jq.Sealed("open the system call filter", err)
	}
	// The filter is far smaller than a pipe holds, so the write cannot block.
	_, err = write.Write(assemble(filterProgram(abi)))
	if err = errors.Join(err, write.Close()); err != nil {
		_ = read.Close()
		return nil, jq.Sealed("write the system call filter", err)
	}
	return read, nil
}
