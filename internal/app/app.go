// Package app is the wallet: it opens the window, runs Ombre's programs, and closes everything together.
//
// All that changes happens in one place, the loop: whatever comes in, from the page, the guard, the system or a clock,
// waits there for its turn. After each of these events advance does what comes next, and the page is shown the result.
package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"git.code.sf.net/p/ombre/desktop-wallet/internal/bridge"
	"git.code.sf.net/p/ombre/desktop-wallet/internal/browser"
	"git.code.sf.net/p/ombre/desktop-wallet/internal/folder"
	"git.code.sf.net/p/ombre/desktop-wallet/internal/guard"
	"git.code.sf.net/p/ombre/desktop-wallet/internal/programs"
)

const (
	// The page's connection ends when its window is closed, and also for a moment when the page is loaded again. If the
	// browser goes on running, as it does on macOS without a window, this is how long the wallet waits for the page.
	windowBack = 10 * time.Second
	// A browser that is started for the first time can take a while, or ask something first.
	windowComes = 2 * time.Minute
	// Another start of the wallet waits this long for the one before to finish: a node may take minutes to stop.
	folderFree = 10 * time.Minute

	largestLog = 1 << 20
)

// Options are what the wallet is started with.
type Options struct {
	Version  string
	Network  string // one of programs.Networks
	Offline  bool   // Ombre's programs connect to no other computer
	Folder   string // where the wallet keeps its files, or "" for the usual place; test networks have their own in it
	Programs string // where Ombre's programs are, or "" for the folder of the wallet's own file
	Browser  string // a name or a path, or "" for the first that is installed
	Page     fs.FS
	Say      func(string) // tells something to a person at a terminal
}

type app struct {
	Options
	setup   programs.Setup
	log     *log.Logger
	lock    *folder.Lock
	guard   *guard.Guard
	bridge  *bridge.Bridge
	browser browser.Browser
	profile string // of the browser

	events chan func()
	done   chan struct{} // closed when the loop has ended and takes no more events

	// The loop only uses these.
	node, wallet, tool program
	wanted             bool // the programs are to run
	window             window
	leaving            bool
	lost               bool // the guard is gone, and nobody starts or stops programs any more
	over               bool
	code               int // that the wallet ends with
}

// Run runs the wallet until it is closed, and returns the code to end with.
func Run(o Options) int {
	a := &app{Options: o, events: make(chan func(), 64), done: make(chan struct{})}
	err := a.open()
	if err == nil {
		a.loop()
	} else if errors.Is(err, errShown) {
		o.Say("The wallet is running already. It has opened another window.")
	} else {
		o.Say(sentence(err.Error()))
		a.code = 1
	}
	a.close()
	return a.code
}

// errShown says that the wallet that runs already has opened a window, and this one has nothing left to do.
var errShown = errors.New("the wallet that is running has opened a window")

func (a *app) open() error {
	if runtime.GOOS != "windows" && os.Getuid() == 0 {
		return errors.New("do not run the wallet as root: browsers refuse that, and it needs no rights but your own")
	}
	if err := a.folders(); err != nil {
		return err
	}
	if err := a.take(); err != nil {
		return err
	}
	if err := a.openLog(); err != nil {
		return err
	}
	a.log.Printf("Ombre wallet %s, %s, %s/%s", a.Version, a.Network, runtime.GOOS, runtime.GOARCH)
	a.node, a.wallet, a.tool = program{name: programs.Node}, program{name: programs.Wallet}, program{name: programs.Tool}
	var err error
	if a.browser, err = browser.Find(a.Browser); err != nil {
		return err
	}
	if a.profile, err = a.browser.Profile(a.Folder); err != nil {
		return err
	}
	a.watchSignals()
	a.guard, err = guard.Start(a.lock.File(), func(r guard.Report) { a.post(func() { a.told(r) }) }, func() { a.post(a.guardLost) })
	if err != nil {
		return err
	}
	if a.bridge, err = bridge.New(a.Page, a, a.log); err != nil {
		return err
	}
	go a.bridge.Serve()
	if err := a.canBeAsked(); err != nil {
		return err
	}
	if err := a.browser.Prepare(a.profile, a.bridge.Address()); err != nil {
		return err
	}
	if err := a.openWindow(); err != nil {
		return err
	}
	a.after(windowComes, func() {
		if !a.window.seen {
			a.leave("The browser has not opened the wallet in two minutes.", 1)
		}
	})
	for _, p := range []*program{&a.node, &a.wallet, &a.tool} {
		a.look(p)
	}
	return nil
}

// folders fills in the wallet's folders and makes them.
func (a *app) folders() error {
	var err error
	if a.Folder == "" {
		if a.Folder, err = usualFolder(); err != nil {
			return err
		}
	}
	if a.Programs == "" {
		self, err := os.Executable()
		if err != nil {
			return err
		}
		if self, err = filepath.EvalSymlinks(self); err != nil {
			return err
		}
		a.Programs = filepath.Dir(self)
	}
	for _, path := range []*string{&a.Folder, &a.Programs} {
		if *path, err = filepath.Abs(*path); err != nil {
			return err
		}
	}
	if a.Network != "mainnet" { // nothing gets mixed up, and wallets of two networks can be open at once
		a.Folder = a.in(a.Network)
	}
	a.setup = programs.Setup{Programs: a.Programs, Folder: a.Folder, Network: a.Network, Offline: a.Offline}
	for _, name := range []string{"", "logs", "node", "run", "wallets"} {
		if err := folder.Private(a.in(name)); err != nil {
			return err
		}
	}
	return nil
}

func (a *app) in(names ...string) string {
	return filepath.Join(append([]string{a.Folder}, names...)...)
}

// usualFolder is where programs keep their files on this system.
func usualFolder() (string, error) {
	if runtime.GOOS == "windows" {
		if local := os.Getenv("LocalAppData"); local != "" {
			return filepath.Join(local, "Ombre Wallet"), nil
		}
		return "", errors.New("the wallet does not know where to keep its files: name a folder with --folder")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "Application Support", "Ombre Wallet"), nil
	}
	if data := os.Getenv("XDG_DATA_HOME"); filepath.IsAbs(data) {
		return filepath.Join(data, "ombre-wallet-gui"), nil
	}
	return filepath.Join(home, ".local", "share", "ombre-wallet-gui"), nil
}

// asking is what another start of the wallet needs to ask this one for a window. Only this account can read the file.
type asking struct {
	Address string `json:"address"`
	Secret  string `json:"secret"`
}

func (a *app) canBeAsked() error {
	data, err := json.Marshal(asking{a.bridge.Address(), a.bridge.Knock()})
	if err != nil {
		return err
	}
	return folder.Write(a.in("run", "wallet.json"), data)
}

// take takes the wallet's folder. If another wallet has it, that one is asked to open a window. If it does not, it is
// about to end, or it was killed and its programs are still stopping: then this one waits. On macOS it may have to ask
// them first.
func (a *app) take() error {
	told, asked := false, map[int]bool{}
	for end, n := time.Now().Add(folderFree), 0; ; n++ {
		var err error
		if a.lock, err = folder.Take(a.Folder); !errors.Is(err, folder.ErrInUse) {
			return err
		}
		var other asking
		if data, err := os.ReadFile(a.in("run", "wallet.json")); err == nil && json.Unmarshal(data, &other) == nil &&
			bridge.Ask(other.Address, other.Secret) == nil {
			return errShown
		}
		if time.Now().After(end) {
			return err
		}
		if !told {
			a.Say("The wallet that ran before is still being closed. This one starts when that is done.")
			told = true
		}
		time.Sleep(200 * time.Millisecond)
		if n%10 == 0 {
			guard.AskOrphans(folder.LockFile(a.Folder), asked, programs.Wallet, programs.Node)
		}
	}
}

func (a *app) openLog() error {
	path := a.in("logs", "wallet.log")
	if info, err := os.Stat(path); err == nil && info.Size() > largestLog {
		if err := os.Rename(path, path+".old"); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	a.log = log.New(f, "", log.LstdFlags) // the system closes it: it takes lines until the very end
	return nil
}

// close ends what open has started, in whatever state that is.
func (a *app) close() {
	if a.bridge != nil {
		a.bridge.Close()
	}
	if a.guard != nil {
		a.guard.Close()
	}
	if a.lock == nil {
		return // the folder belongs to another wallet
	}
	for _, name := range []string{"wallet.json", configFile} {
		_ = os.Remove(a.in("run", name))
	}
	if a.profile != "" {
		if err := browser.Remove(a.profile); err != nil {
			a.log.Printf("the browser's folder is not removed: %v", err)
		}
	}
	if a.log != nil {
		a.log.Printf("closed, code %d", a.code)
	}
	a.lock.Unlock()
}

// ------------------------------------------------------------------------------------------------ the loop

// post hands something to do to the loop.
func (a *app) post(do func()) {
	select {
	case a.events <- do:
	case <-a.done:
	}
}

func (a *app) after(d time.Duration, do func()) *time.Timer {
	return time.AfterFunc(d, func() { a.post(do) })
}

func (a *app) loop() {
	for !a.over {
		(<-a.events)()
		for a.advance() {
		}
		a.show()
	}
	close(a.done)
}

// advance does what comes next, one step at a time, and says whether there may be more to do at once. Programs start one
// after another, the node first, and stop in the opposite order. When the wallet is left, the window goes last.
func (a *app) advance() bool {
	run := a.wanted && !a.leaving
	switch {
	case a.lost || a.over:
	case run && a.node.phase == stopped:
		a.startNode()
		return true
	case run && a.node.phase == running && a.wallet.phase == stopped:
		a.startWallet()
		return true
	case !run && a.wallet.isOn():
		a.stop(&a.wallet)
		return true
	case !run && a.wallet.isOff() && a.node.isOn():
		a.stop(&a.node)
		return true
	case a.leaving && a.wallet.isOff() && a.node.isOff():
		a.closeWindow()
	}
	return false
}

// leave begins to close the wallet. The first reason counts.
func (a *app) leave(why string, code int) {
	if a.leaving {
		return
	}
	a.leaving, a.code = true, code
	a.log.Printf("closing: %s", why)
	if code != 0 {
		a.Say(why)
	}
	if a.node.isOn() || a.wallet.isOn() {
		a.Say("Closing: Ombre's programs store what they have. This can take a moment.")
	}
}

func (a *app) watchSignals() {
	signals := make(chan os.Signal, 8)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGPIPE)
	go func() {
		for s := range signals {
			if s != syscall.SIGPIPE { // that is only a terminal that nobody reads any more
				a.post(func() { a.leave("the system asked for it ("+s.String()+")", 0) })
			}
		}
	}()
}

// guardLost comes when the guard has ended although nobody asked it to. Its programs have been asked to stop, by the
// system or here; the wallet waits for them and ends too.
func (a *app) guardLost() {
	a.lost = true
	a.leave("The wallet's second process has stopped. The wallet closes; Ombre's programs were asked to store what they have.", 1)
	var left []guard.Left
	for _, p := range []*program{&a.node, &a.wallet} {
		if p.pid != 0 {
			left = append(left, guard.Left{Pid: p.pid, Port: p.port, Patience: p.patience})
		}
		p.ended()
	}
	for _, pid := range a.window.browsers {
		left = append(left, guard.Left{Pid: pid, Patience: browserPatience * time.Second})
	}
	go func() {
		a.guard.Clear(left)
		a.post(func() { a.over = true })
	}()
}

// told takes a report of the guard.
func (a *app) told(r guard.Report) {
	switch p := map[string]*program{programs.Node: &a.node, programs.Wallet: &a.wallet}[r.Name]; {
	case p != nil:
		a.toldOf(p, r)
	default:
		a.toldOfBrowser(r)
	}
}

// ------------------------------------------------------------------------------------------------ what the page asks for

// Call does what the page asks for (bridge.Host).
func (a *app) Call(name string, _ json.RawMessage) (any, error) {
	call := map[string]func() error{
		"start": a.start,
		"stop":  func() error { a.wanted = false; return nil },
		"quit":  func() error { a.leave("the page asked for it", 0); return nil },
	}[name]
	if call == nil {
		return nil, fmt.Errorf("This wallet does not know what %q is.", name)
	}
	answer := make(chan error, 1)
	a.post(func() { answer <- call() })
	select {
	case err := <-answer:
		return nil, err
	case <-a.done:
		return nil, errors.New("The wallet is closed.")
	}
}

func (a *app) start() error {
	switch {
	case a.leaving:
		return errors.New("The wallet is being closed.")
	case !a.Offline:
		return errors.New("This version starts Ombre's programs only when the wallet was started with --offline.")
	}
	for _, p := range []*program{&a.node, &a.wallet} {
		if p.phase == looking || p.phase == missing {
			return fmt.Errorf("The wallet needs %s for this.", p.name)
		}
	}
	a.node.forget()
	a.wallet.forget()
	a.wanted = true
	return nil
}

// state is what the page shows.
type state struct {
	Version  string  `json:"version"`
	Network  string  `json:"network"`
	Offline  bool    `json:"offline"`
	Folder   string  `json:"folder"` // with Ombre's programs
	Wanted   bool    `json:"wanted"`
	Leaving  bool    `json:"leaving"`
	Programs []shown `json:"programs"`
}

type shown struct {
	Name    string   `json:"name"`
	Version string   `json:"version"`
	Phase   phase    `json:"phase"`
	Problem string   `json:"problem"`
	Lines   []string `json:"lines"`
}

func (a *app) show() {
	s := state{Version: a.Version, Network: a.Network, Offline: a.Offline, Folder: a.Programs, Wanted: a.wanted, Leaving: a.leaving}
	for _, p := range []*program{&a.node, &a.wallet, &a.tool} {
		s.Programs = append(s.Programs, shown{p.name, p.version, p.phase, p.problem, append([]string{}, p.lines...)})
	}
	a.bridge.Show(s)
}

// sentence makes a sentence out of an error's text.
func sentence(text string) string {
	if text == "" {
		return ""
	}
	text = strings.ToUpper(text[:1]) + text[1:]
	if !strings.HasSuffix(text, ".") {
		text += "."
	}
	return text
}
