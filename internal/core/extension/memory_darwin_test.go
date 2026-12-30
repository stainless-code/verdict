package extensioncore_test

import (
	"os"
	"strconv"
	"syscall"
	"testing"
)

// segment makes a System V segment outside any sandbox, removes it when the
// test ends, and returns its key. macOS keeps a segment until it is removed
// and has few of them.
func segment(t *testing.T) int {
	t.Helper()
	const createNew = 0o3600
	key := 0x76640000 | os.Getpid()&0xffff
	id, _, errno := syscall.Syscall(syscall.SYS_SHMGET, uintptr(key), 4096, createNew)
	if errno != 0 {
		t.Fatalf("shmget: %v", errno)
	}
	t.Cleanup(func() {
		if _, _, errno := syscall.Syscall(syscall.SYS_SHMCTL, id, 0, 0); errno != 0 {
			t.Errorf("remove the segment %d: %v", id, errno)
		}
	})
	return key
}

func TestSharedMemoryIsRefusedOnMacOS(t *testing.T) {
	python := requirePython(t, "darwin")
	name := "/vd-probe-" + strconv.Itoa(os.Getpid())
	answers(t, python, []asks{
		{name: "POSIX segment", want: "Operation not permitted", script: attempt(
			"    f = check(libc.shm_open(b\"" + name + "\", 0x202, 0o600))\n" +
				"    libc.shm_unlink(b\"" + name + "\")\n")},
		{name: "System V segment", want: "Operation not permitted", script: attempt(
			"    libc.shmat.restype = ctypes.c_void_p\n" +
				"    s = check(libc.shmget(" + strconv.Itoa(segment(t)) + ", ctypes.c_size_t(4096), 0o600))\n" +
				"    if libc.shmat(s, None, 0) == ctypes.c_void_p(-1).value:\n" +
				"        check(-1)\n")},
		{name: "Mach memory entry", want: "refused", script: attempt(
			"    task = ctypes.c_uint32.in_dll(libc, \"mach_task_self_\")\n" +
				"    at, size, entry = ctypes.c_uint64(0), ctypes.c_uint64(65536), ctypes.c_uint32(0)\n" +
				"    if libc.mach_vm_allocate(task, ctypes.byref(at), size, 1):\n" +
				"        raise MemoryError(\"nothing to share\")\n" +
				"    if libc.mach_make_memory_entry_64(task, ctypes.byref(size), at, 3, ctypes.byref(entry), 0):\n" +
				"        raise PermissionError(\"refused\")\n")},
	})
}
