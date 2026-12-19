//go:build windows

package update

import (
	"os/exec"
	"syscall"
)

// createNewProcessGroup detaches the child from the parent console group.
const createNewProcessGroup = 0x00000200

// detachProcess lets the relaunched GUI app outlive the current process.
func detachProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNewProcessGroup}
}
