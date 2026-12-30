//go:build unix

package folder

import (
	"errors"
	"os"
	"syscall"
)

func mine(info os.FileInfo) bool {
	s, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(s.Uid) == os.Getuid()
}

func closed(info os.FileInfo) bool { return info.Mode().Perm()&0o077 == 0 }
func open(info os.FileInfo) bool   { return info.Mode().Perm()&0o002 != 0 }
func busy(error) bool              { return false }

// take opens a file and locks it.
func take(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			err = ErrInUse
		}
		return nil, err
	}
	return f, nil
}
