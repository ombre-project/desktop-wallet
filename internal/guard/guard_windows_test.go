package guard

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"git.code.sf.net/p/ombre/desktop-wallet/internal/folder"
)

func init() {
	parts["window"] = window
	parts["first"] = first
}

func isRunning(pid int) bool {
	p, err := syscall.OpenProcess(syscall.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(p)
	is, _ := syscall.WaitForSingleObject(p, 0)
	return is == uint32(syscall.WAIT_TIMEOUT)
}

func gone(pid int, within time.Duration) bool {
	for end := time.Now().Add(within); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if !isRunning(pid) {
			return true
		}
	}
	return false
}

// parent is the process that started another one.
func parent(t *testing.T, pid int) int {
	t.Helper()
	all, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.CloseHandle(all)
	entry := syscall.ProcessEntry32{}
	entry.Size = uint32(unsafe.Sizeof(entry))
	for err = syscall.Process32First(all, &entry); err == nil; err = syscall.Process32Next(all, &entry) {
		if int(entry.ProcessID) == pid {
			return int(entry.ParentProcessID)
		}
	}
	t.Fatalf("there is no process %d", pid)
	return 0
}

func kill(t *testing.T, pid int) {
	t.Helper()
	p, err := os.FindProcess(pid)
	if err == nil {
		err = p.Kill()
	}
	if err != nil {
		t.Fatal(err)
	}
}

// told returns what a program has written into a file, when that is complete.
func told(path, last string) string {
	var said []byte
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if said, _ = os.ReadFile(path); strings.Contains(string(said), last) {
			break
		}
	}
	return string(said)
}

var onlyOnce = []string{"listens", "stops", "asked 1 times"}

// serve has the guard run a program that listens, and returns when it does. It writes what it has to say into the file.
func serve(t *testing.T, g *Guard, reports <-chan Report, file string) (pid, port int) {
	t.Helper()
	port = freePort(t)
	args := []string{"play", "server", "0", strconv.Itoa(port)}
	_ = g.Run(Program{Name: "a", Path: self(t), Args: args, Env: []string{"TOLD=" + file}, Port: port, Patience: 10})
	pid = next(t, reports).Pid
	for end := time.Now().Add(15 * time.Second); !listens(port); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("it does not listen")
		}
	}
	return pid, port
}

// If the guard is killed, Ombre's programs go on, and the first process asks them, once. A browser ends at once.
func TestTheFirstProcessAsksWhenTheGuardIsKilled(t *testing.T) {
	g, reports, lost := guardFor(t)
	browser := run(t, g, reports, "parent", Program{Name: "browser", Patience: 10})
	file := filepath.Join(t.TempDir(), "told")
	node, port := serve(t, g, reports, file)
	kill(t, parent(t, node))
	select {
	case <-lost:
	case <-time.After(5 * time.Second):
		t.Fatal("nobody noticed that the guard is gone")
	}
	if !gone(browser, 5*time.Second) {
		t.Error("the browser still runs")
	}
	if !isRunning(node) || !listens(port) {
		t.Error("the node has ended without being asked")
	}
	g.Clear([]Left{{Pid: node, Port: port, Patience: 10 * time.Second}, {Pid: browser, Patience: time.Second}})
	if said := strings.Split(strings.TrimSpace(told(file, "asked")), "\n"); isRunning(node) || !slices.Equal(said, onlyOnce) {
		t.Errorf("still there: %v; it said %q", isRunning(node), said)
	}
}

// A process that is not the wallet's may have got the number of a program that has ended. It is left alone.
func TestClearLeavesOthersAlone(t *testing.T) {
	g, _, _ := guardFor(t)
	other := exec.Command(self(t), "play", "stubborn")
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Process.Kill(); _ = other.Wait() }()
	g.Clear([]Left{{Pid: other.Process.Pid, Patience: 200 * time.Millisecond}})
	if !isRunning(other.Process.Pid) {
		t.Error("it was ended")
	}
}

// What the guard runs for a browser may only start the real browser, and end.
func TestABrowserIsAllThatItStarts(t *testing.T) {
	g, reports, _ := guardFor(t)
	first := run(t, g, reports, "parent", Program{Name: "browser", Patience: 1})
	kill(t, first)
	select {
	case r := <-reports:
		t.Fatalf("it counts as ended while its helper runs: %+v %+v", r, r.Ending)
	case <-time.After(3 * time.Second):
	}
	_ = g.Stop("browser")
	e := next(t, reports).Ending
	if e == nil || len(e.Lines) != 1 {
		t.Fatalf("%+v", e)
	}
	if helper, _ := strconv.Atoi(e.Lines[0]); helper == 0 || isRunning(helper) {
		t.Errorf("the helper %v still runs", e.Lines)
	}
}

// A browser has no console. Its windows are asked to close.
func TestAsksWindowsToClose(t *testing.T) {
	g, reports, _ := guardFor(t)
	run(t, g, reports, "window", Program{Name: "browser", Patience: 10})
	_ = g.Stop("browser")
	if e := next(t, reports).Ending; e == nil || e.Why != "" || e.Killed || !slices.Equal(e.Lines, []string{"shown", "closed"}) {
		t.Errorf("%+v", e)
	}
}

// window is a program with a window and without a console, as a browser is.
func window(begun func()) {
	runtime.LockOSThread() // a window belongs to a thread
	_, _, _ = free.Call()
	create, get, dispatch := user.NewProc("CreateWindowExW"), user.NewProc("GetMessageW"), user.NewProc("DispatchMessageW")
	const visible, titled = 0x10000000, 0x00C00000
	class, _ := syscall.UTF16PtrFromString("STATIC")
	title, _ := syscall.UTF16PtrFromString("Test")
	w, _, err := create.Call(0, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(title)), visible|titled, 0, 0, 200, 100, 0, 0, 0, 0)
	if w == 0 {
		fmt.Println("no window:", err)
		os.Exit(9)
	}
	fmt.Println("shown")
	begun()
	for {
		var message [8]uintptr
		is, _, _ := get.Call(uintptr(unsafe.Pointer(&message)), 0, 0, 0)
		if here, _, _ := user.NewProc("IsWindow").Call(w); here == 0 || int32(is) <= 0 || uint32(message[1]) == 0x0010 { // WM_CLOSE
			fmt.Println("closed")
			return
		}
		_, _, _ = dispatch.Call(uintptr(unsafe.Pointer(&message)))
	}
}

// first is a first process, for a test that kills it. It says who belongs to it.
func first(begun func()) {
	reports := make(chan Report, 100)
	lock, err := folder.Take(os.Getenv("FOLDER"))
	if err != nil {
		os.Exit(8)
	}
	g, err := Start(lock.File(), func(r Report) { reports <- r }, func() {})
	if err != nil {
		os.Exit(9)
	}
	path, _ := os.Executable()
	port, _ := strconv.Atoi(os.Getenv("PORT"))
	_ = g.Run(Program{Name: "node", Path: path, Args: []string{"play", "server", "0", os.Getenv("PORT")}, Env: []string{"TOLD=" + os.Getenv("TOLD")}, Port: port, Patience: 10})
	_ = g.Run(Program{Name: "browser", Path: path, Args: []string{"play", "stubborn"}, Env: []string{"BEGUN="}, Patience: 1})
	fmt.Println((<-reports).Pid, (<-reports).Pid)
	select {}
}

// If the first process is killed, the guard asks the node, and holds the wallet's folder until all have ended. If both are
// killed, nobody can ask any more: Windows ends what they have started.
func TestNothingIsLeftWhenTheFirstProcessIsKilled(t *testing.T) {
	for _, both := range []bool{false, true} {
		path, port := t.TempDir(), freePort(t)
		file := filepath.Join(path, "told")
		taken := func() bool {
			lock, err := folder.Take(path)
			if err == nil {
				lock.Unlock()
			}
			return errors.Is(err, folder.ErrInUse)
		}
		cmd := exec.Command(self(t), "play", "first")
		cmd.Env = append(os.Environ(), "FOLDER="+path, "PORT="+strconv.Itoa(port), "TOLD="+file)
		out, err := cmd.StdoutPipe()
		if err == nil {
			err = cmd.Start()
		}
		if err != nil {
			t.Fatal(err)
		}
		var node, browser int
		if _, err := fmt.Fscan(out, &node, &browser); err != nil {
			t.Fatal(err)
		}
		told(file, "listens")
		guard := parent(t, node)
		if both {
			kill(t, guard)
		}
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if !both && !taken() {
			t.Error("the folder is free although the node still runs")
		}
		for name, pid := range map[string]int{"the node": node, "the browser": browser, "the guard": guard} {
			if !gone(pid, 15*time.Second) {
				t.Errorf("both killed: %v: %s still runs", both, name)
				kill(t, pid)
			}
		}
		if taken() {
			t.Errorf("both killed: %v: the folder is not free although nothing runs any more", both)
		}
		if said := told(file, "listens"); strings.Contains(said, "asked 1 times") == both {
			t.Errorf("both killed: %v: the node said %q", both, said)
		}
	}
}
