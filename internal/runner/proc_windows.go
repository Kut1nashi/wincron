//go:build windows

package runner

import (
	"fmt"
	"os/exec"
	"runtime"
	"syscall"
	"unsafe"
)

const (
	createNoWindow            uint32 = 0x08000000
	createNewProcessGroup     uint32 = 0x00000200
	processSetQuota           uint32 = 0x0100
	processTerminate          uint32 = 0x0001
	jobObjectExtendedLimitInf uint32 = 9
	jobObjectLimitKillOnClose uint32 = 0x00002000
)

var (
	kernel32                 = syscall.NewLazyDLL("kernel32.dll")
	procCreateJobObjectW     = kernel32.NewProc("CreateJobObjectW")
	procSetInformationJobObj = kernel32.NewProc("SetInformationJobObject")
	procAssignProcessToJob   = kernel32.NewProc("AssignProcessToJobObject")
	procTerminateJobObject   = kernel32.NewProc("TerminateJobObject")
	procOpenProcess          = kernel32.NewProc("OpenProcess")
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

type procTreeHandle struct {
	job syscall.Handle
}

// ConfigureHiddenCmd applies CREATE_NO_WINDOW and HideWindow to any Windows exec.Cmd.
func ConfigureHiddenCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: createNoWindow | createNewProcessGroup,
		HideWindow:    true,
	}
}

func configureHiddenProc(cmd *exec.Cmd) {
	ConfigureHiddenCmd(cmd)
}

func attachProcessTree(cmd *exec.Cmd) (*procTreeHandle, error) {
	if cmd.Process == nil {
		return nil, fmt.Errorf("process not started")
	}

	jobRaw, _, err := procCreateJobObjectW.Call(0, 0)
	if jobRaw == 0 {
		return nil, fmt.Errorf("CreateJobObjectW: %w", err)
	}
	job := syscall.Handle(jobRaw)

	var info jobObjectExtendedLimitInfo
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
		return nil, fmt.Errorf("SetInformationJobObject: %w", err)
	}

	hProc, _, err := procOpenProcess.Call(
		uintptr(processSetQuota|processTerminate),
		0,
		uintptr(cmd.Process.Pid),
	)
	if hProc == 0 {
		_ = syscall.CloseHandle(job)
		return nil, fmt.Errorf("OpenProcess(%d): %w", cmd.Process.Pid, err)
	}
	defer syscall.CloseHandle(syscall.Handle(hProc))

	ok, _, err = procAssignProcessToJob.Call(uintptr(job), hProc)
	if ok == 0 {
		_ = syscall.CloseHandle(job)
		return nil, fmt.Errorf("AssignProcessToJobObject: %w", err)
	}

	return &procTreeHandle{job: job}, nil
}

func (p *procTreeHandle) Terminate() error {
	if p == nil || p.job == 0 {
		return nil
	}
	ok, _, err := procTerminateJobObject.Call(uintptr(p.job), TimeoutExitCode)
	if ok == 0 {
		return err
	}
	return nil
}

func (p *procTreeHandle) Close() error {
	if p == nil || p.job == 0 {
		return nil
	}
	err := syscall.CloseHandle(p.job)
	p.job = 0
	return err
}
