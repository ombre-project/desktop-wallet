package guard

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
)

const kernelAsks = true // see bond

// bond has the kernel ask a program to stop when the guard is gone: nobody else could, if the guard and the first process
// are killed together.
//
// It is a pipe that nobody writes to. One end is the program's, the other one the guard's. The kernel closes that one when
// the guard has ended, however it ended, and then sends the program the signal that is set up for news at its own end
// (fcntl(2), O_ASYNC).
//
// A browser may not keep a file open that it does not know. It gets a signal for the death of its parent (prctl(2),
// PR_SET_PDEATHSIG), which has a flaw: while the guard's threads end, one after another, it can come several times. A
// program with a port must be asked only once (see finish).
type bond struct {
	theirs, ours *os.File // nil for a browser
	released     sync.Once
}

const (
	setOwner  = 8  // F_SETOWN: who gets the signal
	setSignal = 10 // F_SETSIG: which one
)

// bind gives a program a process group of its own, for sweep, and prepares its bond.
func bind(cmd *exec.Cmd, once bool) (*bond, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if !once {
		cmd.SysProcAttr.Pdeathsig = syscall.SIGTERM
		return &bond{}, nil
	}
	theirs, ours, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd.ExtraFiles = append(cmd.ExtraFiles, theirs)
	return &bond{theirs: theirs, ours: ours}, nil
}

// hold makes the bond, with a program that has started.
func (b *bond) hold(p *os.Process) {
	if b.theirs != nil {
		b.set(setSignal, int(syscall.SIGTERM))
		b.set(setOwner, p.Pid)
		b.set(syscall.F_SETFL, syscall.O_ASYNC)
	}
}

// release undoes it, for a program that has been asked already, or has ended.
func (b *bond) release() {
	if b.theirs != nil {
		b.released.Do(func() {
			b.set(syscall.F_SETFL, 0)
			_ = b.theirs.Close()
			_ = b.ours.Close()
		})
	}
}

func (b *bond) set(what, value int) {
	_, _, _ = syscall.Syscall(syscall.SYS_FCNTL, b.theirs.Fd(), uintptr(what), uintptr(value))
}

// sweep waits until a program has ended, and kills what it leaves behind in its process group: a browser that was killed
// can leave helpers. The group's number is safe to use because the program is collected (by wait) only afterwards.
func sweep(pid int, wait func() error) {
	const byPid, exited, keepIt = 1, 0x4, 0x1000000 // P_PID, WEXITED, WNOWAIT
	for {
		_, _, err := syscall.Syscall6(syscall.SYS_WAITID, byPid, uintptr(pid), 0, exited|keepIt, 0, 0)
		if err != syscall.EINTR {
			break
		}
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	_ = wait()
}

// runs says whether a process has not ended yet; one that nobody has collected has.
func runs(pid int) bool {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	_, state, found := strings.Cut(string(stat), ") ")
	return err == nil && found && !strings.HasPrefix(state, "Z")
}
