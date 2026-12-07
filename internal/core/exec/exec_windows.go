//go:build windows

package exec

import (
	"errors"
	"fmt"
	"os"
	osexec "os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/stainless-code/verdict/internal/core"
)

const (
	// createSuspended is CREATE_SUSPENDED: the primary thread starts
	// suspended and runs no user-mode code until it is resumed.
	createSuspended = 0x00000004
	// th32csSnapThread is TH32CS_SNAPTHREAD.
	th32csSnapThread = 0x00000004
	// threadSuspendResume is THREAD_SUSPEND_RESUME, enough for ResumeThread.
	threadSuspendResume = 0x0002
	// resumeFailed is ResumeThread's (DWORD)-1 failure return.
	resumeFailed = 0xFFFFFFFF
	// jobObjectExtendedLimitInformation is JOBOBJECTINFOCLASS 9.
	jobObjectExtendedLimitInformation = 9
	// jobObjectBasicAccountingInformation is JOBOBJECTINFOCLASS 1.
	jobObjectBasicAccountingInformation = 1
	// jobLimitKillOnJobClose terminates survivors when the last job handle
	// closes (JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE).
	jobLimitKillOnJobClose = 0x2000
	// processSetQuota is required by AssignProcessToJobObject alongside
	// PROCESS_TERMINATE.
	processSetQuota = 0x0100
	// forcedExitCode is the exit status TerminateJobObject records.
	forcedExitCode = 1
)

var (
	procCreateJobObject         = syscall.NewLazyDLL("kernel32.dll").NewProc("CreateJobObjectW")
	procSetInformationJobObject = syscall.NewLazyDLL("kernel32.dll").NewProc("SetInformationJobObject")
	procAssignProcessToJob      = syscall.NewLazyDLL("kernel32.dll").NewProc("AssignProcessToJobObject")
	procTerminateJobObject      = syscall.NewLazyDLL("kernel32.dll").NewProc("TerminateJobObject")
	procQueryInformationJob     = syscall.NewLazyDLL("kernel32.dll").NewProc("QueryInformationJobObject")
	procThread32First           = syscall.NewLazyDLL("kernel32.dll").NewProc("Thread32First")
	procThread32Next            = syscall.NewLazyDLL("kernel32.dll").NewProc("Thread32Next")
	procOpenThread              = syscall.NewLazyDLL("kernel32.dll").NewProc("OpenThread")
	procResumeThread            = syscall.NewLazyDLL("kernel32.dll").NewProc("ResumeThread")
)

// win32Call runs one Win32 proc and returns its first result word. A proc
// reports failure through that word — a NULL handle, FALSE, or (DWORD)-1 —
// and its third Call return is GetLastError, meaningful only after a failure.
// Callers read the word with win32OK, resumeOK, or a NULL-handle test.
//
// It takes handles and integers, never a pointer. A pointer converted to
// uintptr stays valid across a call only under unsafe's rule (4), which here
// rests on the //go:uintptrescapes directive of Proc.Call and LazyProc.Call:
// it covers a conversion written in their own argument list. Converted on the
// way into this wrapper, the object is not kept alive and may stay on a stack
// that moves, leaving the kernel to write through the old address. A call that
// passes a pointer goes to the proc directly; internal/archtest enforces it.
func win32Call(proc *syscall.LazyProc, args ...uintptr) uintptr {
	r, _, _ := proc.Call(args...) //nolint:errcheck // GetLastError, ruled by the result word
	return r
}

// win32OK reads a BOOL result. BOOL is a 32-bit int and the x64 ABI leaves
// the upper half of the return register undefined, so only the low 32 bits
// carry the verdict.
func win32OK(r uintptr) bool {
	return uint32(r) != 0 //nolint:gosec // G115: the 32-bit narrowing is the contract
}

// resumeOK reads ResumeThread's DWORD result: only (DWORD)-1 fails, any other
// value is the thread's previous suspend count. Reading the full word would
// call a failure with junk in the upper half a resumed thread.
func resumeOK(r uintptr) bool {
	return uint32(r) != resumeFailed //nolint:gosec // G115: the 32-bit narrowing is the contract
}

// closeHandle releases a handle whose operation has already returned its
// verdict. A failed close is not actionable: the handle is closed or leaked
// to process exit, where the job object's kill-on-close still runs.
func closeHandle(h syscall.Handle) {
	_ = syscall.CloseHandle(h) //nolint:errcheck // cleanup; the caller's outcome already rules
}

// pid32 narrows a process id to the DWORD a Win32 call takes. A Windows
// process id is a DWORD, so the int already holds a value that fits.
func pid32(pid int) uint32 {
	return uint32(pid) //nolint:gosec // G115: Windows pids are 32-bit; os keeps one in an int
}

type threadEntry struct {
	Size           uint32
	Usage          uint32
	ThreadID       uint32
	OwnerProcessID uint32
	BasePri        int32
	DeltaPri       int32
	Flags          uint32
}

type jobExtendedLimit struct {
	BasicLimit            jobBasicLimit
	IOInfo                jobIOCounters
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

// jobBasicLimit mirrors JOBOBJECT_BASIC_LIMIT_INFORMATION. The field order
// is the Win32 ABI SetInformationJobObject reads, so it cannot be reordered
// to save padding.
type jobBasicLimit struct { //nolint:govet // fieldalignment: the Win32 ABI fixes the field order
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
}

type jobIOCounters struct {
	ReadOperationCount  uint64
	WriteOperationCount uint64
	OtherOperationCount uint64
	ReadTransferCount   uint64
	WriteTransferCount  uint64
	OtherTransferCount  uint64
}

type jobAccounting struct {
	TotalUserTime             int64
	TotalKernelTime           int64
	ThisPeriodTotalUserTime   int64
	ThisPeriodTotalKernelTime int64
	TotalPageFaultCount       uint32
	TotalProcesses            uint32
	ActiveProcesses           uint32
	TotalTerminatedProcesses  uint32
}

type tree struct {
	mu        sync.Mutex
	handle    syscall.Handle
	attached  bool
	closed    bool
	suspended bool
}

var trees sync.Map

// createJobObject makes the job a launch's whole tree dies with. It is a
// seam only because a test cannot make the kernel refuse one on demand;
// nothing else may replace it.
var createJobObject = func() (syscall.Handle, error) {
	handle, _, callErr := procCreateJobObject.Call(0, 0)
	if handle == 0 {
		return 0, jobError("create a job object for the command tree", callErr)
	}
	info := jobExtendedLimit{}
	info.BasicLimit.LimitFlags = jobLimitKillOnJobClose
	ok, _, callErr := procSetInformationJobObject.Call(
		handle, jobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info),
	)
	if !win32OK(ok) {
		closeHandle(syscall.Handle(handle))
		return 0, jobError("set the job object's kill-on-close limit", callErr)
	}
	return syscall.Handle(handle), nil
}

// jobError carries GetLastError, meaningful because the call failed.
func jobError(step string, callErr error) error {
	errno, _ := errors.AsType[syscall.Errno](callErr)
	return &core.JobObjectError{Step: step, Errno: errno}
}

// setGroup refuses a launch whose job object could not be created, because
// without it a cancel has no tree to end: the taskkill fallback names the
// leader's pid, which a descendant that outlives it escapes.
func setGroup(cmd *osexec.Cmd, _ bool) error {
	handle, err := createJobObject()
	if err != nil {
		return err
	}
	tr := &tree{handle: handle, suspended: true}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= createSuspended
	trees.Store(cmd, tr)
	return nil
}

func treeFor(cmd *osexec.Cmd) *tree {
	v, ok := trees.Load(cmd)
	if !ok {
		return nil
	}
	tr, ok := v.(*tree)
	if !ok {
		return nil
	}
	return tr
}

func (tr *tree) attach(cmd *osexec.Cmd) error {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if tr.closed || tr.handle == 0 {
		return errNoJob
	}
	if tr.attached {
		return nil
	}
	if cmd.Process == nil {
		return errNoProcess
	}
	handle, err := syscall.OpenProcess(processSetQuota|syscall.PROCESS_TERMINATE, false, pid32(cmd.Process.Pid))
	if err != nil {
		return jobError("open the process for job assignment", err)
	}
	defer closeHandle(handle) // the assignment error already rules
	r, _, callErr := procAssignProcessToJob.Call(uintptr(tr.handle), uintptr(handle))
	if !win32OK(r) {
		return jobError("assign the process to the job object", callErr)
	}
	tr.attached = true
	return nil
}

func armStarted(cmd *osexec.Cmd) error {
	tr := treeFor(cmd)
	if tr == nil || !tr.suspended {
		return nil
	}
	err := tr.attach(cmd)
	if err == nil {
		err = resumeProcess(pid32(cmd.Process.Pid))
	}
	if err != nil {
		if killErr := cmd.Process.Kill(); killErr != nil && !errors.Is(killErr, os.ErrProcessDone) {
			// A failed kill leaves the suspended child alive; Wait would block
			// forever on a process that can never run.
			//nolint:wrapcheck,errorlint // the job error stays on the chain; %v seals the kill error (GO-ERRORS-03)
			return fmt.Errorf("%w; kill child process: %v", err, killErr)
		}
		_ = cmd.Wait() //nolint:errcheck // release the process handle and output copiers; the spawn error already rules
		return err
	}
	return nil
}

// resumeProcess resumes the suspended primary thread of pid. os/exec closes
// the primary thread handle CreateProcess returns, so the thread is found by
// enumerating a Toolhelp thread snapshot for pid's threads. That is the
// documented route (NtResumeProcess is not): a CREATE_SUSPENDED process has
// exactly one thread, suspend count 1, and the caller still holds the
// process handle, so the pid cannot have been recycled and ResumeThread once
// per owned thread leaves it running.
// A snapshot taken under load has missed the child's thread (STA-415), so
// the lookup is retried.
func resumeProcess(pid uint32) error {
	return resumePrimaryThread(func() ([]uint32, error) { return snapshotThreads(pid) }, resumeThread)
}

func snapshotThreads(pid uint32) ([]uint32, error) {
	snap, err := syscall.CreateToolhelp32Snapshot(th32csSnapThread, 0)
	if err != nil {
		return nil, watchdogError("snapshot verify process threads: " + err.Error())
	}
	defer closeHandle(snap) // the snapshot read already rules
	return threadsOf(snap, pid), nil
}

func threadsOf(snap syscall.Handle, pid uint32) []uint32 {
	var ids []uint32
	entry := threadEntry{Size: uint32(unsafe.Sizeof(threadEntry{}))}
	more, _, _ := procThread32First.Call( //nolint:errcheck // GetLastError, ruled by the result word
		uintptr(snap), uintptr(unsafe.Pointer(&entry)))
	for win32OK(more) {
		if entry.OwnerProcessID == pid {
			ids = append(ids, entry.ThreadID)
		}
		entry.Size = uint32(unsafe.Sizeof(entry))
		more, _, _ = procThread32Next.Call( //nolint:errcheck // GetLastError, ruled by the result word
			uintptr(snap), uintptr(unsafe.Pointer(&entry)))
	}
	return ids
}

func resumeThread(id uint32) bool {
	th := win32Call(procOpenThread, threadSuspendResume, 0, uintptr(id))
	if th == 0 {
		return false
	}
	defer closeHandle(syscall.Handle(th)) // the resume result already rules
	prev := win32Call(procResumeThread, th)
	return resumeOK(prev)
}

func (tr *tree) terminate() bool {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if tr.closed || tr.handle == 0 {
		return false
	}
	r := win32Call(procTerminateJobObject, uintptr(tr.handle), forcedExitCode)
	return win32OK(r)
}

func (tr *tree) active() bool {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if tr.closed || tr.handle == 0 {
		return false
	}
	var info jobAccounting
	r, _, _ := procQueryInformationJob.Call( //nolint:errcheck // GetLastError, ruled by the result word
		uintptr(tr.handle), jobObjectBasicAccountingInformation,
		uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info), 0,
	)
	return win32OK(r) && info.ActiveProcesses > 0
}

func killGroup(cmd *osexec.Cmd) error {
	if cmd.Process == nil {
		return errNoProcess
	}
	if tr := treeFor(cmd); tr != nil && tr.attach(cmd) == nil && tr.terminate() {
		return nil
	}
	return taskkillTree(cmd.Process.Pid)
}

// terminateGroup ends the job object at once, grace or not: a graceful stop on
// Windows needs a console control event a windowless job cannot be handed, so
// the tree is killed the way every verb's tree is.
//
// The process handle is held across the kill, so the pid the taskkill fallback
// names cannot be reused under it. Once Wait has released the handle only the
// job, which names no pid, is ended, with whatever the leader left in it.
func terminateGroup(cmd *osexec.Cmd, _ time.Duration) {
	if cmd.Process == nil {
		return
	}
	released := cmd.Process.WithHandle(func(uintptr) {
		_ = killGroup(cmd) //nolint:errcheck // the job object is already gone or unreachable
	})
	if tr := treeFor(cmd); released != nil && tr != nil {
		tr.terminate()
	}
}

// leaderExited reports whether the command's leader has exited, asked through
// the handle os holds for it, which no reused pid can answer. Wait releases
// that handle only after the exit, so a released one reads as exited.
//
// An exiting process publishes its exit code before its object signals, and
// from then on no kill changes what it exited with. Such a leader counts as
// exited, after a wait for the signal so the job has stopped counting it.
func leaderExited(p *os.Process) bool {
	exited := false
	err := p.WithHandle(func(handle uintptr) {
		var code, patience uint32
		if syscall.GetExitCodeProcess(syscall.Handle(handle), &code) == nil && code != exitCodeUnset {
			exited, patience = true, teardownPatience
		}
		event, waitErr := syscall.WaitForSingleObject(syscall.Handle(handle), patience)
		exited = exited || waitErr == nil && event == syscall.WAIT_OBJECT_0
	})
	return exited || err != nil
}

const (
	// exitCodeUnset is STILL_ACTIVE. A process that exits with that very value
	// is still seen once its object signals.
	exitCodeUnset = 259
	// teardownPatience bounds, in milliseconds, the wait for an exiting
	// leader's object.
	teardownPatience = 1000
)

// treeSignalable reports whether the job still holds a process. An empty job
// has no survivor to end, or to report as one.
func treeSignalable(cmd *osexec.Cmd) bool {
	tr := treeFor(cmd)
	return tr != nil && tr.active()
}

func taskkillTree(pid int) error {
	//nolint:gosec,noctx // G204: fixed argv over our own pid; noctx: the kill must outlive the expired context
	kill := osexec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid))
	kill.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if out, err := kill.CombinedOutput(); err != nil {
		//nolint:wrapcheck,errorlint // %v seals the boundary by design (GO-ERRORS-03)
		return fmt.Errorf("taskkill verify tree: %v\n%s", err, out)
	}
	return nil
}

func sweepOrphans(cmd *osexec.Cmd) bool {
	tr := treeFor(cmd)
	if tr == nil || !tr.active() {
		return false
	}
	time.Sleep(sweepGrace)
	if !tr.active() {
		return false
	}
	tr.terminate()
	return true
}

// TrimTail strips the trailing CR-LF pairs a Windows child leaves on a
// captured last line, matching unix's shell-substitution trim.
func TrimTail(s string) string {
	return strings.TrimRight(s, "\r\n")
}

func releaseTree(cmd *osexec.Cmd) {
	v, ok := trees.LoadAndDelete(cmd)
	if !ok {
		return
	}
	tr, ok := v.(*tree)
	if !ok || tr == nil {
		return
	}
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if tr.closed {
		return
	}
	tr.closed = true
	if tr.handle != 0 {
		closeHandle(tr.handle) // final kill-on-close; no recovery path
		tr.handle = 0
	}
}

func waitStatusOf(exitErr *osexec.ExitError) (waitStatus, bool) {
	if exitErr.ProcessState == nil {
		return waitStatus{}, false
	}
	return waitStatus{status: exitErr.ExitCode()}, true
}

func timeoutExitCode() (int, bool) {
	return sigkillExit, true
}

type waitStatus struct {
	signal   int
	status   int
	signaled bool
}

var errNoProcess = watchdogError("no verify process")

var errNoJob = watchdogError("no verify job object")

type watchdogError string

func (e watchdogError) Error() string { return string(e) }

const sweepGrace = 2 * time.Second

const waitDelay = 2 * time.Second
