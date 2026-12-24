//go:build unix

package folder

import (
	"os"
	"syscall"
	"testing"
)

// stranger is a private folder of another account.
type stranger struct{ os.FileInfo }

func (s stranger) Sys() any {
	stat := *s.FileInfo.Sys().(*syscall.Stat_t)
	stat.Uid++
	return &stat
}

func TestFolderOfAnotherAccount(t *testing.T) {
	path := t.TempDir()
	if err := os.Chmod(path, 0o700); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := check(path, info); err != nil {
		t.Errorf("a private folder of this account: %v", err)
	}
	if err := check(path, stranger{info}); err == nil {
		t.Error("a folder of another account passes for a private one")
	}
}
