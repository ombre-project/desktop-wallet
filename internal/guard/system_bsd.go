//go:build unix && !linux

package guard

import (
	"os"
	"os/exec"
	"syscall"
)

const kernelAsks = false

// bond does nothing here: if the guard and the first process are killed together, nobody asks the programs to stop.
type bond struct{}

// bind gives a program a process group of its own, for sweep.
func bind(cmd *exec.Cmd, _ bool) (*bond, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return &bond{}, nil
}

func (*bond) hold(*os.Process) {}
func (*bond) release()         {}

// sweep waits until a program has ended, and kills what it leaves behind in its process group.
func sweep(pid int, wait func() error) {
	_ = wait()
	_ = syscall.Kill(-pid, syscall.SIGKILL)
}

// runs says whether a process has not ended yet.
func runs(pid int) bool { return syscall.Kill(pid, 0) == nil }
