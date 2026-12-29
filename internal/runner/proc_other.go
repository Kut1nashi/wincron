//go:build !windows

package runner

import "os/exec"

type procTreeHandle struct{}

// ConfigureHiddenCmd is a no-op on non-Windows platforms.
func ConfigureHiddenCmd(_ *exec.Cmd) {}

func configureHiddenProc(_ *exec.Cmd) {}

func attachProcessTree(_ *exec.Cmd) (*procTreeHandle, error) {
	return nil, nil
}

func (p *procTreeHandle) Terminate() error { return nil }
func (p *procTreeHandle) Close() error     { return nil }
