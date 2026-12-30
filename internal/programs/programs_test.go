package programs

import (
	"bytes"
	"debug/pe"
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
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

func TestTakes(t *testing.T) {
	folder := t.TempDir()
	at := func(name string) string { return filepath.Join(folder, name) }
	manifest, err := os.ReadFile("../../windows/utf-8.manifest")
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{
		"bare.exe":            program(t, "an icon"),
		"beside.exe":          program(t, "an icon"),
		"beside.exe.manifest": manifest,
		"inside.exe":          program(t, string(manifest)),
		"other.exe":           program(t, "<assembly/>"), // with this one in it, the file beside it does not count
		"other.exe.manifest":  manifest,
		"legacy.exe":          program(t, strings.Replace(string(manifest), ">UTF-8<", ">Legacy<", 1)), // and encoding="UTF-8"
		"hidden.exe":          program(t, strings.NewReplacer("<windowsSettings>", "<!--", "</windowsSettings>", "-->").Replace(string(manifest))),
		"prefix.exe":          program(t, strings.ReplaceAll(string(manifest), "activeCodePage", "w:activeCodePage")),
	} {
		if err := os.WriteFile(at(name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		path   string
		wanted bool
	}{
		{at("bare.exe"), false}, {at("beside.exe"), true}, {at("inside.exe"), true}, {at("other.exe"), false},
		{at("legacy.exe"), false}, {at("hidden.exe"), false}, {at("prefix.exe"), true}, {at("none.exe"), false},
	} {
		if got := wantsUTF8(c.path); got != c.wanted {
			t.Errorf("%s: %v", c.path, got)
		}
		if err := Takes(c.path, `C:\Users\Jose\Ombre Wallet`); err != nil {
			t.Errorf("%s: %v", c.path, err)
		}
		err := Takes(c.path, `C:\Users\José\Ombre Wallet`)
		if (err == nil) != (c.wanted || runtime.GOOS != "windows") {
			t.Errorf("%s: %v", c.path, err)
		}
		if err != nil && !strings.Contains(err.Error(), filepath.Base(c.path)+".manifest it cannot work in a folder that has a letter like 'é' in its name") {
			t.Error(err)
		}
	}
}

// program returns the least that counts as a program for Windows, with some text among its resources.
func program(t *testing.T, resources string) []byte {
	t.Helper()
	const start = 0x40 // of the headers, after the remains of MS-DOS
	var file bytes.Buffer
	dos := [start]byte{0: 'M', 1: 'Z', 0x3c: start}
	header := pe.FileHeader{Machine: pe.IMAGE_FILE_MACHINE_AMD64, NumberOfSections: 1}
	section := pe.SectionHeader32{Name: [8]uint8{'.', 'r', 's', 'r', 'c'}, SizeOfRawData: uint32(len(resources))}
	section.PointerToRawData = uint32(start + 4 + binary.Size(header) + binary.Size(section))
	for _, part := range []any{dos, []byte("PE\x00\x00"), header, section, []byte(resources)} {
		if err := binary.Write(&file, binary.LittleEndian, part); err != nil {
			t.Fatal(err)
		}
	}
	return file.Bytes()
}

func TestNoSecretsInOptions(t *testing.T) {
	node, wallet, relay := rpc.NewLogin(), rpc.NewLogin(), rpc.NewLogin()
	for _, network := range Networks {
		s := Setup{Programs: "/programs", Folder: "/folder", Network: network, Offline: network == "testnet"}
		n, w := s.Node(21000, node, Chain{Folder: "/chain"}), s.Wallet(21001, wallet, 21002, "/folder/wallet.conf", "/folder/wallets")
		options := strings.Join(append(append([]string{n.Path, w.Path}, n.Args...), w.Args...), " ")
		for _, login := range []rpc.Login{node, wallet, relay} {
			if _, password, _ := strings.Cut(login.String(), ":"); len(password) != 64 || strings.Contains(options, password) {
				t.Errorf("%s: a login of %d characters is in the options %s", network, len(password), options)
			}
		}
		if !slices.Contains(n.Env, "RPC_LOGIN="+node.String()) || !slices.Contains(w.Env, "RPC_LOGIN="+wallet.String()) ||
			string(Config(relay)) != "daemon-login="+relay.String()+"\n" {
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
		if at := slices.Index(w.Args, "--daemon-address"); at < 0 || w.Args[at+1] != "127.0.0.1:21002" || !slices.Contains(w.Args, "--untrusted-daemon") {
			t.Errorf("%s: the wallet program knows another node than the relay, or trusts it: %v", network, w.Args)
		}
	}
	if node == wallet {
		t.Error("two logins are the same")
	}
}

func TestChain(t *testing.T) {
	s := Setup{Programs: "/programs", Folder: "/folder", Network: "testnet"}
	args := func(c Chain) string { return " " + strings.Join(s.Node(21000, rpc.NewLogin(), c).Args, " ") + " " }
	for _, text := range []string{" --data-dir /chain ", " --p2p-bind-ip  "} { // an empty text follows the second one
		if !strings.Contains(args(Chain{Folder: "/chain"}), text) {
			t.Errorf("%q is not among the options", text)
		}
	}
	plain, full := args(Chain{Folder: "/chain"}), args(Chain{Folder: "/chain", Prune: true, Peers: []string{"5.6.7.8", "1.2.3.4:5"}})
	if strings.Contains(plain, "--prune") || strings.Contains(plain, "--add") || full != plain+"--prune-blockchain --add-priority-node 5.6.7.8 --add-priority-node 1.2.3.4:5 " {
		t.Errorf("%s\n%s", plain, full)
	}
	s.Offline = true
	if got := args(Chain{Folder: "/chain", Peers: []string{"5.6.7.8"}}); got != plain+"--offline " {
		t.Errorf("offline: %s", got)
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
