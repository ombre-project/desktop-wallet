package guard

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

func init() { // here because this runs in the first thread, and only that one has the setting
	_, _, _ = syscall.Syscall(syscall.SYS_PRCTL, syscall.PR_GET_PDEATHSIG, uintptr(unsafe.Pointer(&deathSignal)), 0)
}

func gone(pid int, within time.Duration) bool {
	for end := time.Now().Add(within); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if !runs(pid) {
			return true
		}
	}
	return false
}

// parent is the process that started another one.
func parent(t *testing.T, pid int) int {
	t.Helper()
	about := about(pid)
	if len(about) < 2 {
		t.Fatalf("there is no process %d", pid)
	}
	number, err := strconv.Atoi(about[1])
	if err != nil {
		t.Fatal(err)
	}
	return number
}

func TestSweepsWhatIsLeft(t *testing.T) {
	g, reports, _ := guardFor(t)
	_ = syscall.Kill(run(t, g, reports, "parent", Program{Name: "a", Patience: 10}), syscall.SIGKILL)
	e := next(t, reports).Ending
	if e == nil || e.Why != "signal: killed" || len(e.Lines) != 1 {
		t.Fatalf("%+v", e)
	}
	if helper, _ := strconv.Atoi(e.Lines[0]); helper == 0 || !gone(helper, 5*time.Second) {
		t.Fatalf("the helper %v still runs", e.Lines)
	}
}

// The memory of a program that crashes stays off the disk.
func TestNoCoreFiles(t *testing.T) {
	g, reports, _ := guardFor(t)
	limits, err := os.ReadFile(fmt.Sprintf("/proc/%d/limits", run(t, g, reports, "polite", Program{Name: "a", Patience: 10})))
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(limits)) {
		if name, rest, _ := strings.Cut(line, "size"); name == "Max core file " && !strings.HasPrefix(strings.Join(strings.Fields(rest), " "), "0 0 ") {
			t.Errorf("%s", line)
		}
	}
}

func TestProgramsStopWhenTheGuardIsKilled(t *testing.T) {
	g, reports, lost := guardFor(t)
	pid := run(t, g, reports, "polite", Program{Name: "a", Patience: 10})
	guard := parent(t, pid)
	if guard == os.Getpid() || parent(t, guard) != os.Getpid() {
		t.Fatalf("the program's parent is %d, this is %d", guard, os.Getpid())
	}
	_ = syscall.Kill(guard, syscall.SIGKILL)
	select {
	case <-lost:
	case <-time.After(5 * time.Second):
		t.Fatal("nobody noticed that the guard is gone")
	}
	if !gone(pid, 5*time.Second) {
		t.Fatal("the program still runs")
	}
}

// The ombred of 2.0.0-p1 crashes when it is asked to stop a second time while it does. So the guard keeps quiet if somebody
// else, such as the system when somebody logs out, has asked a program already; and so does the first process when the
// guard is gone.
func TestAsksNobodyTwice(t *testing.T) {
	g, reports, _ := guardFor(t)
	ended := func(how string) {
		e := next(t, reports).Ending
		if e == nil || e.Why != "" || !slices.Equal(e.Lines, onlyOnce) {
			t.Errorf("%s: %+v", how, e)
		}
	}
	pid, port := serve(t, g, reports)
	_ = syscall.Kill(pid, syscall.SIGTERM) // the system asks it
	waitFor(t, port, false)
	_ = g.Stop("a")
	ended("after the system")
	serve(t, g, reports)
	_ = g.Stop("a")
	ended("by the guard alone")
}

// The kernel does the same when the guard is killed: it asks a program with a port once, and not at all if the guard has.
func TestKernelAsksOnce(t *testing.T) {
	told := filepath.Join(t.TempDir(), "told")
	for round := range 9 {
		g, reports, lost := guardFor(t)
		pid, port := serve(t, g, reports, "TOLD="+told)
		guard := parent(t, pid)
		switch round % 3 {
		case 1: // the guard has asked it
			_ = g.Stop("a")
			waitFor(t, port, false)
		case 2: // the guard is about to ask it, or does so right now, or has just done it
			_ = g.Stop("a")
			time.Sleep(time.Duration(round) * 100 * time.Microsecond)
		}
		_ = syscall.Kill(guard, syscall.SIGKILL)
		<-lost
		g.Clear([]Left{{Pid: pid, Port: port, Patience: 10 * time.Second}})
		still := runs(pid)
		if said, _ := os.ReadFile(told); still || !slices.Equal(strings.Fields(string(said)), strings.Fields(strings.Join(onlyOnce, " "))) {
			t.Errorf("round %d: still there: %v; it said %q", round, still, said)
		}
	}
	// A signal for the death of its parent would come for each thread of the guard, but often too fast to be counted.
	g, reports, _ := guardFor(t)
	for port, want := range map[int]string{0: "death signal 15", freePort(t): "death signal 0"} {
		_ = g.Run(Program{Name: "a", Path: self(t), Args: []string{"play", "child"}, Port: port})
		next(t, reports)
		if e := next(t, reports).Ending; e == nil || !slices.Equal(e.Lines, []string{want}) {
			t.Errorf("with port %d: %+v", port, e)
		}
	}
}

var onlyOnce = []string{"listens", "stops", "asked 1 times"}

// If the kernel does not take part, the guard asks by itself.
func TestAsksWithoutABond(t *testing.T) {
	cmd := exec.Command(self(t), "play", "server", "0", strconv.Itoa(freePort(t)))
	b, err := bind(cmd, true)
	if err != nil {
		t.Fatal(err)
	}
	said, err := cmd.StdoutPipe()
	if err := errors.Join(err, cmd.Start(), b.theirs.Close()); err != nil {
		t.Fatal(err)
	}
	b.hold(cmd.Process)
	lines := bufio.NewScanner(said)
	for _, want := range onlyOnce {
		if !lines.Scan() || lines.Text() != want {
			t.Errorf("it says %q, and not %q", lines.Text(), want)
		}
		if want == "listens" {
			b.ask()
		}
	}
	if err := cmd.Wait(); err != nil {
		t.Error(err)
	}
}

// serve has the guard run a program that listens, and returns when it does.
func serve(t *testing.T, g *Guard, reports <-chan Report, env ...string) (pid, port int) {
	t.Helper()
	port = freePort(t)
	_ = g.Run(Program{Name: "a", Path: self(t), Args: []string{"play", "server", "0", strconv.Itoa(port)}, Env: env, Port: port, Patience: 10})
	pid = next(t, reports).Pid
	waitFor(t, port, true)
	return pid, port
}

func waitFor(t *testing.T, port int, open bool) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); listens(port) != open; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("after 15 seconds the port is not as it should be: open %v", open)
		}
	}
}

func TestClearSweepsWhatABrowserLeaves(t *testing.T) {
	g, reports, lost := guardFor(t)
	list := filepath.Join(t.TempDir(), "helper")
	browser := run(t, g, reports, "parent", Program{Name: "browser", Env: []string{"HELPER=" + list}, Patience: 10})
	_ = syscall.Kill(parent(t, browser), syscall.SIGKILL)
	<-lost
	g.Clear([]Left{{Pid: browser, Patience: 5 * time.Second}})
	still := runs(browser)
	said, _ := os.ReadFile(list)
	if helper, _ := strconv.Atoi(string(said)); still || helper == 0 || !gone(helper, 5*time.Second) {
		t.Errorf("the browser still runs: %v; or its helper %q does", still, said)
	}
}

func TestClear(t *testing.T) {
	g, reports, _ := guardFor(t)
	a, b := run(t, g, reports, "slow", Program{Name: "a", Patience: 10}), run(t, g, reports, "stubborn", Program{Name: "b", Patience: 10})
	g.Clear([]Left{{Pid: a, Patience: 5 * time.Second}, {Pid: b, Patience: 500 * time.Millisecond}})
	for range 2 {
		if r := next(t, reports); r.Ending == nil || (r.Ending.Why == "") != (r.Name == "a") {
			t.Errorf("%+v %+v", r, r.Ending)
		}
	}
}

// The lock on the wallet's folder is held until the last of Ombre's programs has ended, but not by a browser.
func TestSharedLock(t *testing.T) {
	path := t.TempDir() + "/lock"
	open := func() *os.File {
		f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	taken := func() bool {
		f := open()
		defer f.Close()
		return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil
	}
	lock, reports, lost := open(), make(chan Report, 100), make(chan struct{})
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	g, err := Start(lock, func(r Report) { reports <- r }, func() { close(lost) })
	if err != nil {
		t.Fatal(err)
	}
	_ = lock.Close()
	browser := run(t, g, reports, "slow", Program{Name: "browser", Patience: 10})
	node := run(t, g, reports, "slow", Program{Name: "node", Patience: 10, Holds: true})
	holds := func(pid int) bool {
		target, _ := os.Readlink(fmt.Sprintf("/proc/%d/fd/%d", pid, lockIn))
		return target == path
	}
	if !taken() || !holds(node) || holds(browser) {
		t.Errorf("taken %v, by the node %v, by the browser %v", taken(), holds(node), holds(browser))
	}
	_ = syscall.Kill(parent(t, node), syscall.SIGKILL)
	<-lost
	if !taken() {
		t.Error("the folder is free although the node still runs")
	}
	if !gone(node, 5*time.Second) || taken() {
		t.Error("the folder is not free although nothing runs any more")
	}
}
