package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"git.code.sf.net/p/ombre/desktop-wallet/internal/browser"
	"git.code.sf.net/p/ombre/desktop-wallet/internal/folder"
	"git.code.sf.net/p/ombre/desktop-wallet/internal/guard"
)

const (
	browserPatience = 10           // seconds that it may take to end: it has nothing to store
	startPage       = "start.html" // in the browser's folder, which every browser may look into, whatever it is kept in
)

// window is the wallet's window. The page's connection tells whether it is open: a browser can run on without a window,
// and it can end for another one that takes over.
type window struct {
	opened   int            // how many times a browser was started
	browsers map[string]int // those that run: name and process
	pages    int            // connections of the page
	seen     bool           // the page has connected once
	back     *time.Timer    // runs while the wallet waits for the page to connect again
	closing  bool
}

// openWindow starts the browser with a page that brings it the code for the wallet. When a browser runs already, it gets
// that page from the new one, and shows it in another window; the one before loses the wallet (package bridge).
func (a *app) openWindow() error {
	w := &a.window
	path := filepath.Join(a.profile, startPage)
	if err := folder.Write(path, a.bridge.Open()); err != nil {
		return err
	}
	w.opened++
	return a.guard.Run(guard.Program{
		Name:     fmt.Sprintf("browser %d", w.opened),
		Path:     a.browser.Path,
		Args:     a.browser.Args(a.profile, browser.Page(path), a.bridge.Address(), len(w.browsers) > 0),
		Env:      a.browser.Env(a.profile),
		Folder:   a.profile,
		Patience: browserPatience,
	})
}

// toldOfBrowser takes a report of the guard on a browser.
func (a *app) toldOfBrowser(r guard.Report) {
	w := &a.window
	if r.Pid != 0 {
		if w.browsers == nil {
			w.browsers = map[string]int{}
		}
		w.browsers[r.Name] = r.Pid
		a.log.Printf("%s starts: %s", r.Name, a.browser.Path)
		return
	}
	delete(w.browsers, r.Name)
	why := r.Problem
	if r.Ending != nil {
		why = r.Ending.Why
		if n := len(r.Ending.Lines); n > 0 && why != "" {
			why += "; it said last: " + r.Ending.Lines[n-1]
		}
	}
	a.log.Printf("%s ended: %s", r.Name, why)
	switch {
	case len(w.browsers) > 0:
	case w.seen && w.pages == 0:
		a.leave("the window was closed", 0)
	case w.seen: // the page's connection ends in a moment
	case why != "":
		a.leave(sentence("the browser "+a.browser.Path+" did not show the wallet: "+why), 1)
		if noDesktop() {
			a.Say("There is no desktop session here in which a window could open: DISPLAY and WAYLAND_DISPLAY are not set.")
		}
	default:
		a.after(windowBack, func() {
			if !w.seen {
				a.leave("The browser "+a.browser.Path+" ended before it showed the wallet.", 1)
			}
		})
	}
}

func noDesktop() bool {
	return runtime.GOOS == "linux" && os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == ""
}

// Window takes note that the page has connected, or that its connection is gone (bridge.Host).
func (a *app) Window(open bool) {
	a.post(func() {
		w := &a.window
		if open {
			w.pages++
			w.seen = true
			if w.back != nil {
				w.back.Stop()
			}
			if !a.bridge.Expects() { // the code in it is used. Otherwise it is for another window, which is still to read it
				_ = os.Remove(filepath.Join(a.profile, startPage))
			}
			return
		}
		w.pages--
		switch {
		case w.pages > 0:
		case len(w.browsers) == 0:
			a.leave("the window was closed", 0)
		default:
			w.back = a.after(windowBack, func() {
				if w.pages == 0 {
					a.leave("the window was closed", 0)
				}
			})
		}
	})
}

// Again opens another window, because the wallet was started again (bridge.Host).
func (a *app) Again() error {
	answer := make(chan error, 1)
	a.post(func() {
		if a.leaving {
			answer <- errors.New("the wallet is being closed")
			return
		}
		a.log.Printf("the wallet was started again")
		answer <- a.openWindow()
	})
	select {
	case err := <-answer:
		return err
	case <-a.done:
		return errors.New("the wallet is closed")
	}
}

// closeWindow tells the page that the wallet is closed, and ends the browser if it still runs.
func (a *app) closeWindow() {
	w := &a.window
	if len(w.browsers) == 0 {
		a.over = true
		return
	}
	if w.closing {
		return
	}
	w.closing = true
	a.bridge.End()
	for name := range w.browsers {
		_ = a.guard.Stop(name)
	}
}
