package app

import (
	"context"
	"errors"
	"os"
	"time"

	"git.code.sf.net/p/ombre/desktop-wallet/internal/account"
	"git.code.sf.net/p/ombre/desktop-wallet/internal/folder"
	"git.code.sf.net/p/ombre/desktop-wallet/internal/guard"
	"git.code.sf.net/p/ombre/desktop-wallet/internal/programs"
	"git.code.sf.net/p/ombre/desktop-wallet/internal/rpc"
)

type phase string

const (
	looking  phase = "" // for the program's file and its version
	missing  phase = "missing"
	stopped  phase = "stopped"
	starting phase = "starting"
	running  phase = "running"
	stopping phase = "stopping"
)

// configFile, in the folder run, tells the wallet program the node's login. It is there only while that program starts.
const configFile = "wallet-rpc.conf"

// program is one of Ombre's programs, as the loop sees it.
type program struct {
	name     string
	version  string
	phase    phase
	problem  string   // what went wrong, as a sentence, or ""
	lines    []string // the last that it printed before that
	pid      int
	patience time.Duration
	port     int
	login    rpc.Login
	client   *rpc.Client
	settle   context.CancelFunc // ends the wait for its first answer
}

func (p *program) isOn() bool  { return p.phase == starting || p.phase == running }
func (p *program) isOff() bool { return p.phase == looking || p.phase == missing || p.phase == stopped }

func (p *program) forget() { p.problem, p.lines = "", nil }

// ended is for a program that does not run any more, or that did not start.
func (p *program) ended() {
	if p.settle != nil {
		p.settle()
	}
	if p.client != nil {
		p.client.Close()
	}
	if !p.isOff() {
		p.phase = stopped
	}
	p.pid, p.port, p.client, p.settle = 0, 0, nil, nil
}

// look finds out whether a program is there, and its version.
func (a *app) look(p *program) {
	path, name := programs.Path(a.Programs, p.name), p.name
	go func() {
		version, err := programs.Version(context.Background(), path)
		if err == nil {
			err = programs.Takes(path, a.Folder)
		}
		a.post(func() {
			p.phase, p.version = stopped, version
			if err != nil {
				p.phase, p.problem = missing, sentence(err.Error())
				a.log.Printf("%s: %v", path, err)
				return
			}
			a.log.Printf("%s is version %s", name, version)
		})
	}()
}

func (a *app) startNode() {
	a.node.login = rpc.NewLogin()
	a.run(&a.node, func(port int) (guard.Program, error) { return a.setup.Node(port, a.node.login), nil })
}

func (a *app) startWallet() {
	a.wallet.login = rpc.NewLogin()
	a.run(&a.wallet, func(port int) (guard.Program, error) {
		config := a.in("run", configFile)
		p := a.setup.Wallet(port, a.wallet.login, a.node.port, config, a.in("wallets"))
		return p, folder.Write(config, programs.Config(a.node.login))
	})
}

// run starts a program on a port of its own, and waits in the background until it answers.
func (a *app) run(p *program, how func(port int) (guard.Program, error)) {
	port, err := programs.FreePort()
	var g guard.Program
	if err == nil {
		g, err = how(port)
	}
	if err == nil {
		err = a.guard.Run(g)
	}
	if err != nil {
		a.failed(p, err.Error(), nil)
		return
	}
	p.phase, p.port, p.patience = starting, port, time.Duration(g.Patience)*time.Second
	p.client = rpc.New(port, p.login, ours)
	ctx, stop := context.WithCancel(context.Background())
	p.settle = stop
	a.log.Printf("%s starts on port %d", p.name, port)
	go func(client *rpc.Client) {
		for ctx.Err() == nil {
			once, enough := context.WithTimeout(ctx, 5*time.Second)
			err := client.Call(once, "get_version", nil, nil)
			enough()
			if err == nil {
				a.post(func() { a.answers(p, client) })
				return
			}
			select {
			case <-ctx.Done():
			case <-time.After(100 * time.Millisecond):
			}
		}
	}(p.client)
}

// ours refuses to talk to a program of another account that has taken the port, where the system says whose it is.
func ours(port int) error {
	if account.Listener(port) == account.Foreign {
		return errors.New("the program does not listen yet")
	}
	return nil
}

// answers comes when a program has answered for the first time.
func (a *app) answers(p *program, client *rpc.Client) {
	if p.client != client || p.phase != starting {
		return // it was stopped in the meantime
	}
	p.phase = running
	a.log.Printf("%s runs", p.name)
	if p == &a.wallet {
		_ = os.Remove(a.in("run", configFile)) // it has read it
	}
}

func (a *app) stop(p *program) {
	p.phase = stopping
	p.settle()
	a.log.Printf("%s is asked to stop", p.name)
	if err := a.guard.Stop(p.name); err != nil {
		a.log.Printf("%s: %v", p.name, err)
	}
}

func (a *app) failed(p *program, why string, lines []string) {
	p.problem, p.lines = sentence(why), lines
	p.ended()
	a.wanted = false
	a.log.Printf("%s: %s", p.name, why)
	for _, line := range lines {
		a.log.Printf("%s said: %s", p.name, line)
	}
	if a.leaving {
		a.Say(p.name + ": " + sentence(why))
	}
}

// toldOf takes a report of the guard on one of Ombre's programs.
func (a *app) toldOf(p *program, r guard.Report) {
	switch {
	case r.Pid != 0:
		p.pid = r.Pid
	case r.Problem != "":
		a.failed(p, "it did not start: "+r.Problem, nil)
	case p.phase != stopping:
		why := r.Ending.Why
		if why == "" {
			why = "it gave no reason"
		}
		a.failed(p, "it stopped by itself ("+why+")", r.Ending.Lines)
	case r.Ending.Killed:
		a.failed(p, "it did not stop in time, and was ended by force", r.Ending.Lines)
	case r.Ending.Why != "":
		a.failed(p, "it ended with an error while it was stopping ("+r.Ending.Why+")", r.Ending.Lines)
	default:
		p.ended()
		a.log.Printf("%s has stopped", p.name)
	}
}
