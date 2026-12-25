package guard

import (
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var noticed = []os.Signal{os.Interrupt, syscall.SIGTERM}

// ending is what Windows sends when somebody logs out or shuts the computer down.
const ending = syscall.SIGTERM

// noDumps has nothing to do: Windows writes the memory of programs that crash only if somebody has set it up so.
func noDumps() {}

// AskOrphans has nothing to do either: Windows has ended them.
func AskOrphans(string, map[int]bool, ...string) {}

// The guard and Ombre's programs open no console window. Each of them is a process group: Ctrl+Break can be meant for it alone.
const (
	createNoWindow = 0x08000000
	createNewGroup = 0x00000200
)

var (
	kernel     = syscall.NewLazyDLL("kernel32.dll")
	createJob  = kernel.NewProc("CreateJobObjectW")
	setJob     = kernel.NewProc("SetInformationJobObject")
	queryJob   = kernel.NewProc("QueryInformationJobObject")
	joinJob    = kernel.NewProc("AssignProcessToJobObject")
	isInJob    = kernel.NewProc("IsProcessInJob")
	endJob     = kernel.NewProc("TerminateJobObject")
	attach     = kernel.NewProc("AttachConsole")
	free       = kernel.NewProc("FreeConsole")
	sendEvent  = kernel.NewProc("GenerateConsoleCtrlEvent")
	user       = syscall.NewLazyDLL("user32.dll")
	eachWindow = user.NewProc("EnumWindows")
	isVisible  = user.NewProc("IsWindowVisible")
	whose      = user.NewProc("GetWindowThreadProcessId")
	post       = user.NewProc("PostMessageW")
)

// ------------------------------------------------------------------------------------------------ jobs

// job is a group of processes that Windows keeps. Whatever they start belongs to it too, and they can be ended together.
// Windows does that itself as soon as nobody has the job open any more. 0 is no job.
type job uintptr

func newJob() (job, error) {
	j, _, err := createJob.Call(0, 0)
	if j == 0 {
		return 0, err
	}
	limits := struct { // JOBOBJECT_EXTENDED_LIMIT_INFORMATION
		processTime, jobTime     int64
		flags                    uint32
		smallest, largest        uintptr
		processes                uint32
		affinity                 uintptr
		priority, scheduling     uint32
		io                       [6]uint64
		processMemory, jobMemory uintptr
		peakProcess, peakJob     uintptr
	}{flags: 0x2000} // JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	const which = 9 // JobObjectExtendedLimitInformation
	if ok, _, err := setJob.Call(j, which, uintptr(unsafe.Pointer(&limits)), unsafe.Sizeof(limits)); ok == 0 {
		job(j).close()
		return 0, err
	}
	return job(j), nil
}

func (j job) close() { _ = syscall.CloseHandle(syscall.Handle(j)) }

func (j job) add(pid int) {
	const setQuota = 0x0100
	if p, err := syscall.OpenProcess(setQuota|syscall.PROCESS_TERMINATE, false, uint32(pid)); err == nil {
		_, _, _ = joinJob.Call(uintptr(j), uintptr(p))
		_ = syscall.CloseHandle(p)
	}
}

func (j job) has(pid int) bool {
	p, err := syscall.OpenProcess(syscall.PROCESS_QUERY_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(p)
	var is int32
	ok, _, _ := isInJob.Call(uintptr(p), uintptr(j), uintptr(unsafe.Pointer(&is)))
	return ok != 0 && is != 0
}

// empty says whether none of its processes runs any more.
func (j job) empty() bool {
	var counts struct { // JOBOBJECT_BASIC_ACCOUNTING_INFORMATION
		times                              [4]int64
		faults, all, running, endedByLimit uint32
	}
	const which = 1 // JobObjectBasicAccountingInformation
	ok, _, _ := queryJob.Call(uintptr(j), which, uintptr(unsafe.Pointer(&counts)), unsafe.Sizeof(counts), 0)
	return ok == 0 || counts.running == 0
}

func (j job) end() { _, _, _ = endJob.Call(uintptr(j), 1) }

// family is a job with the guard in it, and with that all that the guard starts. The first process and the guard both have
// it open. So if one of them is killed, the other one can still ask the programs to stop; if both are, Windows ends all.
type family struct {
	job  job
	once sync.Once
}

// apart prepares the family. The guard gets the lock on the wallet's folder too: nobody else can open that file before
// both processes have closed it, or have ended.
func apart(cmd *exec.Cmd, lock *os.File) (*family, error) {
	j, err := newJob()
	if err != nil {
		return nil, err
	}
	theirs := []syscall.Handle{syscall.Handle(j)}
	if lock != nil {
		theirs = append(theirs, syscall.Handle(lock.Fd()))
	}
	for _, handle := range theirs {
		if err := syscall.SetHandleInformation(handle, syscall.HANDLE_FLAG_INHERIT, syscall.HANDLE_FLAG_INHERIT); err != nil {
			j.close()
			return nil, err
		}
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow | createNewGroup, AdditionalInheritedHandles: theirs}
	return &family{job: j}, nil
}

func (f *family) begin(guard *os.Process) { f.job.add(guard.Pid) }

// end ends what is left when the guard has ended, such as helpers of a browser, and returns when that is gone.
func (f *family) end() {
	f.once.Do(func() {
		f.job.end()
		for end := time.Now().Add(10 * time.Second); !f.job.empty() && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		}
		f.job.close()
	})
}

// What the guard has open for the first process, its programs do not get.
func share(*exec.Cmd, *os.File) {}
func shared() *os.File          { return nil }

// ------------------------------------------------------------------------------------------------ programs

// bond has a job for a browser, with all processes that belong to it: what one starts may only start the real browser, and
// end. When the guard is gone, Windows ends them. Ombre's programs have no such job: they are to be asked first (see clear).
type bond struct {
	process *os.Process
	open    syscall.Handle // the process: Windows gives its number to no other one while this is open
	mu      sync.Mutex
	job     job
}

func bind(cmd *exec.Cmd, once bool) (*bond, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow | createNewGroup}
	if once {
		return &bond{}, nil
	}
	j, err := newJob()
	return &bond{job: j}, err
}

func (b *bond) hold(p *os.Process) {
	b.process = p
	b.open, _ = syscall.OpenProcess(syscall.SYNCHRONIZE, false, uint32(p.Pid))
	b.withJob(func(j job) { j.add(p.Pid) })
}

// withJob does something with the job, if there is one, while nobody closes it.
func (b *bond) withJob(do func(job)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.job != 0 {
		do(b.job)
	}
}

func (b *bond) release() {
	b.withJob(func(j job) {
		j.close()
		b.job = 0
	})
	_ = syscall.CloseHandle(b.open)
}

// wait waits until a program has ended, with all that belongs to it.
func (b *bond) wait(collect func() error) {
	_ = collect()
	for over := false; !over; {
		over = true
		b.withJob(func(j job) { over = j.empty() })
		if !over {
			time.Sleep(50 * time.Millisecond)
		}
	}
}

// ask asks a program to stop. Ombre's programs have a console, though nobody sees it, and get Ctrl+Break there: they store
// what they have and end well. A browser has windows, which are asked to close; one that shows none yet is ended.
func (b *bond) ask() {
	if press(b.process.Pid) {
		return
	}
	asked := false
	b.withJob(func(j job) { asked = closeWindows(j) })
	if !asked {
		b.kill()
	}
}

func (b *bond) kill() {
	b.withJob(job.end)
	_ = b.process.Kill()
}

var oneConsole sync.Mutex // a process can be attached to one console at a time

// press presses Ctrl+Break for a program, in its own console, and says whether it has one.
func press(pid int) bool {
	const ctrlBreak = 1
	oneConsole.Lock()
	defer oneConsole.Unlock()
	_, _, _ = free.Call()
	if ok, _, _ := attach.Call(uintptr(pid)); ok == 0 {
		return false
	}
	ok, _, _ := sendEvent.Call(ctrlBreak, uintptr(pid)) // for its process group, which has this number, and not for the guard
	_, _, _ = free.Call()
	return ok != 0
}

var (
	oneSearch sync.Mutex
	windows   []uintptr // that a search has found
	found     = syscall.NewCallback(func(window, _ uintptr) uintptr {
		windows = append(windows, window)
		return 1
	})
)

// closeWindows asks the windows of a job's processes to close, as their own button does, and says whether there are any.
func closeWindows(j job) bool {
	const closing = 0x0010 // WM_CLOSE
	oneSearch.Lock()
	defer oneSearch.Unlock()
	windows = nil
	_, _, _ = eachWindow.Call(found, 0)
	any := false
	for _, window := range windows {
		var pid uint32
		_, _, _ = whose.Call(window, uintptr(unsafe.Pointer(&pid)))
		if shown, _, _ := isVisible.Call(window); shown != 0 && j.has(int(pid)) {
			ok, _, _ := post.Call(window, closing, 0, 0)
			any = any || ok != 0
		}
	}
	return any
}

// clear sees to it that programs end whose guard is gone: it asks Ombre's programs, and kills those that take longer than
// they may. Windows has ended the browsers already (see bond).
func (f *family) clear(left []Left) {
	var wait sync.WaitGroup
	for _, l := range left {
		p, err := syscall.OpenProcess(syscall.SYNCHRONIZE|syscall.PROCESS_TERMINATE, false, uint32(l.Pid))
		if err != nil {
			continue // it has ended
		}
		if !f.job.has(l.Pid) { // it has ended, and another process has its number now
			_ = syscall.CloseHandle(p)
			continue
		}
		wait.Go(func() {
			defer syscall.CloseHandle(p)
			ask := func() {
				if l.Port != 0 {
					press(l.Pid)
				}
			}
			ended := func() bool {
				is, _ := syscall.WaitForSingleObject(p, 0)
				return is == syscall.WAIT_OBJECT_0
			}
			if !finish(l.Port, l.Patience, ask, ended) {
				_ = syscall.TerminateProcess(p, 1)
			}
		})
	}
	wait.Wait()
}
