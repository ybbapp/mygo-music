//go:build !windows

package app

import (
	"os/exec"
	"syscall"
)

// startDetached starts a program of its own, which outlives the bridge and
// takes none of its input or output: those are the agent's.
func startDetached(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	if name == "open" {
		return cmd.Wait()
	}
	return cmd.Process.Release()
}
