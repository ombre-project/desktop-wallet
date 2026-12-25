// Package guard runs the wallet's programs in a second process of the wallet, and stops them when it is asked to or when
// the first process is gone, however it went. The two talk over pipes, and the system closes those of a process that
// ends, even of one that was killed. The guard then stops every program in the right order, and ends too.
package guard

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"
)

// Program is one that the guard runs.
type Program struct {
	Name     string   `json:"name"`
	Path     string   `json:"path"`
	Args     []string `json:"args"`
	Env      []string `json:"env"` // NAME=value. What is secret goes here: other accounts can read Args, but not this
	Folder   string   `json:"folder"`
	Port     int      `json:"port"`     // of 127.0.0.1, where it listens from when it has started until it begins to stop, or 0
	Serves   string   `json:"serves"`   // the program that uses this one: when all are stopped, it is stopped first
	Patience int      `json:"patience"` // seconds that it may take to stop; after them it counts as hung, and is killed
	Holds    bool     `json:"holds"`    // it holds the lock on the wallet's folder too, until it ends
}

// Ending is how a program ended.
type Ending struct {
	Why    string   `json:"why"`    // such as "exit status 1", or "" when it ended well
	Killed bool     `json:"killed"` // it did not stop in time when it was asked to
	Lines  []string `json:"lines"`  // the last that it printed
}

// Report is what the guard says of a program: that it runs (Pid), that it did not start (Problem), or that it ended.
type Report struct {
	Name    string  `json:"name"`
	Pid     int     `json:"pid,omitempty"`
	Problem string  `json:"problem,omitempty"`
	Ending  *Ending `json:"ending,omitempty"`
}

// order is what the first process asks the guard for: one of the two.
type order struct {
	Start *Program `json:"start,omitempty"`
	Stop  string   `json:"stop,omitempty"` // the name of a program
}

// Guard is the second process, as the first one sees it.
type Guard struct {
	mu      sync.Mutex
	pipe    io.Closer
	orders  *json.Encoder
	closing bool
	ended   chan struct{}
	family  *family
}

// Start starts the second process, from the file of the first. It takes a share in lock, the lock on the wallet's folder,
// so that no other wallet uses the folder before everything has ended here. tell gets its reports, one after another;
// lost is called if it ends although nobody has closed it.
func Start(lock *os.File, tell func(Report), lost func()) (*Guard, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(self, "guard")
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	family, err := apart(cmd, lock)
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		family.end()
		return nil, err
	}
	family.begin(cmd.Process) // it has no orders yet, so nothing that it starts can be missing
	g := &Guard{pipe: in, orders: json.NewEncoder(in), ended: make(chan struct{}), family: family}
	go func() {
		reports := json.NewDecoder(out)
		for {
			var r Report
			if reports.Decode(&r) != nil {
				break // it has ended
			}
			tell(r)
		}
		_ = cmd.Wait()
		close(g.ended)
		g.mu.Lock()
		closing := g.closing
		g.mu.Unlock()
		if !closing {
			lost()
		}
	}()
	return g, nil
}

// Run starts a program. Whether that worked comes as a report.
func (g *Guard) Run(p Program) error { return g.send(order{Start: &p}) }

// Stop asks a program to stop. Its end comes as a report.
func (g *Guard) Stop(name string) error { return g.send(order{Stop: name}) }

func (g *Guard) send(o order) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closing {
		return errors.New("the wallet is being closed")
	}
	return g.orders.Encode(o)
}

// Left is a program whose guard is gone.
type Left struct {
	Pid      int
	Port     int // as in Program
	Patience time.Duration
}

// Clear stops programs whose guard is gone, and waits until they have ended.
func (g *Guard) Clear(left []Left) { g.family.clear(left) }

// Close stops all programs that still run, and waits until they and the guard have ended. After it nothing is left.
func (g *Guard) Close() {
	g.mu.Lock()
	if !g.closing {
		g.closing = true
		_ = g.pipe.Close()
	}
	g.mu.Unlock()
	<-g.ended
	g.family.end()
}
