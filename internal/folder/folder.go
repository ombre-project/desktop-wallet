// Package folder makes the wallet's folders and files, which only its own account can read, and sees to it that one
// wallet at a time uses a folder.
package folder

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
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

// Write writes a file that only this account can read, in place of one that may be there.
func Write(path string, data []byte) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Close())
}

// Lock keeps other wallets out of a folder until Unlock, or until the system does that because this process has ended.
type Lock struct{ file *os.File }

// Take takes the folder for this process, or returns ErrInUse.
func Take(path string) (*Lock, error) {
	f, err := os.OpenFile(filepath.Join(path, "lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lock(f); err != nil {
		_ = f.Close()
		return nil, err
	}
	return &Lock{f}, nil
}

// File is the file that is locked. Another process that has it open too, as a child of this one, shares the lock (on Linux
// and macOS): the folder is free when all of them have closed it.
func (l *Lock) File() *os.File { return l.file }

// Unlock lets other wallets use the folder again.
func (l *Lock) Unlock() { _ = l.file.Close() }
