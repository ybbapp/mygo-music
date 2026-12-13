//go:build windows

package app

import (
	"os/exec"
	"syscall"
)

// startDetached starts a program of its own, which outlives the bridge and
// takes none of its input or output: those are the agent's.
func startDetached(name string, args ...string) error {
	const detachedProcess = 0x00000008
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: detachedProcess | syscall.CREATE_NEW_PROCESS_GROUP, HideWindow: false}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
