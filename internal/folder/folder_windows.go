package folder

import (
	"errors"
	"os"
	"syscall"
)

// A person's own folders on Windows are closed to other accounts already, and what is made in them is too.
func mine(os.FileInfo) bool   { return true }
func closed(os.FileInfo) bool { return true }
func open(os.FileInfo) bool   { return false }

const isOpen = syscall.Errno(32) // ERROR_SHARING_VIOLATION

// busy says whether a file cannot be renamed because a program has it open, or the one that it is to replace. Virus scanners
// do that with files that are new.
func busy(err error) bool {
	return errors.Is(err, isOpen) || errors.Is(err, syscall.ERROR_ACCESS_DENIED)
}

// take opens a file so that nobody else can open it.
func take(path string) (*os.File, error) {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	const share, always = 0, syscall.OPEN_ALWAYS
	f, err := syscall.CreateFile(name, syscall.GENERIC_READ|syscall.GENERIC_WRITE, share, nil, always, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	switch {
	case errors.Is(err, isOpen):
		return nil, ErrInUse
	case err != nil:
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(f), path), nil
}
