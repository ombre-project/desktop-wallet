// Package folder makes the wallet's folders and files, which only its own account can read, and sees to it that one
// wallet at a time uses a folder.
package folder

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// ErrInUse says that another wallet that runs has the folder.
var ErrInUse = errors.New("another wallet that is running uses this folder")

// Private makes a folder that only this account can look into. One that exists must be such a folder already, or a link
// to one: the wallet does not change folders that somebody else, or somebody for another purpose, has made.
func Private(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	return check(path, info)
}

func check(path string, info os.FileInfo) error {
	switch {
	case !info.IsDir():
		return fmt.Errorf("%s is not a folder", path)
	case !mine(info):
		return fmt.Errorf("the folder %s belongs to another account", path)
	case !closed(info):
		return fmt.Errorf("other accounts can look into the folder %s: choose another one, or close it for them", path)
	}
	return nil
}

// Usable makes a folder for a large file of a program, or says what is against one that is there. Unlike those of Private it can
// be anywhere, on a disk that knows no owners too, and others may look into it. But they must not be able to change what is
// in it.
func Usable(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	switch {
	case !info.IsDir():
		return fmt.Errorf("%s is not a folder", path)
	case !mine(info):
		return fmt.Errorf("the folder %s belongs to another account", path)
	case open(info):
		return fmt.Errorf("every account can write into the folder %s: choose another one, or close it for them", path)
	}
	f, err := os.CreateTemp(path, "try-")
	if err != nil {
		return fmt.Errorf("nothing can be written into the folder %s: %w", path, err)
	}
	err = f.Close()
	_ = os.Remove(f.Name()) // on Windows a virus scanner can have it open: then it stays, and does no harm
	return err
}

// Write writes a file that only this account can read, in place of one that may be there.
func Write(path string, data []byte) error { return write(path, data, false) }

func write(path string, data []byte, safe bool) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil && safe {
		err = f.Sync() // it is on the disk before anything else happens
	}
	return errors.Join(err, f.Close())
}

// Replace writes a file that only this account can read, in one go: whatever happens in between, the file at path is the one
// before or the new one, and never a part of one.
func Replace(path string, data []byte) error {
	const patience = 2 * time.Second // with a program that has the file open, on Windows
	beside := path + ".new"
	if err := write(beside, data, true); err != nil {
		return err
	}
	for end := time.Now().Add(patience); ; time.Sleep(20 * time.Millisecond) {
		if err := os.Rename(beside, path); err == nil || !busy(err) || time.Now().After(end) {
			return err
		}
	}
}

// Lock keeps other wallets out of a folder until Unlock, or until the system does that because this process has ended.
type Lock struct{ file *os.File }

// LockFile is the file in a wallet's folder that is locked.
func LockFile(path string) string { return filepath.Join(path, "lock") }

// Take takes the folder for this process, or returns ErrInUse.
func Take(path string) (*Lock, error) {
	f, err := take(LockFile(path))
	if err != nil {
		return nil, err
	}
	return &Lock{f}, nil
}

// File is the file that is locked. Another process that has it open too, as a child of this one, shares the lock: the folder
// is free when all of them have closed it.
func (l *Lock) File() *os.File { return l.file }

// Unlock lets other wallets use the folder again.
func (l *Lock) Unlock() { _ = l.file.Close() }
