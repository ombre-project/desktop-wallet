package programs

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"git.code.sf.net/p/ombre/desktop-wallet/internal/rpc"
)

// The test's own file plays a program that is asked for its version.
func TestMain(m *testing.M) {
	if text, set := os.LookupEnv("PLAY_VERSION"); set && len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println(text)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestVersion(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for text, want := range map[string]string{
		"Ombre 'Phoenix' (v2.0.0-17f177aba)":            "2.0.0-17f177aba",
		"Ombre 'Phoenix' (v2.0.0-release)\r":            "2.0.0-release",
		"a warning first\nOmbre 'Phoenix' (v2.0.1-abc)": "2.0.1-abc",
		"Monero 'Fluorine Fermi' (v0.18.5.4-release)":   "",
		"Ombre 'Phoenix' (v2.0.0 <script>)":             "",
		"":                                              "",
	} {
		t.Setenv("PLAY_VERSION", text)
		got, err := Version(t.Context(), self)
		if got != want || (err == nil) != (want != "") {
			t.Errorf("%q: %q, %v", text, got, err)
		}
	}
	if _, err := Version(t.Context(), filepath.Join(t.TempDir(), "ombred")); err == nil || err.Error() != "it is not there" {
		t.Errorf("a program that is not there: %v", err)
	}
}

func TestNoSecretsInOptions(t *testing.T) {
	node, wallet := rpc.NewLogin(), rpc.NewLogin()
	for _, network := range Networks {
		s := Setup{Programs: "/programs", Folder: "/folder", Network: network, Offline: network == "testnet"}
		n, w := s.Node(21000, node), s.Wallet(21001, wallet, 21000, "/folder/wallet.conf", "/folder/wallets")
		options := strings.Join(append(append([]string{n.Path, w.Path}, n.Args...), w.Args...), " ")
		for _, login := range []rpc.Login{node, wallet} {
			if _, password, _ := strings.Cut(login.String(), ":"); len(password) != 64 || strings.Contains(options, password) {
				t.Errorf("%s: a login of %d characters is in the options %s", network, len(password), options)
			}
		}
		if !slices.Contains(n.Env, "RPC_LOGIN="+node.String()) || !slices.Contains(w.Env, "RPC_LOGIN="+wallet.String()) ||
			string(Config(node)) != "daemon-login="+node.String()+"\n" {
			t.Errorf("%s: a program does not get its login", network)
		}
		for _, args := range [][]string{n.Args, w.Args} {
			at := slices.Index(args, "--rpc-bind-ip")
			if at < 0 || args[at+1] != "127.0.0.1" || slices.Contains(args, "--"+network) != (network != "mainnet") ||
				slices.Contains(args, "--mainnet") {
				t.Errorf("%s: %v", network, args)
			}
		}
		if slices.Contains(n.Args, "--offline") != s.Offline || slices.Contains(w.Args, "--offline") {
			t.Errorf("%s: only the node is to know that it stays offline: %v, %v", network, n.Args, w.Args)
		}
	}
	if node == wallet {
		t.Error("two logins are the same")
	}
}

func TestFreePort(t *testing.T) {
	for range 20 {
		port, err := FreePort()
		if err != nil || port < 21000 || port >= 29000 {
			t.Fatalf("port %d: %v", port, err)
		}
		l, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err != nil {
			t.Fatalf("port %d is not free: %v", port, err)
		}
		_ = l.Close()
	}
}
