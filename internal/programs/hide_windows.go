package programs

import (
	"os/exec"
	"syscall"
)

// hide keeps Windows from opening a console window for a program.
func hide(cmd *exec.Cmd) {
	const createNoWindow = 0x08000000
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}
