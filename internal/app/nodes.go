package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"git.code.sf.net/p/ombre/desktop-wallet/internal/folder"
	"git.code.sf.net/p/ombre/desktop-wallet/internal/nodes"
	"git.code.sf.net/p/ombre/desktop-wallet/internal/programs"
	"git.code.sf.net/p/ombre/desktop-wallet/internal/rpc"
	"git.code.sf.net/p/ombre/desktop-wallet/internal/settings"
)

const (
	settingsFile = "settings.json"

	nextRound = 30 * time.Second // after it, the nodes of others are asked again
	nextLook  = 2 * time.Second  // after it, the node on this computer is
	nextTry   = time.Minute      // after it, names that were not found are looked up again

	namePatience = 10 * time.Second // with the name server

	ownPatience = 60 * time.Second // while the node on this computer loads blocks, it sometimes has no time for an answer
)

// source is a node that the wallet program can get its blocks from: the one on this computer, or one of the list.
//
// The node on this computer comes before all others, once it has all blocks. Then the first of the list that has all blocks
// is used, and nobody asks those after it. A node that is still loading blocks is better than none.
type source struct {
	address nodes.Address // of one of the list
	proxy   string        // that its client was made with
	on      bool
	client  *nodes.Client // for one of the list
	caller  nodes.Caller  // for the wallet's own questions
	sender  rpc.Sender    // for those of the wallet program
	asking  bool
	round   int           // the last one in which it was asked
	answer  *nodes.Answer // the last one, as long as it counts
	problem string        // why there is none, as a sentence
}

func (s *source) isReady() bool { return s.answer != nil && s.answer.Ready }

// loadSettings reads the settings when the wallet starts. What is wrong with them does not keep it from starting.
func (a *app) loadSettings() error {
	path := a.in(settingsFile)
	s, problems, err := settings.Load(path, a.network)
	switch {
	case errors.Is(err, settings.ErrBroken):
		a.log.Print(err)
		if err := os.Rename(path, path+".old"); err != nil {
			return err
		}
		a.notice = "The wallet's settings could not be read, and are as they were at first. The file is kept as " + path + ".old."
	case err != nil:
		return err
	case len(problems) > 0:
		for _, problem := range problems {
			a.log.Printf("settings: %v", problem)
		}
		a.notice = "A part of the wallet's settings is not right, and is left out. The file " + a.in("logs", "wallet.log") + " says which."
	}
	a.settings = s
	a.list()
	return nil
}

// adopt takes and stores new settings.
func (a *app) adopt(next settings.Settings) error {
	before := a.settings
	begins := next.Own.On && !before.Own.On
	switch {
	case a.leaving:
		return errors.New("The wallet is being closed.")
	case begins && (a.node.phase == looking || a.node.phase == missing):
		return fmt.Errorf("The wallet needs %s for this.", a.node.name)
	}
	if err := next.Store(a.in(settingsFile)); err != nil {
		a.log.Printf("the settings are not stored: %v", err)
		return errors.New("The settings could not be stored. Is the disk full?")
	}
	a.settings = next
	if other := !sameChain(before.Own, next.Own); next.Own.On != before.Own.On || other {
		a.stale = other && a.node.isOn() // it stops, and starts again with the new settings
		a.node.again()
	}
	a.list()
	a.turn()
	for i, node := range next.Nodes { // whoever adds a node wants to know what it says, also if it is not needed now
		if known := slices.Contains(before.Nodes, node); !known && a.mayAsk(a.others[i]) {
			a.ask(a.others[i])
		}
	}
	return nil
}

func sameChain(a, b settings.Own) bool {
	return a.Folder == b.Folder && a.Prune == b.Prune && slices.Equal(a.Peers, b.Peers)
}

// list makes the sources for the list of the settings. Those that were there before keep what is known of them.
func (a *app) list() {
	var all []*source
	for _, node := range a.settings.Nodes {
		at := slices.IndexFunc(a.others, func(s *source) bool {
			return s.address.String() == node.Address && s.proxy == a.settings.Proxy
		})
		var s *source
		if at >= 0 {
			s = a.others[at]
		} else {
			address, _ := nodes.ParseAddress(node.Address, a.network.RPC) // without an error: the settings have such ones only
			client := nodes.NewClient(address, a.settings.Proxy)
			s = &source{address: address, proxy: a.settings.Proxy, client: client, caller: client, sender: client}
		}
		if s.on = node.On; !s.on {
			s.answer, s.problem = nil, ""
		}
		all = append(all, s)
	}
	for _, s := range a.others {
		if !slices.Contains(all, s) {
			s.client.Close()
		}
	}
	a.others = all
}

// mayAsk says whether the wallet may talk to a node of the list.
func (a *app) mayAsk(s *source) bool { return s.on && (!a.Offline || s.address.Place == nodes.Here) }

// turn begins a new round: the nodes of the list are asked again, from the top, until one has all blocks.
func (a *app) turn() {
	a.round++
	a.next()
}

// rounds has a round begin again and again.
func (a *app) rounds() {
	a.turn()
	a.after(nextRound, a.rounds)
}

func (a *app) next() {
	if a.leaving || a.ownIsReady() {
		return // nobody else needs to know that the wallet is open
	}
	for _, s := range a.others {
		switch {
		case !a.mayAsk(s):
		case s.asking:
			return
		case s.round != a.round:
			a.ask(s)
			return
		case s.isReady():
			return
		}
	}
}

// askAll asks all nodes of the list at once.
func (a *app) askAll() {
	a.round++
	for _, s := range a.others {
		if a.mayAsk(s) {
			a.ask(s)
		}
	}
}

func (a *app) ask(s *source) {
	if s.round = a.round; s.asking {
		return
	}
	s.asking = true
	go func() {
		ctx, enough := context.WithTimeout(context.Background(), s.client.Patience())
		defer enough()
		answer, err := a.network.Ask(ctx, s.caller)
		a.post(func() {
			s.asking, s.round = false, a.round // another round may have begun: then it had its turn in that one
			if !s.on {
				return // it was switched off in the meantime
			}
			before := s.problem
			if s.answer, s.problem = &answer, ""; err != nil {
				s.answer, s.problem = nil, nodes.Why(err)
			}
			switch {
			case s.problem == before:
			case err != nil:
				a.log.Printf("%s: %s", s.address, nodes.Brief(err))
			default:
				a.log.Printf("%s answers", s.address)
			}
			a.next()
		})
	}()
}

// ownRuns comes with the first answer of the node on this computer.
func (a *app) ownRuns(answer nodes.Answer, client *rpc.Client) {
	a.node.second = rpc.New(a.node.port, a.node.login, ours)
	a.own = source{answer: &answer, caller: client, sender: a.node.second}
	a.after(nextLook, func() { a.follow(client) })
}

// follow asks the node on this computer how far it is, again and again.
func (a *app) follow(client *rpc.Client) {
	if !a.ownIs(client) {
		return
	}
	life := a.node.life
	go func() {
		ctx, enough := context.WithTimeout(life, ownPatience)
		defer enough()
		answer, err := a.network.Ask(ctx, client)
		a.post(func() {
			if !a.ownIs(client) {
				return
			}
			if a.own.answer, a.own.problem = &answer, ""; err != nil {
				a.own.answer, a.own.problem = nil, "It has no time for an answer at the moment."
				a.log.Printf("%s gives no answer: %s", a.node.name, nodes.Brief(err))
			}
			a.next()
			a.after(nextLook, func() { a.follow(client) })
		})
	}()
}

// peers are the other nodes that the node on this computer connects to when it starts.
type peers struct{ found []string }

// findPeers looks up the names among them for the next start.
func (a *app) findPeers(wanted []string) {
	if a.Offline {
		a.peers = &peers{} // it needs none, and nobody is asked for their names
		return
	}
	a.finding = true
	go func() {
		ctx, enough := context.WithTimeout(context.Background(), namePatience)
		defer enough()
		found, missing := nodes.FindPeers(ctx, wanted)
		a.post(func() {
			a.finding = false
			if own := a.settings.Own; !own.On || !slices.Equal(own.Peers, wanted) {
				return // other ones are wanted by now
			}
			a.peers, a.missing = &peers{found}, missing
			if len(missing) > 0 {
				a.log.Printf("the names of these nodes are not found: %s", strings.Join(missing, ", "))
				a.after(nextTry, func() { a.findMissing(missing) })
			}
		})
	}()
}

// findMissing looks again for names that were not found, for as long as the node on this computer has met no other node. When
// one is there, the node starts again: it takes them only then.
func (a *app) findMissing(names []string) {
	if a.node.phase != running || !slices.Equal(names, a.missing) || a.own.answer != nil && a.own.answer.Peers > 0 {
		return
	}
	go func() {
		ctx, enough := context.WithTimeout(context.Background(), namePatience)
		defer enough()
		found, _ := nodes.FindPeers(ctx, names)
		a.post(func() {
			switch {
			case a.node.phase != running || !slices.Equal(names, a.missing):
			case len(found) > 0:
				a.log.Printf("a name is found now: %s starts again", a.node.name)
				a.stale = true
			default:
				a.after(nextTry, func() { a.findMissing(names) })
			}
		})
	}()
}

// ownIs says whether the node on this computer still is the one that this client belongs to.
func (a *app) ownIs(client *rpc.Client) bool {
	return a.node.phase == running && a.node.client == client
}

func (a *app) ownIsReady() bool { return a.node.phase == running && a.own.isReady() }

// choose has the wallet program use the best node that there is now.
func (a *app) choose() {
	if a.leaving {
		return // the wallet program stops, and then the node
	}
	var best *source
	for _, s := range append([]*source{&a.own}, a.others...) {
		switch {
		case s == &a.own && a.node.phase != running, s != &a.own && !a.mayAsk(s), s.answer == nil:
		case best == nil, !best.answer.Ready && (s.answer.Ready || s.answer.Blocks > best.answer.Blocks):
			best = s
		}
	}
	if best == a.used {
		return
	}
	if a.used == &a.own {
		a.turn() // nobody else was asked while that one had all blocks
	}
	a.used = best
	switch best {
	case nil:
		a.relay.Use(nil)
		a.log.Printf("no node can be used")
	case &a.own:
		a.relay.Use(best.sender)
		a.log.Printf("the wallet program uses the node on this computer")
	default:
		a.relay.Use(best.sender)
		a.log.Printf("the wallet program uses %s", best.address)
	}
}

// silent comes when a node did not answer the wallet program. If the wallet's own questions get no answer either, another
// one is used.
func (a *app) silent(node rpc.Sender) {
	a.post(func() {
		if a.used != nil && a.used != &a.own && a.used.sender == node {
			a.askAll()
		}
	})
}

// chainFolder reads the folder that somebody wants the chain in, and makes it. The usual one is "".
func (a *app) chainFolder(typed string) (string, error) {
	path := strings.TrimSpace(typed)
	if path == "" {
		return "", nil
	}
	if rest, ok := strings.CutPrefix(path, "~"+string(filepath.Separator)); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(home, rest)
	}
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("Give the whole path of the folder, such as %s.", a.in("node"))
	}
	if path = filepath.Clean(path); path == a.in("node") {
		return "", nil
	}
	if err := folder.Usable(path); err != nil {
		return "", errors.New(sentence(err.Error()))
	}
	if err := programs.Takes(programs.Path(a.Programs, programs.Node), path); err != nil {
		return "", errors.New(sentence(a.node.name + ": " + err.Error()))
	}
	return path, nil
}

// chain is how the node on this computer is to keep the chain.
func (a *app) chain() programs.Chain {
	own := a.settings.Own
	c := programs.Chain{Folder: own.Folder, Prune: own.Prune, Peers: own.Peers}
	if c.Folder == "" {
		c.Folder = a.in("node")
	}
	return c
}

// ------------------------------------------------------------------------------------------------ what the page shows of them

type shownOwn struct {
	On      bool     `json:"on"`
	Folder  string   `json:"folder"` // or "" for the usual one
	Usual   string   `json:"usual"`
	Prune   bool     `json:"prune"`
	Peers   []string `json:"peers"`
	Known   bool     `json:"known"` // it has said what follows
	Blocks  uint64   `json:"blocks"`
	Of      uint64   `json:"of"`
	Ready   bool     `json:"ready"`
	Others  int      `json:"others"`  // nodes that it is connected to
	Missing []string `json:"missing"` // of the peers: their names were not found
	Size    uint64   `json:"size"`
	Free    uint64   `json:"free"`
	Problem string   `json:"problem"`
	Used    bool     `json:"used"`
}

type shownNode struct {
	Address string      `json:"address"`
	Place   nodes.Place `json:"place"`
	On      bool        `json:"on"`
	Asking  bool        `json:"asking"`
	Known   bool        `json:"known"` // it has said what follows
	Blocks  uint64      `json:"blocks"`
	Of      uint64      `json:"of"`
	Ready   bool        `json:"ready"`
	Problem string      `json:"problem"`
	Used    bool        `json:"used"`
}

func (a *app) showOwn() shownOwn {
	own := a.settings.Own
	s := shownOwn{On: own.On, Folder: own.Folder, Usual: a.in("node"), Prune: own.Prune, Peers: append([]string{}, own.Peers...), Missing: []string{}}
	if a.node.phase == running {
		s.Missing = append(s.Missing, a.missing...)
		s.Problem, s.Used = a.own.problem, a.used == &a.own
		if said := a.own.answer; said != nil {
			s.Known, s.Blocks, s.Of, s.Ready, s.Others, s.Size, s.Free = true, said.Blocks, said.Of, said.Ready, said.Peers, said.Size, said.Free
		}
	}
	return s
}

func (a *app) showNodes() []shownNode {
	all := []shownNode{}
	for _, source := range a.others {
		s := shownNode{Address: source.address.String(), Place: source.address.Place, On: source.on, Asking: source.asking, Problem: source.problem, Used: a.used == source}
		if said := source.answer; said != nil {
			s.Known, s.Blocks, s.Of, s.Ready = true, said.Blocks, said.Of, said.Ready
		}
		if source.on && !a.mayAsk(source) {
			s.Problem = "The wallet was started with --offline, and asks no other computer."
		}
		all = append(all, s)
	}
	return all
}
