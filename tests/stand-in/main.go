// This program stands in for a browser, in the checks that run on Linux, macOS and Windows (tests/anywhere.py). The wallet
// starts it, as --browser says. It shows nothing. It writes down how it was started, starts a helper, as browsers do, and
// runs until the check lets it go, or until the wallet asks it to end, or ends it.
//
// The helper goes on when the browser has ended, whatever it is asked: somebody has to end it. If the check wants a better
// one (HELPER=good), it ends with the browser, as those of real browsers do when all goes well.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "helper" {
		signal.Ignore(os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
		_, _ = io.Copy(io.Discard, os.Stdin) // until the browser has ended
		if os.Getenv("HELPER") != "good" {
			time.Sleep(10 * time.Minute)
		}
		return
	}
	asked := make(chan os.Signal, 1)
	signal.Notify(asked, os.Interrupt, syscall.SIGTERM)
	folder := os.Getenv("STAND_IN")
	if again, err := begin(folder); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	} else if again { // the browser that runs already opens the window
		return
	}
	for {
		select {
		case <-asked:
			return
		case <-time.After(20 * time.Millisecond):
			if _, err := os.Stat(filepath.Join(folder, "go")); err == nil {
				return
			}
		}
	}
}

// begin writes down the process and its options, in start-1.json, or in start-2.json when it is started again.
func begin(folder string) (again bool, err error) {
	data, err := json.Marshal(map[string]any{"pid": os.Getpid(), "options": os.Args[1:]})
	if err != nil {
		return false, err
	}
	for n := 1; ; n++ {
		f, err := os.OpenFile(filepath.Join(folder, fmt.Sprintf("start-%d.json", n)), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if os.IsExist(err) {
			continue
		}
		if err != nil {
			return false, err
		}
		if n == 1 {
			self, err := os.Executable()
			if err != nil {
				return false, err
			}
			helper := exec.Command(self, "helper")
			if _, err := helper.StdinPipe(); err != nil {
				return false, err
			}
			if err := helper.Start(); err != nil {
				return false, err
			}
		}
		_, err = f.Write(data)
		return n > 1, err
	}
}
