package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"git.code.sf.net/p/ombre/desktop-wallet/internal/account"
	"git.code.sf.net/p/ombre/desktop-wallet/internal/folder"
	"git.code.sf.net/p/ombre/desktop-wallet/internal/guard"
	"git.code.sf.net/p/ombre/desktop-wallet/internal/nodes"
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

// configFile, in the folder run, tells the wallet program the login to its only node, the relay. It is there only until that
// program runs.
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
	second   *rpc.Client        // to the node, for what the wallet program asks it: some of its requests take long
	life     context.Context    // of the wallet's questions to it
	quiet    context.CancelFunc // ends them
	held     bool               // it has failed, and does not start again before somebody wants it to
}

func (p *program) isOn() bool  { return p.phase == starting || p.phase == running }
func (p *program) isOff() bool { return p.phase == looking || p.phase == missing || p.phase == stopped }

// again lets it start again after it has failed.
func (p *program) again() { p.held, p.problem, p.lines = false, "", nil }

// ended is for a program that does not run any more, or that did not start.
func (p *program) ended() {
	if p.quiet != nil {
		p.quiet()
	}
	for _, client := range []*rpc.Client{p.client, p.second} {
		if client != nil {
			go client.Close() // it waits for what is under way, and that ends too
		}
	}
	if !p.isOff() {
		p.phase = stopped
	}
	p.pid, p.port, p.client, p.second, p.life, p.quiet = 0, 0, nil, nil, nil, nil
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

// startNode starts the node on this computer, once the names of the other nodes that it is to know have been looked up.
func (a *app) startNode() {
	chain := a.chain()
	if a.peers == nil {
		a.findPeers(chain.Peers)
		return
	}
	chain.Peers, a.peers = a.peers.found, nil
	a.run(&a.node, func(port int) (guard.Program, error) {
		if _, err := os.Stat(chain.Folder); err != nil { // it was there when somebody chose it
			return guard.Program{}, fmt.Errorf("the folder %s is not there. Is its disk connected?", chain.Folder)
		}
		return a.setup.Node(port, a.node.login, chain), folder.Usable(chain.Folder)
	}, func(ctx context.Context, client *rpc.Client) (func(), error) {
		answer, err := a.network.Ask(ctx, client)
		return func() { a.ownRuns(answer, client) }, err
	})
}

func (a *app) startWallet() {
	config := a.in("run", configFile)
	a.run(&a.wallet, func(port int) (guard.Program, error) {
		p := a.setup.Wallet(port, a.wallet.login, a.relay.Port(), config, a.in("wallets"))
		return p, folder.Write(config, programs.Config(a.door))
	}, func(ctx context.Context, client *rpc.Client) (func(), error) {
		return func() { _ = os.Remove(config) }, client.Call(ctx, "get_version", nil, nil) // it has read the file by then
	})
}

// run starts a program with a new login, on a port of its own. Then it greets the program in the background until that
// answers, and does what greet has returned.
func (a *app) run(p *program, how func(port int) (guard.Program, error), greet func(context.Context, *rpc.Client) (func(), error)) {
	p.login = rpc.NewLogin()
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
	p.life, p.quiet = context.WithCancel(context.Background())
	a.log.Printf("%s starts on port %d", p.name, port)
	go func(life context.Context, client *rpc.Client) {
		for life.Err() == nil {
			once, enough := context.WithTimeout(life, 5*time.Second)
			then, err := greet(once, client)
			enough()
			if err == nil || errors.Is(err, nodes.ErrOther) {
				a.post(func() { a.answers(p, client, then, err) })
				return
			}
			select {
			case <-life.Done():
			case <-time.After(100 * time.Millisecond):
			}
		}
	}(p.life, p.client)
}

// ours refuses to talk to a program of another account that has taken the port, where the system says whose it is.
func ours(port int) error {
	if account.Listener(port) == account.Foreign {
		return errors.New("the program does not listen yet")
	}
	return nil
}

// answers comes when a program has answered for the first time. If the answer is not what it has to be, the program stops.
func (a *app) answers(p *program, client *rpc.Client, then func(), wrong error) {
	if p.client != client || p.phase != starting {
		return // it was stopped in the meantime
	}
	if wrong != nil {
		p.held, p.problem = true, nodes.Why(wrong)
		a.log.Printf("%s: %s", p.name, nodes.Brief(wrong))
		return
	}
	p.phase = running
	a.log.Printf("%s runs", p.name)
	then()
}

func (a *app) stop(p *program) {
	p.phase = stopping
	p.quiet()
	a.log.Printf("%s is asked to stop", p.name)
	if err := a.guard.Stop(p.name); err != nil {
		a.log.Printf("%s: %v", p.name, err)
	}
}

func (a *app) failed(p *program, why string, lines []string) {
	p.held, p.problem, p.lines = true, sentence(why), lines
	p.ended()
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
