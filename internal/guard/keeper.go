package guard

import (
	"encoding/json"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Main is all that the second process does: it follows orders until the pipe closes, then it stops every program.
func Main() {
	signals := make(chan os.Signal, 8)
	signal.Notify(signals, noticed...) // none of them ends the guard at once, not even a write to a closed pipe
	noDumps()
	keep(os.Stdin, os.Stdout, signals, shared())
}

func keep(in io.Reader, out io.Writer, signals <-chan os.Signal, lock *os.File) {
	k := &keeper{out: json.NewEncoder(out), lock: lock, running: map[string]*child{}}
	orders := make(chan order)
	go func() {
		defer close(orders)
		for d := json.NewDecoder(in); ; {
			var o order
			if d.Decode(&o) != nil {
				return // the first process is gone, or has closed the pipe
			}
			orders <- o
		}
	}()
	for {
		select {
		case o, open := <-orders:
			switch {
			case !open:
				k.stopAll()
				return
			case o.Start != nil:
				k.start(*o.Start)
			default:
				k.stop(o.Stop)
			}
		case s := <-signals:
			if s == ending {
				k.stopAll()
				return
			}
		}
	}
}

// keeper has the programs that run.
type keeper struct {
	lock    *os.File // on the wallet's folder, or nil
	mu      sync.Mutex
	out     *json.Encoder
	running map[string]*child
}

// child is a program that runs.
type child struct {
	Program
	process *os.Process
	bond    *bond
	asking  sync.Once
	killed  bool // under keeper.mu
	ended   chan struct{}
}

func (k *keeper) start(p Program) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.running[p.Name] != nil {
		k.report(Report{Name: p.Name, Problem: "it runs already"})
		return
	}
	c := &child{Program: p, ended: make(chan struct{})}
	started := make(chan error)
	go k.attend(c, started)
	if err := <-started; err != nil {
		k.report(Report{Name: p.Name, Problem: err.Error()})
		return
	}
	k.running[p.Name] = c
	k.report(Report{Name: p.Name, Pid: c.process.Pid})
}

// attend starts a program and stays with it until it has ended.
func (k *keeper) attend(c *child, started chan<- error) {
	// On Linux the kernel asks a browser to stop when the thread that started it ends (see bond). So this thread belongs to
	// the program: it does nothing else, and it ends with this function.
	runtime.LockOSThread()
	last := &tail{}
	cmd := exec.Command(c.Path, c.Args...)
	cmd.Dir = c.Folder
	cmd.Env = append(os.Environ(), c.Env...)
	cmd.Stdout, cmd.Stderr = last, last
	cmd.WaitDelay = 2 * time.Second // for what a program that has ended may have left behind with its output open
	if c.Holds {
		share(cmd, k.lock)
	}
	bond, err := bind(cmd, c.Port != 0)
	if err != nil {
		started <- err
		return
	}
	defer bond.release()
	if err := cmd.Start(); err != nil {
		started <- err
		return
	}
	bond.hold(cmd.Process)
	c.process, c.bond = cmd.Process, bond
	started <- nil
	sweep(cmd.Process.Pid, cmd.Wait)
	end := &Ending{Lines: last.all()}
	if s := cmd.ProcessState; s == nil || !s.Success() {
		end.Why = "it could not be watched"
		if s != nil {
			end.Why = s.String()
		}
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	delete(k.running, c.Name)
	end.Killed = c.killed
	k.report(Report{Name: c.Name, Ending: end})
	close(c.ended) // last: the guard ends when all programs have
}

// stop asks a program to stop, and kills it if it has not ended in time.
func (k *keeper) stop(name string) {
	k.mu.Lock()
	c := k.running[name]
	k.mu.Unlock()
	if c == nil {
		return
	}
	c.asking.Do(func() {
		go func() {
			once := func() {
				ask(c.process)
				c.bond.release()
			}
			if !finish(c.Port, time.Duration(c.Patience)*time.Second, once, c.hasEnded) {
				k.mu.Lock()
				c.killed = true
				k.mu.Unlock()
				_ = c.process.Kill()
			}
		}()
	})
}

func (c *child) hasEnded() bool {
	select {
	case <-c.ended:
		return true
	default:
		return false
	}
}

// finish asks a program to stop, once, waits for it, and says whether it has ended in time.
//
// A program with a port is asked only while it listens there. Before that it is still starting, and would break off
// whatever it does. After that it is stopping already, because somebody else has asked it, as the system does with all
// programs when somebody logs out. ombred crashes when it is asked again while it closes its database.
func finish(port int, patience time.Duration, ask func(), ended func() bool) bool {
	asked := false
	for end := time.Now().Add(patience); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ended() {
			return true
		}
		if !asked && (port == 0 || listens(port)) {
			ask()
			asked = true
		}
	}
	return ended()
}

// listens says whether a program takes connections on a port of 127.0.0.1.
func listens(port int) bool {
	c, err := net.DialTimeout("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), time.Second)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

// stopAll stops every program, each after the one that it serves, and waits for all of them.
func (k *keeper) stopAll() {
	k.mu.Lock()
	all := make([]*child, 0, len(k.running))
	for _, c := range k.running {
		all = append(all, c)
	}
	k.mu.Unlock()
	var wait sync.WaitGroup
	for _, c := range all {
		wait.Go(func() {
			for _, user := range all {
				if c.Serves == user.Name {
					<-user.ended
				}
			}
			k.stop(c.Name)
			<-c.ended
		})
	}
	wait.Wait()
}

func (k *keeper) report(r Report) { _ = k.out.Encode(r) } // nobody may be there to read it any more

const (
	keptLines  = 30
	longestOne = 400 // characters
)

var colours = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)

// tail keeps the last lines that a program prints.
type tail struct {
	mu    sync.Mutex
	lines []string
	part  strings.Builder // of the line that is not complete
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, b := range p {
		if b == '\n' {
			t.push()
		} else if t.part.Len() < 4*longestOne {
			t.part.WriteByte(b)
		}
	}
	return len(p), nil
}

func (t *tail) push() {
	line := []rune(strings.TrimSpace(strings.ToValidUTF8(colours.ReplaceAllString(t.part.String(), ""), "?")))
	t.part.Reset()
	if len(line) == 0 {
		return
	}
	t.lines = append(t.lines, string(line[:min(len(line), longestOne)]))
	if len(t.lines) > keptLines {
		t.lines = t.lines[1:]
	}
}

func (t *tail) all() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.push()
	return t.lines
}
