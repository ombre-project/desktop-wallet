// Package programs knows Ombre's own programs: where they are, which version they are, and how the wallet starts them.
package programs

import (
	"bytes"
	"context"
	"debug/pe"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode"

	"git.code.sf.net/p/ombre/desktop-wallet/internal/guard"
	"git.code.sf.net/p/ombre/desktop-wallet/internal/rpc"
)

// The programs' names.
const (
	Node   = "ombred"
	Wallet = "ombre-wallet-rpc"
	Tool   = "ombre-wallet-cli" // for the files with key images, which the wallet program cannot write or read
)

// Networks are Ombre's three networks.
var Networks = []string{"mainnet", "testnet", "stagenet"}

// Path is where a program is in a folder.
func Path(folder, name string) string {
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(folder, name)
}

var told = regexp.MustCompile(`^Ombre '[^']+' \(v([0-9A-Za-z.+-]+)\)$`)

// Version asks a program for its version, such as 2.0.0-17f177aba. A file with the right name can be another coin's
// program, so the answer must be that of one of Ombre's.
func Version(ctx context.Context, path string) (string, error) {
	if info, err := os.Stat(path); errors.Is(err, os.ErrNotExist) || err == nil && info.IsDir() {
		return "", errors.New("it is not there")
	}
	ctx, stop := context.WithTimeout(ctx, 20*time.Second)
	defer stop()
	cmd := exec.CommandContext(ctx, path, "--version")
	hide(cmd)
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("it does not run: %w", err)
	}
	for line := range strings.Lines(string(out)) {
		if m := told.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			return m[1], nil
		}
	}
	return "", errors.New("it is not one of Ombre's programs")
}

// Takes says what is against a program working in the wallet's folder, or nil. On Windows, Ombre's programs misread letters
// outside ASCII, such as é, and ombred crashes then, unless a manifest has Windows give them all texts as UTF-8. That is a
// part of the program, or a file beside it (windows/utf-8.manifest).
func Takes(path, folder string) error {
	other := strings.IndexFunc(folder, func(letter rune) bool { return letter > unicode.MaxASCII })
	if runtime.GOOS != "windows" || other < 0 || wantsUTF8(path) {
		return nil
	}
	return fmt.Errorf("without %s.manifest it cannot work in a folder that has a letter like %q in its name: %s", filepath.Base(path), []rune(folder[other:])[0], folder)
}

// A manifest asks for UTF-8 with the value of activeCodePage, which can also be another one, such as Legacy. The word UTF-8
// alone says nothing: nearly every manifest has it in its first line, as the encoding of its own text.
var (
	asksForUTF8 = regexp.MustCompile(`<([\w.-]+:)?activeCodePage(\s[^<>]*)?>\s*UTF-8\s*</`)
	comments    = regexp.MustCompile(`(?s)<!--.*?-->`)
)

// wantsUTF8 says whether a program for Windows has a manifest that asks for UTF-8. If there is one in the program, Windows
// does not look at the file beside it.
func wantsUTF8(path string) bool {
	var manifest []byte
	if program, err := pe.Open(path); err == nil {
		defer program.Close()
		if resources := program.Section(".rsrc"); resources != nil {
			manifest, _ = resources.Data()
		}
	}
	if !bytes.Contains(manifest, []byte("<assembly")) {
		manifest, _ = os.ReadFile(path + ".manifest")
	}
	return asksForUTF8.Match(comments.ReplaceAll(manifest, nil))
}

// Setup is what the programs of one wallet have in common.
type Setup struct {
	Programs string // the folder that they are in
	Folder   string // the wallet's own folder: what they write goes into it
	Network  string
	Offline  bool // the node connects to no other computer
}

// Chain says how the node keeps Ombre's chain, and where it gets it.
type Chain struct {
	Folder string
	Prune  bool     // it keeps only what wallets need
	Peers  []string // nodes that it connects to besides those that it finds by itself, without names: it ends over one that it does not find
}

// common are the options that both servers take. The login is not among them: any account can read a program's options.
func (s Setup) common(name string, port int) []string {
	args := []string{
		"--rpc-bind-ip", "127.0.0.1",
		"--rpc-bind-port", strconv.Itoa(port),
		"--rpc-ssl", "disabled", // nothing leaves this computer, and making a certificate takes a while at every start
		"--log-file", filepath.Join(s.Folder, "logs", name+".log"),
		"--log-level", "0",
		"--max-log-file-size", "10000000",
		"--max-log-files", "3",
	}
	if s.Network != "mainnet" {
		args = append(args, "--"+s.Network)
	}
	return args
}

// Node is how the node is started. It connects to other nodes, and lets none connect to it: it runs only as long as the
// wallet, and nobody has to open a port for it.
func (s Setup) Node(port int, login rpc.Login, chain Chain) guard.Program {
	args := append(s.common(Node, port),
		"--non-interactive",
		"--data-dir", chain.Folder,
		"--no-zmq",
		"--igd", "disabled", // it does not ask the router to open a port
		"--check-updates", "disabled",
		"--p2p-bind-ip", "", // then it does not listen
	)
	if chain.Prune {
		args = append(args, "--prune-blockchain")
	}
	if s.Offline {
		args = append(args, "--offline")
	} else {
		for _, peer := range chain.Peers {
			args = append(args, "--add-priority-node", peer)
		}
	}
	return guard.Program{
		Name:     Node,
		Path:     Path(s.Programs, Node),
		Args:     args,
		Env:      []string{"RPC_LOGIN=" + login.String()},
		Folder:   s.Folder,
		Port:     port,
		Serves:   Wallet,
		Patience: 300, // it writes out what it holds of the chain's database
		Holds:    true,
	}
}

// Wallet is how the wallet program is started, for the wallets in a folder. The only node that it knows is the wallet's relay
// (package nodes), on a port of this computer, and it connects to nobody else. (Its own option --offline would keep it from
// the relay too.) config is a file that only this account can read, with what Config returns: the relay's login has no other
// way in that others cannot see.
func (s Setup) Wallet(port int, login rpc.Login, relay int, config, wallets string) guard.Program {
	return guard.Program{
		Name: Wallet,
		Path: Path(s.Programs, Wallet),
		Args: append(s.common(Wallet, port),
			"--wallet-dir", wallets,
			"--daemon-address", net.JoinHostPort("127.0.0.1", strconv.Itoa(relay)),
			"--daemon-ssl", "disabled", // the relay is on this computer. It has https with the node behind it
			"--untrusted-daemon", // that can be anybody's
			"--config-file", config,
			"--shared-ringdb-dir", filepath.Join(s.Folder, "ringdb"),
			"--no-dns",
		),
		Env:      []string{"RPC_LOGIN=" + login.String()},
		Folder:   s.Folder,
		Port:     port,
		Patience: 120, // it stores the wallet that is open
		Holds:    true,
	}
}

// Config is what the wallet program's configuration file holds.
func Config(relay rpc.Login) []byte { return []byte("daemon-login=" + relay.String() + "\n") }

// FreePort finds a port of 127.0.0.1 that nobody listens on. It is below those that systems give to outgoing connections
// (32768 and up), one of which could take it before the program that it is for.
func FreePort() (int, error) {
	const first, last = 21000, 29000
	for range 1000 {
		port := first + rand.IntN(last-first)
		l, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err == nil {
			return port, l.Close()
		}
	}
	return 0, fmt.Errorf("no port between %d and %d is free", first, last)
}
