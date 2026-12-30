//go:build !windows

package runner

import (
	"errors"
	"os"
	"os/exec"
)

type startedProcess struct {
	cmd *exec.Cmd
}

// ConfigureHiddenCmd is a no-op on non-Windows platforms.
func ConfigureHiddenCmd(_ *exec.Cmd) {}

func startInJob(command string, args []string, cwd string, stdoutW, stderrW *os.File) (*startedProcess, error) {
	cmd := exec.Command(command, args...)
	if cwd != "" {
		cmd.Dir = cwd
	}
	cmd.Stdout = stdoutW
	cmd.Stderr = stderrW
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &startedProcess{cmd: cmd}, nil
}

func (p *startedProcess) Wait() (int, error) {
	if p == nil || p.cmd == nil {
		return 0, nil
	}
	err := p.cmd.Wait()
	if err == nil {
		return 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), nil
	}
	return 1, err
}

func (p *startedProcess) Terminate() error {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return nil
	}
	return p.cmd.Process.Kill()
}

func (p *startedProcess) CloseJob() error { return nil }
