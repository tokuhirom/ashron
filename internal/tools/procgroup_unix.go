//go:build unix

package tools

import (
	"os/exec"
	"syscall"
)

// killProcessGroupOnCancel makes cancellation reach everything the shell
// started, not just the shell itself.
func killProcessGroupOnCancel(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
