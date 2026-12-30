// Package settings has what a person has chosen for the wallets of one network: the nodes. It is in the file settings.json
// in the wallet's folder. Nothing in it is secret, but it tells whom somebody asks, so only this account can read it.
package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"git.code.sf.net/p/ombre/desktop-wallet/internal/folder"
	"git.code.sf.net/p/ombre/desktop-wallet/internal/nodes"
)

// Settings never change: what changes one of them returns new ones.
type Settings struct {
	Own   Own    `json:"own"`
	Nodes []Node `json:"nodes"` // of others, in the order in which the wallet tries them
	Proxy string `json:"proxy"` // for the nodes that are not near, or ""

	network nodes.Network
}

// Own is the node that the wallet runs on this computer.
type Own struct {
	On     bool     `json:"on"`
	Folder string   `json:"folder"` // for the chain, or "" for the usual one in the wallet's folder
	Prune  bool     `json:"prune"`  // it keeps only what wallets need
	Peers  []string `json:"peers"`  // nodes that it connects to besides those that it finds by itself
}

// Node is one that the wallet does not run itself.
type Node struct {
	Address string `json:"address"` // as nodes.Address writes it
	On      bool   `json:"on"`
}

const mostNodes = 50 // in a list

// New are the settings at the beginning.
func New(network nodes.Network) Settings {
	return Settings{Own: Own{Prune: true}, network: network}
}

// Load reads the settings. There may be none yet. Everything in them has to pass the same rules as what somebody types, and
// what does not is left out and returned as problems: a file that somebody else has changed cannot bring in anything that
// the wallet's page would not take.
func Load(path string, network nodes.Network) (Settings, []error, error) {
	s := New(network)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil, nil
	}
	if err != nil {
		return s, nil, err
	}
	found := s
	if err := json.Unmarshal(data, &found); err != nil {
		return s, nil, fmt.Errorf("%w: %w", ErrBroken, err)
	}
	var problems []error
	drop := func(what string, err error) { problems = append(problems, fmt.Errorf("%s is left out: %w", what, err)) }
	s.Own.On, s.Own.Prune = found.Own.On, found.Own.Prune
	if s.Own.Folder = found.Own.Folder; s.Own.Folder != "" && !filepath.IsAbs(s.Own.Folder) {
		drop("the folder of the chain", fmt.Errorf("%q is not a whole path", s.Own.Folder))
		s.Own.Folder, s.Own.On = "", false // it is not to load the chain into another one
	}
	for _, peer := range found.Own.Peers {
		if next, err := s.chain(s.Own.Folder, s.Own.Prune, append(slices.Clone(s.Own.Peers), peer)); err != nil {
			drop("a node to begin with", err)
		} else {
			s = next
		}
	}
	for _, node := range found.Nodes {
		if next, err := s.add(node); err != nil {
			drop("a node", err)
		} else {
			s = next
		}
	}
	if next, err := s.WithProxy(found.Proxy); err != nil {
		drop("the proxy", err)
		for i := range s.Nodes { // they are not to be asked without it
			s.Nodes[i].On = false
		}
	} else {
		s = next
	}
	return s, problems, nil
}

// ErrBroken says that the file is not one that the wallet has written.
var ErrBroken = errors.New("the settings cannot be read")

// Store writes the settings, in one go: whatever happens in between, the file holds the old ones or the new ones.
func (s Settings) Store(path string) error {
	s.Nodes, s.Own.Peers = append([]Node{}, s.Nodes...), append([]string{}, s.Own.Peers...) // [] and not null
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return folder.Replace(path, append(data, '\n'))
}

// WithOwn switches the node on this computer on or off.
func (s Settings) WithOwn(on bool) Settings {
	s.Own.On = on
	return s
}

// WithChain says where the node on this computer keeps the chain, how much of it, and which nodes it knows. The folder is
// a whole path or "".
func (s Settings) WithChain(folder string, prune bool, peers []string) (Settings, error) {
	return s.chain(folder, prune, peers)
}

func (s Settings) chain(folder string, prune bool, peers []string) (Settings, error) {
	var all []string
	for _, typed := range peers {
		peer, err := nodes.ParsePeer(typed)
		if err != nil {
			return s, err
		}
		if !slices.Contains(all, peer) {
			all = append(all, peer)
		}
	}
	if len(all) > mostNodes {
		return s, fmt.Errorf("These are more than %d nodes. A few are enough.", mostNodes)
	}
	s.Own = Own{On: s.Own.On, Folder: folder, Prune: prune, Peers: all}
	return s, nil
}

// WithProxy sets the proxy, or takes it away with "".
func (s Settings) WithProxy(typed string) (Settings, error) {
	if typed != "" {
		var err error
		if typed, err = nodes.ParseProxy(typed); err != nil {
			return s, err
		}
	}
	s.Proxy = typed
	return s, nil
}

// With has another node at the end of the list, switched on.
func (s Settings) With(typed string) (Settings, error) { return s.add(Node{typed, true}) }

func (s Settings) add(node Node) (Settings, error) {
	address, err := nodes.ParseAddress(node.Address, s.network.RPC)
	switch {
	case err != nil:
		return s, err
	case s.find(address.String()) >= 0:
		return s, errors.New("This node is in the list already.")
	case len(s.Nodes) >= mostNodes:
		return s, fmt.Errorf("The list has %d nodes already.", mostNodes)
	}
	s.Nodes = append(slices.Clone(s.Nodes), Node{address.String(), node.On})
	return s, nil
}

func (s Settings) find(address string) int {
	return slices.IndexFunc(s.Nodes, func(n Node) bool { return n.Address == address })
}

var errGone = errors.New("This node is not in the list any more.")

// Without has a node less.
func (s Settings) Without(address string) (Settings, error) {
	at := s.find(address)
	if at < 0 {
		return s, errGone
	}
	s.Nodes = slices.Delete(slices.Clone(s.Nodes), at, at+1)
	return s, nil
}

// Changed has another address for a node.
func (s Settings) Changed(address, typed string) (Settings, error) {
	at := s.find(address)
	if at < 0 {
		return s, errGone
	}
	node := s.Nodes[at]
	rest, _ := s.Without(address)
	next, err := rest.add(Node{typed, node.On})
	if err != nil {
		return s, err
	}
	last := len(next.Nodes) - 1
	next.Nodes = slices.Insert(next.Nodes[:last:last], at, next.Nodes[last])
	return next, nil
}

// Switched has a node on or off.
func (s Settings) Switched(address string, on bool) (Settings, error) {
	at := s.find(address)
	if at < 0 {
		return s, errGone
	}
	s.Nodes = slices.Clone(s.Nodes)
	s.Nodes[at].On = on
	return s, nil
}

// Preferred has a node at the top of the list, and on.
func (s Settings) Preferred(address string) (Settings, error) {
	rest, err := s.Without(address)
	if err != nil {
		return s, err
	}
	rest.Nodes = slices.Insert(rest.Nodes, 0, Node{address, true})
	return rest, nil
}
