package nodes

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"

	"git.code.sf.net/p/ombre/desktop-wallet/internal/rpc"
)

// Network is what the wallet knows of one of Ombre's networks.
type Network struct {
	Name   string // as nodes call it
	Block0 string // the hash of its first block. Nodes of other coins say mainnet or testnet too
	RPC    int    // where ombred listens for wallets if nobody has chosen another port
}

// Networks are Ombre's networks, with the values of src/cryptonote_config.h in Ombre's source.
var Networks = map[string]Network{
	"mainnet":  {"mainnet", "2332d5cb4390d0b05b54181b2ee43784092ec963cb417d5c291df69e68832a26", 19744},
	"testnet":  {"testnet", "d482cf7fd283590e41da304e6b5c539be31449a59e1c8dcdbf44287eb87f0a1b", 29744},
	"stagenet": {"stagenet", "2c6413edda8886b2d0ee333c9bd5ea126d29686421a0725edc82299831973044", 39744},
}

// Answer is what a node of the right network says about itself.
type Answer struct {
	Blocks uint64 // that it has
	Of     uint64 // that there are, while it loads them and knows how many
	Ready  bool   // it has compared its chain with that of other nodes, and has all blocks
	Peers  int    // other nodes that it is connected to. This and the next two are 0 if a node does not tell everybody
	Size   uint64 // bytes that its chain takes on the disk
	Free   uint64 // bytes that are left there
}

// ErrOther says that somebody has answered who is not a node of the right network.
var ErrOther = errors.New("this is another network")

// mostBlocks is more than Ombre has in a million years. JavaScript counts exactly up to a much larger number.
const mostBlocks = 1 << 40

// Caller is a node that can be called: a Client, or rpc.Client for the one that the wallet runs itself.
type Caller interface {
	Call(ctx context.Context, method string, params, result any) error
}

// Ask asks a node who it is, and how far it has got. One that is not a node of this network gives an error. That finds a
// node that was chosen by mistake, and not one that lies: against that, Ombre's wallet program checks what it gets.
func (n Network) Ask(ctx context.Context, c Caller) (Answer, error) {
	var info struct {
		Nettype      string
		Status       string
		Height       uint64
		TargetHeight uint64 `json:"target_height"`
		Synchronized bool
		Out          int    `json:"outgoing_connections_count"`
		In           int    `json:"incoming_connections_count"`
		Size         uint64 `json:"database_size"`
		Free         uint64 `json:"free_space"`
		Restricted   bool   // it answers what everybody may know, with other things left out
	}
	if err := c.Call(ctx, "get_info", nil, &info); err != nil {
		return Answer{}, err
	}
	var first string
	if err := c.Call(ctx, "on_get_block_hash", []int{0}, &first); err != nil {
		return Answer{}, err
	}
	switch other := Networks[info.Nettype]; {
	case info.Nettype == n.Name && first == n.Block0:
	case other.Block0 != "" && first == other.Block0:
		return Answer{}, &Trouble{Text: fmt.Sprintf("It is a node of another network of Ombre's: %s.", other.Name), Cause: ErrOther}
	default:
		cause := fmt.Errorf("%w: it calls that %.40q, and block 0 is %.80q", ErrOther, info.Nettype, first)
		return Answer{}, &Trouble{Text: "It is no node of Ombre's, or its chain is not the right one.", Cause: cause}
	}
	if info.Status != "OK" {
		return Answer{}, &Trouble{Text: "It does not tell how far it is.", Cause: fmt.Errorf("its status is %.80q", info.Status)}
	}
	if info.Height < 1 || info.Height > mostBlocks || info.TargetHeight > mostBlocks {
		return Answer{}, &Trouble{Text: "What it says about itself makes no sense.", Cause: fmt.Errorf("%d blocks of %d", info.Height, info.TargetHeight)}
	}
	a := Answer{Blocks: info.Height, Ready: info.Synchronized}
	if !a.Ready && info.TargetHeight > info.Height {
		a.Of = info.TargetHeight
	}
	if !info.Restricted {
		a.Peers, a.Size, a.Free = info.Out+info.In, info.Size, info.Free
	}
	return a, nil
}

// Trouble is why a node cannot be used: a sentence for a person, and for the log what went wrong exactly.
type Trouble struct {
	Text  string
	Cause error // or nil
}

func (t *Trouble) Error() string {
	if t.Cause == nil {
		return t.Text
	}
	return t.Text + " (" + t.Cause.Error() + ")"
}

func (t *Trouble) Unwrap() error { return t.Cause }

// Brief is an error as a part of a line in a log, whatever a node has written into it.
func Brief(err error) string {
	const most = 300 // characters
	text := []rune(strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return '?'
	}, err.Error()))
	if len(text) > most {
		return string(text[:most]) + "…"
	}
	return string(text)
}

const noNode = "Something answers there, but it is no node of Ombre's."

// Why is the sentence for a person about an error of this package. It has no words of the node's in it.
func Why(err error) string {
	var t *Trouble
	var p *rpc.Problem
	switch {
	case errors.As(err, &t):
		return t.Text
	case errors.Is(err, context.DeadlineExceeded):
		return "There was no answer in time."
	case errors.Is(err, rpc.ErrAnswer), errors.As(err, &p):
		return noNode
	}
	return "It does not answer."
}
