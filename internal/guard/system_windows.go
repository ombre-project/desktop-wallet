package guard

import (
	"os"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"
)

var noticed = []os.Signal{os.Interrupt, syscall.SIGTERM}

// ending is what Windows sends when somebody logs out or shuts the computer down.
const ending = syscall.SIGTERM

const (
	createNoWindow       = 0x08000000
	createNewGroup       = 0x00000200
	breakEvent           = 1
	extendedLimits       = 9      // JobObjectExtendedLimitInformation
	killWhenJobIsClosed  = 0x2000 // JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	setQuotaAndTerminate = 0x0101
)

var (
	kernel       = syscall.NewLazyDLL("kernel32.dll")
	createJob    = kernel.NewProc("CreateJobObjectW")
	setJob       = kernel.NewProc("SetInformationJobObject")
	assignToJob  = kernel.NewProc("AssignProcessToJobObject")
	attach       = kernel.NewProc("AttachConsole")
	free         = kernel.NewProc("FreeConsole")
	sendEvent    = kernel.NewProc("GenerateConsoleCtrlEvent")
	oneConsole   sync.Mutex // a process can be attached to one console at a time
	job          syscall.Handle
	jobIsCreated sync.Once
)

func apart(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow | createNewGroup}
}

// noDumps has nothing to do: Windows writes the memory of programs that crash only if somebody has set it up so.
func noDumps() {}

// bond is a job that belongs to the guard, with all programs in it. If the guard is killed, Windows closes the job and ends
// what is in it: nobody could ask it to stop any more.
type bond struct{}

// bind gives a program a console of its own that nobody sees, for ask.
func bind(cmd *exec.Cmd, _ bool) (*bond, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow | createNewGroup}
	return &bond{}, nil
}

func (*bond) release() {}

// hold puts a program that has started into the job.
func (*bond) hold(p *os.Process) {
	jobIsCreated.Do(func() {
		type limits struct {
			processTime, jobTime     int64
			flags                    uint32
			smallest, largest        uintptr
			processes                uint32
			affinity                 uintptr
			priority, scheduling     uint32
			io                       [6]uint64
			processMemory, jobMemory uintptr
			peakProcess, peakJob     uintptr
		}
		handle, _, _ := createJob.Call(0, 0)
		if handle == 0 {
			return
		}
		l := limits{flags: killWhenJobIsClosed}
		if ok, _, _ := setJob.Call(handle, extendedLimits, uintptr(unsafe.Pointer(&l)), unsafe.Sizeof(l)); ok != 0 {
			job = syscall.Handle(handle)
		}
	})
	if job == 0 {
		return
	}
	if handle, err := syscall.OpenProcess(setQuotaAndTerminate, false, uint32(p.Pid)); err == nil {
		_, _, _ = assignToJob.Call(uintptr(job), uintptr(handle))
		_ = syscall.CloseHandle(handle)
	}
}

// ask asks a program to stop with Ctrl+Break in its own console: Ombre's programs store what they have and end well. A
// browser has no console. It has nothing to store, so it is just ended.
func ask(p *os.Process) {
	oneConsole.Lock()
	defer oneConsole.Unlock()
	_, _, _ = free.Call()
	if ok, _, _ := attach.Call(uintptr(p.Pid)); ok == 0 {
		_ = p.Kill()
		return
	}
	_, _, _ = sendEvent.Call(breakEvent, 0) // to every process of that console: the guard notices it and goes on
	_, _, _ = free.Call()
}

func sweep(_ int, wait func() error) { _ = wait() }

// On Windows only the first process holds the lock on the wallet's folder.
func share(*exec.Cmd, *os.File) {}
func shared() *os.File          { return nil }

// Clear sees to it that programs end whose guard is gone. Windows has ended them already, with their job (bond).
func Clear([]Left) {}
