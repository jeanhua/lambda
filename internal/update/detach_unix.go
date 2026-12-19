//go:build !windows

package update

import (
	"os/exec"
	"syscall"
)

// detachProcess starts the relaunched app in its own session so it survives
// the current process exiting.
func detachProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
