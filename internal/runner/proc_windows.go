//go:build windows

package runner

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

const (
	createSuspended           uint32 = 0x00000004
	createNoWindow            uint32 = 0x08000000
	createNewProcessGroup     uint32 = 0x00000200
	startfUseStdHandles       uint32 = 0x00000100
	duplicateSameAccess       uint32 = 0x00000002
	waitObject0               uint32 = 0x00000000
	winInfinite               uint32 = 0xFFFFFFFF
	jobObjectExtendedLimitInf uint32 = 9
	jobObjectLimitKillOnClose uint32 = 0x00002000
)

var (
	kernel32                 = syscall.NewLazyDLL("kernel32.dll")
	procCreateJobObjectW     = kernel32.NewProc("CreateJobObjectW")
	procSetInformationJobObj = kernel32.NewProc("SetInformationJobObject")
	procAssignProcessToJob   = kernel32.NewProc("AssignProcessToJobObject")
	procTerminateJobObject   = kernel32.NewProc("TerminateJobObject")
	procCreateProcessW       = kernel32.NewProc("CreateProcessW")
	procResumeThread         = kernel32.NewProc("ResumeThread")
	procTerminateProcess     = kernel32.NewProc("TerminateProcess")
	procDuplicateHandle      = kernel32.NewProc("DuplicateHandle")
	procGetCurrentProcess    = kernel32.NewProc("GetCurrentProcess")
	procWaitForSingleObject  = kernel32.NewProc("WaitForSingleObject")
	procGetExitCodeProcess   = kernel32.NewProc("GetExitCodeProcess")
)

type jobObjectBasicLimitInfo struct {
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

type ioCounters struct {
	ReadOperationCount  uint64
	WriteOperationCount uint64
	OtherOperationCount uint64
	ReadTransferCount   uint64
	WriteTransferCount  uint64
	OtherTransferCount  uint64
}

type jobObjectExtendedLimitInfo struct {
	BasicLimitInformation jobObjectBasicLimitInfo
	IoInfo                ioCounters
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

type startedProcess struct {
	jobMu   sync.Mutex
	job     syscall.Handle
	process syscall.Handle
	ops     winProcOps
}

type winProcOps interface {
	createSuspended(exePath, cmdLine, dir string, stdinH, stdoutH, stderrH syscall.Handle) (syscall.ProcessInformation, error)
	createJob() (syscall.Handle, error)
	assignJob(job, proc syscall.Handle) error
	resumeThread(thread syscall.Handle) error
	terminateProcess(proc syscall.Handle, code uint32)
	terminateJob(job syscall.Handle, code uint32) error
	waitForProcess(proc syscall.Handle) (int, error)
	closeHandle(h syscall.Handle) error
}

type realWinProcOps struct{}

func (realWinProcOps) createSuspended(exePath, cmdLine, dir string, stdinH, stdoutH, stderrH syscall.Handle) (syscall.ProcessInformation, error) {
	var appPtr *uint16
	var err error
	if exePath != "" {
		appPtr, err = syscall.UTF16PtrFromString(exePath)
		if err != nil {
			return syscall.ProcessInformation{}, err
		}
	}
	cmdLineUTF16, err := syscall.UTF16FromString(cmdLine)
	if err != nil {
		return syscall.ProcessInformation{}, err
	}
	var dirPtr *uint16
	if dir != "" {
		dirPtr, err = syscall.UTF16PtrFromString(dir)
		if err != nil {
			return syscall.ProcessInformation{}, err
		}
	}

	var si syscall.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Flags = startfUseStdHandles
	si.StdInput = stdinH
	si.StdOutput = stdoutH
	si.StdErr = stderrH

	var pi syscall.ProcessInformation
	flags := createNoWindow | createNewProcessGroup | createSuspended

	ok, _, callErr := procCreateProcessW.Call(
		uintptr(unsafe.Pointer(appPtr)),
		uintptr(unsafe.Pointer(&cmdLineUTF16[0])),
		0,
		0,
		1, // bInheritHandles = TRUE
		uintptr(flags),
		0, // inherit parent environment
		uintptr(unsafe.Pointer(dirPtr)),
		uintptr(unsafe.Pointer(&si)),
		uintptr(unsafe.Pointer(&pi)),
	)
	runtime.KeepAlive(appPtr)
	runtime.KeepAlive(cmdLineUTF16)
	runtime.KeepAlive(dirPtr)
	runtime.KeepAlive(&si)
	if ok == 0 {
		return syscall.ProcessInformation{}, fmt.Errorf("CreateProcessW(%q): %w", cmdLine, callErr)
	}
	return pi, nil
}

func (realWinProcOps) createJob() (syscall.Handle, error) {
	jobRaw, _, err := procCreateJobObjectW.Call(0, 0)
	if jobRaw == 0 {
		return 0, fmt.Errorf("CreateJobObjectW: %w", err)
	}
	job := syscall.Handle(jobRaw)

	var info jobObjectExtendedLimitInfo
	// Enforce strict containment: do not enable JOB_OBJECT_LIMIT_BREAKAWAY_OK so
	// grandchildren cannot escape the job object.
	info.BasicLimitInformation.LimitFlags = jobObjectLimitKillOnClose
	ok, _, err := procSetInformationJobObj.Call(
		uintptr(job),
		uintptr(jobObjectExtendedLimitInf),
		uintptr(unsafe.Pointer(&info)),
		unsafe.Sizeof(info),
	)
	runtime.KeepAlive(&info)
	if ok == 0 {
		_ = syscall.CloseHandle(job)
		return 0, fmt.Errorf("SetInformationJobObject: %w", err)
	}
	return job, nil
}

func (realWinProcOps) assignJob(job, proc syscall.Handle) error {
	ok, _, err := procAssignProcessToJob.Call(uintptr(job), uintptr(proc))
	if ok == 0 {
		return fmt.Errorf("AssignProcessToJobObject: %w", err)
	}
	return nil
}

func (realWinProcOps) resumeThread(thread syscall.Handle) error {
	r, _, err := procResumeThread.Call(uintptr(thread))
	if uint32(r) == 0xFFFFFFFF {
		return fmt.Errorf("ResumeThread: %w", err)
	}
	return nil
}

func (realWinProcOps) terminateProcess(proc syscall.Handle, code uint32) {
	_, _, _ = procTerminateProcess.Call(uintptr(proc), uintptr(code))
}

func (realWinProcOps) terminateJob(job syscall.Handle, code uint32) error {
	ok, _, err := procTerminateJobObject.Call(uintptr(job), uintptr(code))
	if ok == 0 {
		return err
	}
	return nil
}

func (realWinProcOps) waitForProcess(proc syscall.Handle) (int, error) {
	r, _, err := procWaitForSingleObject.Call(uintptr(proc), uintptr(winInfinite))
	if uint32(r) != waitObject0 {
		return 1, fmt.Errorf("WaitForSingleObject: %w", err)
	}
	var code uint32
	ok, _, err := procGetExitCodeProcess.Call(uintptr(proc), uintptr(unsafe.Pointer(&code)))
	if ok == 0 {
		return 1, fmt.Errorf("GetExitCodeProcess: %w", err)
	}
	return int(code), nil
}

func (realWinProcOps) closeHandle(h syscall.Handle) error {
	if h == 0 {
		return nil
	}
	return syscall.CloseHandle(h)
}

func duplicateInheritable(src syscall.Handle) (syscall.Handle, error) {
	curProc, _, _ := procGetCurrentProcess.Call()
	var dup syscall.Handle
	ok, _, err := procDuplicateHandle.Call(
		curProc,
		uintptr(src),
		curProc,
		uintptr(unsafe.Pointer(&dup)),
		0,
		1, // bInheritHandle = TRUE
		uintptr(duplicateSameAccess),
	)
	if ok == 0 {
		return 0, fmt.Errorf("DuplicateHandle: %w", err)
	}
	return dup, nil
}

func buildWindowsCommandLine(exePath string, args []string) string {
	parts := make([]string, 0, len(args)+1)
	parts = append(parts, syscall.EscapeArg(exePath))
	for _, a := range args {
		parts = append(parts, syscall.EscapeArg(a))
	}
	return strings.Join(parts, " ")
}

// ConfigureHiddenCmd applies CREATE_NO_WINDOW and HideWindow to any Windows exec.Cmd.
func ConfigureHiddenCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: createNoWindow | createNewProcessGroup,
		HideWindow:    true,
	}
}

// startInJob creates the child process suspended, attaches it to a kill-on-close
// Win32 Job Object, and only then resumes the primary thread. If any step fails,
// the suspended child is terminated and all handles are closed.
func startInJob(command string, args []string, cwd string, stdoutW, stderrW *os.File) (*startedProcess, error) {
	exePath, err := exec.LookPath(command)
	if err != nil {
		return nil, err
	}

	var stdinDup, stdoutDup, stderrDup syscall.Handle
	devNull, devNullErr := os.OpenFile(os.DevNull, os.O_RDONLY, 0)
	if devNullErr == nil {
		defer devNull.Close()
		stdinDup, err = duplicateInheritable(syscall.Handle(devNull.Fd()))
		if err != nil {
			return nil, err
		}
		defer syscall.CloseHandle(stdinDup)
	}

	stdoutDup, err = duplicateInheritable(syscall.Handle(stdoutW.Fd()))
	if err != nil {
		return nil, err
	}
	defer syscall.CloseHandle(stdoutDup)

	stderrDup, err = duplicateInheritable(syscall.Handle(stderrW.Fd()))
	if err != nil {
		return nil, err
	}
	defer syscall.CloseHandle(stderrDup)

	cmdLine := buildWindowsCommandLine(exePath, args)
	return startInJobWithOps(realWinProcOps{}, exePath, cmdLine, cwd, stdinDup, stdoutDup, stderrDup)
}

func startInJobWithOps(
	ops winProcOps,
	exePath, cmdLine, cwd string,
	stdinH, stdoutH, stderrH syscall.Handle,
) (*startedProcess, error) {
	pi, err := ops.createSuspended(exePath, cmdLine, cwd, stdinH, stdoutH, stderrH)
	if err != nil {
		return nil, err
	}

	job, err := ops.createJob()
	if err != nil {
		ops.terminateProcess(pi.Process, 1)
		_ = ops.closeHandle(pi.Thread)
		_ = ops.closeHandle(pi.Process)
		return nil, err
	}

	if err := ops.assignJob(job, pi.Process); err != nil {
		ops.terminateProcess(pi.Process, 1)
		_ = ops.closeHandle(job)
		_ = ops.closeHandle(pi.Thread)
		_ = ops.closeHandle(pi.Process)
		return nil, err
	}

	if err := ops.resumeThread(pi.Thread); err != nil {
		ops.terminateProcess(pi.Process, 1)
		_ = ops.closeHandle(job)
		_ = ops.closeHandle(pi.Thread)
		_ = ops.closeHandle(pi.Process)
		return nil, err
	}

	_ = ops.closeHandle(pi.Thread)

	return &startedProcess{
		job:     job,
		process: pi.Process,
		ops:     ops,
	}, nil
}

func (p *startedProcess) Wait() (int, error) {
	if p == nil || p.process == 0 {
		return 0, nil
	}
	code, err := p.ops.waitForProcess(p.process)
	_ = p.ops.closeHandle(p.process)
	p.process = 0
	return code, err
}

func (p *startedProcess) Terminate() error {
	if p == nil {
		return nil
	}
	p.jobMu.Lock()
	defer p.jobMu.Unlock()
	if p.job == 0 {
		return nil
	}
	return p.ops.terminateJob(p.job, TimeoutExitCode)
}

func (p *startedProcess) CloseJob() error {
	if p == nil {
		return nil
	}
	p.jobMu.Lock()
	j := p.job
	p.job = 0
	p.jobMu.Unlock()
	if j == 0 {
		return nil
	}
	return p.ops.closeHandle(j)
}
