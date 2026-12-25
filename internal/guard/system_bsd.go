//go:build unix && !linux

package guard

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

const kernelAsks = false

// bond does little here: if the guard and the first process are killed together, nobody asks the programs to stop, until
// the wallet is started again (see AskOrphans).
type bond struct{ process *os.Process }

// bind gives a program a process group of its own, for wait.
func bind(cmd *exec.Cmd, _ bool) (*bond, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return &bond{}, nil
}

func (b *bond) hold(p *os.Process) { b.process = p }
func (*bond) release()             {}

// ask asks a program to stop. Ombre's programs store what they have and end well.
func (b *bond) ask() { _ = b.process.Signal(syscall.SIGTERM) }

// wait waits until a program has ended, and kills what it leaves behind in its process group.
func (b *bond) wait(collect func() error) {
	_ = collect()
	_ = syscall.Kill(-b.process.Pid, syscall.SIGKILL)
}

// runs says whether a process has not ended yet.
func runs(pid int) bool { return syscall.Kill(pid, 0) == nil }

// AskOrphans asks programs to stop whose wallet is gone, because both of its processes were killed. They still have the
// lock on the wallet's folder open: that is how the next start of the wallet finds them. It calls this from time to time,
// until the folder is free. names are those of the programs, in the order in which they are to stop. asked has the ones
// that it has asked before.
func AskOrphans(lock string, asked map[int]bool, names ...string) {
	found, pid := map[string]int{}, 0
	for line := range strings.Lines(lsof("+c", "0", "-F", "pc", "--", lock)) { // the names in full: +c 0
		if len(line) < 2 {
			continue
		}
		switch value := strings.TrimSpace(line[1:]); line[0] {
		case 'p':
			pid, _ = strconv.Atoi(value)
		case 'c':
			known := false
			for _, name := range names {
				if value != "" && strings.HasPrefix(name, value) { // the system may have shortened it
					known, found[name] = true, pid
				}
			}
			if !known {
				return // it is a process of the wallet, which stops them itself
			}
		}
	}
	for _, name := range names {
		if pid := found[name]; pid != 0 {
			// It is asked once, and while it listens: see finish.
			if !asked[pid] && lsof("-nP", "-a", "-p", strconv.Itoa(pid), "-iTCP", "-sTCP:LISTEN", "-F", "p") != "" {
				asked[pid] = true
				_ = syscall.Kill(pid, syscall.SIGTERM)
			}
			return // the next one when this one has ended
		}
	}
}

// lsof is what that program says about open files. It is a part of macOS.
func lsof(options ...string) string {
	said, _ := exec.Command("lsof", append([]string{"-w"}, options...)...).Output() // it also fails when it finds none
	return string(said)
}
