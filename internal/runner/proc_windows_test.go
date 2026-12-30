//go:build windows

package runner

import (
	"errors"
	"fmt"
	"reflect"
	"syscall"
	"testing"
)

type fakeWinProcOps struct {
	events       []string
	failCreate   bool
	failJob      bool
	failAssign   bool
	failResume   bool
	fakeProcess  syscall.Handle
	fakeThread   syscall.Handle
	fakeJob      syscall.Handle
	closedHandle []syscall.Handle
}

func (f *fakeWinProcOps) createSuspended(exePath, cmdLine, dir string, stdinH, stdoutH, stderrH syscall.Handle) (syscall.ProcessInformation, error) {
	f.events = append(f.events, "createSuspended")
	if f.failCreate {
		return syscall.ProcessInformation{}, errors.New("simulated CreateProcessW failure")
	}
	return syscall.ProcessInformation{
		Process: f.fakeProcess,
		Thread:  f.fakeThread,
	}, nil
}

func (f *fakeWinProcOps) createJob() (syscall.Handle, error) {
	f.events = append(f.events, "createJob")
	if f.failJob {
		return 0, errors.New("simulated CreateJobObjectW failure")
	}
	return f.fakeJob, nil
}

func (f *fakeWinProcOps) assignJob(job, proc syscall.Handle) error {
	f.events = append(f.events, fmt.Sprintf("assignJob(%d,%d)", job, proc))
	if f.failAssign {
		return errors.New("simulated AssignProcessToJobObject failure")
	}
	return nil
}

func (f *fakeWinProcOps) resumeThread(thread syscall.Handle) error {
	f.events = append(f.events, fmt.Sprintf("resumeThread(%d)", thread))
	if f.failResume {
		return errors.New("simulated ResumeThread failure")
	}
	return nil
}

func (f *fakeWinProcOps) terminateProcess(proc syscall.Handle, code uint32) {
	f.events = append(f.events, fmt.Sprintf("terminateProcess(%d,%d)", proc, code))
}

func (f *fakeWinProcOps) terminateJob(job syscall.Handle, code uint32) error {
	f.events = append(f.events, fmt.Sprintf("terminateJob(%d,%d)", job, code))
	return nil
}

func (f *fakeWinProcOps) waitForProcess(proc syscall.Handle) (int, error) {
	f.events = append(f.events, fmt.Sprintf("waitForProcess(%d)", proc))
	return 0, nil
}

func (f *fakeWinProcOps) closeHandle(h syscall.Handle) error {
	f.events = append(f.events, fmt.Sprintf("closeHandle(%d)", h))
	f.closedHandle = append(f.closedHandle, h)
	return nil
}

func TestWC04StartInJobOrder(t *testing.T) {
	ops := &fakeWinProcOps{fakeProcess: 101, fakeThread: 202, fakeJob: 303}
	proc, err := startInJobWithOps(ops, "cmd.exe", "cmd.exe /C echo ok", "", 0, 0, 0)
	if err != nil {
		t.Fatalf("startInJobWithOps failed: %v", err)
	}
	want := []string{
		"createSuspended",
		"createJob",
		"assignJob(303,101)",
		"resumeThread(202)",
		"closeHandle(202)",
	}
	if !reflect.DeepEqual(ops.events, want) {
		t.Fatalf("call order = %v, want %v", ops.events, want)
	}
	if proc.job != 303 || proc.process != 101 {
		t.Fatalf("unexpected handles: job=%d process=%d", proc.job, proc.process)
	}
}

func TestWC04StartInJobFailureCleanup(t *testing.T) {
	t.Run("create-job-fails", func(t *testing.T) {
		ops := &fakeWinProcOps{fakeProcess: 101, fakeThread: 202, fakeJob: 303, failJob: true}
		proc, err := startInJobWithOps(ops, "cmd.exe", "cmd.exe", "", 0, 0, 0)
		if err == nil || proc != nil {
			t.Fatalf("expected failure and nil proc, got proc=%v err=%v", proc, err)
		}
		want := []string{
			"createSuspended",
			"createJob",
			"terminateProcess(101,1)",
			"closeHandle(202)",
			"closeHandle(101)",
		}
		if !reflect.DeepEqual(ops.events, want) {
			t.Fatalf("call order = %v, want %v", ops.events, want)
		}
	})

	t.Run("assign-job-fails", func(t *testing.T) {
		ops := &fakeWinProcOps{fakeProcess: 101, fakeThread: 202, fakeJob: 303, failAssign: true}
		proc, err := startInJobWithOps(ops, "cmd.exe", "cmd.exe", "", 0, 0, 0)
		if err == nil || proc != nil {
			t.Fatalf("expected failure and nil proc, got proc=%v err=%v", proc, err)
		}
		want := []string{
			"createSuspended",
			"createJob",
			"assignJob(303,101)",
			"terminateProcess(101,1)",
			"closeHandle(303)",
			"closeHandle(202)",
			"closeHandle(101)",
		}
		if !reflect.DeepEqual(ops.events, want) {
			t.Fatalf("call order = %v, want %v", ops.events, want)
		}
	})

	t.Run("resume-thread-fails", func(t *testing.T) {
		ops := &fakeWinProcOps{fakeProcess: 101, fakeThread: 202, fakeJob: 303, failResume: true}
		proc, err := startInJobWithOps(ops, "cmd.exe", "cmd.exe", "", 0, 0, 0)
		if err == nil || proc != nil {
			t.Fatalf("expected failure and nil proc, got proc=%v err=%v", proc, err)
		}
		want := []string{
			"createSuspended",
			"createJob",
			"assignJob(303,101)",
			"resumeThread(202)",
			"terminateProcess(101,1)",
			"closeHandle(303)",
			"closeHandle(202)",
			"closeHandle(101)",
		}
		if !reflect.DeepEqual(ops.events, want) {
			t.Fatalf("call order = %v, want %v", ops.events, want)
		}
	})
}
