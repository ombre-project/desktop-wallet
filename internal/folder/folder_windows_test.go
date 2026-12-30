package folder

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// A virus scanner opens a file that is new, and closes it again after a moment.
func TestReplaceWhileSomebodyReads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := Replace(path, []byte("one")); err != nil {
		t.Fatal(err)
	}
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	f, err := syscall.CreateFile(name, syscall.GENERIC_READ, syscall.FILE_SHARE_READ, nil, syscall.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, path+".other"); !busy(err) {
		t.Errorf("a file that is open can be renamed: %v", err)
	}
	time.AfterFunc(300*time.Millisecond, func() { _ = syscall.CloseHandle(f) })
	if err := Replace(path, []byte("two")); err != nil {
		t.Error(err)
	}
	if data, err := os.ReadFile(path); string(data) != "two" {
		t.Errorf("%q %v", data, err)
	}
}
