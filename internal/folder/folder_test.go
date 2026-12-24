package folder

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestPrivate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a", "b")
	for range 2 { // made, then found
		if err := Private(path); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(path, "file")
	if err := Write(file, []byte("one")); err != nil {
		t.Fatal(err)
	}
	if err := Private(file); err == nil {
		t.Error("a file passes for a folder")
	}
	if runtime.GOOS == "windows" {
		return
	}
	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0o700 {
		t.Errorf("a new folder is %v", info.Mode())
	}
	link, open := filepath.Join(path, "link"), filepath.Join(path, "open")
	if err := errors.Join(os.Symlink(filepath.Join(path, ".."), link), os.Mkdir(open, 0o700), os.Chmod(open, 0o750)); err != nil {
		t.Fatal(err)
	}
	if err := Private(link); err != nil {
		t.Errorf("a link to a private folder: %v", err)
	}
	if err := Private(open); err == nil {
		t.Error("a folder that others can look into passes for a private one")
	}
	if info, _ := os.Stat(open); info.Mode().Perm() != 0o750 {
		t.Errorf("the wallet has changed a folder that it did not make: %v", info.Mode())
	}
}

func TestWrite(t *testing.T) {
	folder := t.TempDir()
	path, other := filepath.Join(folder, "file"), filepath.Join(folder, "other")
	if err := os.WriteFile(path, []byte("an old file that everybody can read"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(path, other); err != nil {
		t.Fatal(err)
	}
	if err := Write(path, []byte("secret")); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	old, _ := os.ReadFile(other)
	info, _ := os.Stat(path)
	if string(data) != "secret" || string(old) == "secret" || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("%q, %q, %v", data, old, info.Mode())
	}
}

func TestTake(t *testing.T) {
	folder := t.TempDir()
	first, err := Take(folder)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Take(folder); !errors.Is(err, ErrInUse) {
		t.Fatalf("a second wallet: %v", err)
	}
	first.Unlock()
	again, err := Take(folder)
	if err != nil {
		t.Fatalf("after the first one: %v", err)
	}
	again.Unlock()
}
