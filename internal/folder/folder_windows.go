package folder

import (
	"errors"
	"os"
	"syscall"
	"unsafe"
)

var lockFile = syscall.NewLazyDLL("kernel32.dll").NewProc("LockFileEx")

const (
	exclusiveNow = 0x3 // LOCKFILE_EXCLUSIVE_LOCK | LOCKFILE_FAIL_IMMEDIATELY
	isLocked     = syscall.Errno(33)
)

// A person's own folders on Windows are closed to other accounts already, and what is made in them is too.
func mine(os.FileInfo) bool   { return true }
func closed(os.FileInfo) bool { return true }

func lock(f *os.File) error {
	var at syscall.Overlapped
	ok, _, err := lockFile.Call(f.Fd(), exclusiveNow, 0, 1, 0, uintptr(unsafe.Pointer(&at)))
	if ok != 0 {
		return nil
	}
	if errors.Is(err, isLocked) {
		return ErrInUse
	}
	return err
}
