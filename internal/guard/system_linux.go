package guard

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

const kernelAsks = true // see bond

// AskOrphans has nothing to do here: the kernel has asked them.
func AskOrphans(string, map[int]bool, ...string) {}

// bond has the kernel ask a program to stop, when the guard wants that, and also when the guard is gone: nobody else could,
// if the guard and the first process are killed together. A program with a port must be asked only once (see finish). So
// it is, even if somebody kills the guard while it asks.
//
// It is a pipe that nobody writes to. One end is the program's, the other one the guard's. The guard closes that one, or
// the kernel does when the guard has ended, however it ended. Then the kernel sends the program the signal that is set up
// for news at its own end (fcntl(2), O_ASYNC).
//
// A browser may not keep a file open that it does not know. It gets a signal for the death of its parent (prctl(2),
// PR_SET_PDEATHSIG), which has a flaw: while the guard's threads end, one after another, it can come several times.
type bond struct {
	process      *os.Process
	theirs, ours *os.File // nil for a browser
	works        bool     // the kernel has agreed to all of it
}

const (
	setOwner  = 8  // F_SETOWN: who gets the signal
	setSignal = 10 // F_SETSIG: which one
)

// bind gives a program a process group of its own, for wait, and prepares its bond.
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
	b.process = p
	b.works = b.theirs != nil && b.set(setSignal, int(syscall.SIGTERM)) && b.set(setOwner, p.Pid) &&
		b.set(syscall.F_SETFL, syscall.O_ASYNC)
}

func (b *bond) set(what, value int) bool {
	_, _, failed := syscall.Syscall(syscall.SYS_FCNTL, b.theirs.Fd(), uintptr(what), uintptr(value))
	return failed == 0
}

// ask asks a program to stop. Ombre's programs store what they have and end well.
func (b *bond) ask() {
	if !b.works {
		_ = b.process.Signal(syscall.SIGTERM)
	}
	b.release()
}

// release closes the pipe. A program that still runs is asked by that. If it has ended already, nobody is.
func (b *bond) release() {
	if b.theirs != nil {
		_ = b.ours.Close()
		_ = b.theirs.Close() // last: the setting goes with this end, and the program may have closed its own
	}
}

// wait waits until a program has ended, and kills what it leaves behind in its process group: a browser that was killed
// can leave helpers. The group's number is safe to use because the program is collected only afterwards.
func (b *bond) wait(collect func() error) {
	const byPid, exited, keepIt = 1, 0x4, 0x1000000 // P_PID, WEXITED, WNOWAIT
	pid := b.process.Pid
	for {
		_, _, err := syscall.Syscall6(syscall.SYS_WAITID, byPid, uintptr(pid), 0, exited|keepIt, 0, 0)
		if err != syscall.EINTR {
			break
		}
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	_ = collect()
}

// about is what /proc/<pid>/stat has about a process after its name, which can have any letters in it: its state, its
// parent, and so on (proc_pid_stat(5)). It is empty if there is no such process.
func about(pid int) []string {
	data, _ := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	stat := string(data)
	return strings.Fields(stat[strings.LastIndex(stat, ")")+1:])
}

// runs says whether a process has not ended yet. One that has is a zombie (Z) until somebody collects it, and dead (X) in
// the moment in which that happens. A process of which only the first thread has ended is called a zombie too, but its
// other threads still run, and hold its files open.
func runs(pid int) bool {
	about := about(pid)
	if len(about) < 18 {
		return false
	}
	threads, _ := strconv.Atoi(about[17])
	return threads > 1 || !strings.Contains("ZX", about[0])
}
