//go:build unix

package guard

import (
	"os"
	"os/exec"
	"sync"
	"syscall"
)

var noticed = []os.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP, syscall.SIGPIPE}

// ending is the signal that makes the guard stop every program and end, as a closed pipe does.
const ending = syscall.SIGTERM

// apart puts the guard into a session of its own. Ctrl+C in a terminal, or closing it, then reaches the first process
// only, which closes everything in order.
func apart(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

// noDumps sees to it that the system does not write the memory of a program that crashes to the disk: it can hold what
// somebody has typed. The programs inherit this from the guard.
func noDumps() { _ = syscall.Setrlimit(syscall.RLIMIT_CORE, &syscall.Rlimit{}) }

// ask asks a program to stop. Ombre's programs store what they have and end well.
func ask(p *os.Process) { _ = p.Signal(syscall.SIGTERM) }

const lockIn = 3 // the file with the lock, in a process that shares it: the first after input, output and errors

// share gives a program a share in a lock (flock): it is gone when all that share it have closed the file or ended.
func share(cmd *exec.Cmd, lock *os.File) {
	if lock != nil {
		cmd.ExtraFiles = append(cmd.ExtraFiles, lock)
	}
}

// shared is the guard's own share, which its programs get only if they are to.
func shared() *os.File {
	var s syscall.Stat_t
	if syscall.Fstat(lockIn, &s) != nil {
		return nil
	}
	syscall.CloseOnExec(lockIn)
	return os.NewFile(lockIn, "lock")
}

// Clear sees to it that programs end whose guard is gone: it asks them, unless the kernel has done that (see bond), and
// kills those that take longer than they may.
func Clear(left []Left) {
	var wait sync.WaitGroup
	for _, l := range left {
		wait.Go(func() {
			ask := func() {
				if l.Port == 0 || !kernelAsks { // a browser that is a Snap package loses its bond
					_ = syscall.Kill(l.Pid, syscall.SIGTERM)
				}
			}
			if !finish(l.Port, l.Patience, ask, func() bool { return !runs(l.Pid) }) {
				_ = syscall.Kill(l.Pid, syscall.SIGKILL)
			}
		})
	}
	wait.Wait()
}
