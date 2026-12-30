package settings

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"git.code.sf.net/p/ombre/desktop-wallet/internal/nodes"
)

var testnet = nodes.Networks["testnet"]

func addresses(s Settings) string {
	var all []string
	for _, n := range s.Nodes {
		text := n.Address
		if !n.On {
			text = "(" + text + ")"
		}
		all = append(all, text)
	}
	return strings.Join(all, " ")
}

func TestList(t *testing.T) {
	s := New(testnet)
	must := func(next Settings, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		s = next
	}
	no := func(want string, next Settings, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), want) || !reflect.DeepEqual(next, s) {
			t.Errorf("%v, and the list is %s", err, addresses(next))
		}
	}
	must(s.With("a.example"))
	must(s.With(" 192.168.1.5 "))
	must(s.With("https://c.example:1"))
	before := s
	if got := addresses(s); got != "https://a.example http://192.168.1.5:29744 https://c.example:1" {
		t.Fatal(got)
	}
	next, err := s.With("HTTPS://A.example:443/")
	no("in the list already", next, err)
	next, err = s.With("http://d.example")
	no("only https is safe", next, err)
	next, err = s.Changed("https://a.example", "192.168.1.5:29744")
	no("in the list already", next, err)
	next, err = s.Changed("https://z.example", "d.example")
	no("not in the list any more", next, err)
	next, err = s.Without("https://z.example")
	no("not in the list any more", next, err)
	next, err = s.Switched("https://z.example", true)
	no("not in the list any more", next, err)
	next, err = s.Preferred("https://z.example")
	no("not in the list any more", next, err)
	must(s.Switched("http://192.168.1.5:29744", false))
	must(s.Changed("http://192.168.1.5:29744", "server"))
	must(s.Changed("https://a.example", "a.example")) // the same again
	if got := addresses(s); got != "https://a.example (http://server:29744) https://c.example:1" {
		t.Error(got)
	}
	must(s.Changed("https://c.example:1", "d.example"))
	must(s.Changed("https://a.example", "b.example"))
	must(s.Preferred("http://server:29744"))
	if got := addresses(s); got != "http://server:29744 https://b.example https://d.example" {
		t.Error(got)
	}
	must(s.Without("https://b.example"))
	must(s.Without("https://d.example"))
	must(s.Without("http://server:29744"))
	if len(s.Nodes) != 0 || addresses(before) != "https://a.example http://192.168.1.5:29744 https://c.example:1" {
		t.Errorf("%s, and what was before is now %s", addresses(s), addresses(before))
	}
	for i := range mostNodes {
		must(s.With("10.0.0." + string(rune('0'+i/10)) + string(rune('0'+i%10)) + ".example"))
	}
	next, err = s.With("one-more.example")
	no("50 nodes already", next, err)
	next, err = s.WithProxy("proxy.example")
	no("in your own network", next, err)
	must(s.WithProxy("127.0.0.1"))
	next, err = s.WithChain("", true, []string{"a.example", "https://x"})
	no(`"https://x" is not the address of another node`, next, err)
	must(s.WithChain("/somewhere", false, []string{"a.example", "A.example", "1.2.3.4:5"}))
	want := Own{Folder: "/somewhere", Peers: []string{"a.example", "1.2.3.4:5"}}
	if s.Proxy != "127.0.0.1:9050" || !reflect.DeepEqual(s.Own, want) || !s.WithOwn(true).Own.On || s.Own.On {
		t.Errorf("%q %+v", s.Proxy, s.Own)
	}
}

func TestFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	s, problems, err := Load(path, testnet)
	if err != nil || problems != nil || !reflect.DeepEqual(s, New(testnet)) || s.Own.On || !s.Own.Prune {
		t.Fatalf("without a file: %+v, %v, %v", s, problems, err)
	}
	where := filepath.Join(t.TempDir(), "Ombre Kette é")
	s, _ = s.With("a.example")
	s, _ = s.With("10.0.0.1")
	s, _ = s.Switched("http://10.0.0.1:29744", false)
	s, _ = s.WithProxy("127.0.0.1:9150")
	s, _ = s.WithChain(where, false, []string{"b.example:7"})
	s = s.WithOwn(true)
	for range 2 { // the second time in place of a file
		if err := s.Store(path); err != nil {
			t.Fatal(err)
		}
	}
	if left, _ := os.ReadDir(filepath.Dir(path)); len(left) != 1 {
		t.Errorf("beside the settings there is something else: %v", left)
	}
	again, problems, err := Load(path, testnet)
	if err != nil || problems != nil || !reflect.DeepEqual(again, s) {
		t.Errorf("stored %+v, and read %+v, %v, %v", s, again, problems, err)
	}

	write := func(text string) {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, text := range []string{"", "nodes", "[]", `{"nodes": 7}`, `{"own": {"on": "yes"}}`} {
		write(text)
		if s, _, err := Load(path, testnet); !errors.Is(err, ErrBroken) || !reflect.DeepEqual(s, New(testnet)) {
			t.Errorf("%q: %+v, %v", text, s, err)
		}
	}
	write(`{"later": 1, "own": {"on": true, "folder": "chain", "prune": true, "peers": ["--exec", "b.example"]}, "proxy": "proxy.example",
		"nodes": [{"address": "http://a.example", "on": true}, {"address": "https://b.example", "on": true}, {"address": "b.example:443"}, {}]}`)
	s, problems, err = Load(path, testnet)
	if err != nil || len(problems) != 6 || addresses(s) != "(https://b.example)" || s.Proxy != "" ||
		!reflect.DeepEqual(s.Own, Own{Prune: true, Peers: []string{"b.example"}}) {
		t.Errorf("a file that somebody has changed: %+v, %d problems %v, %v", s, len(problems), problems, err)
	}
	write(`{"nodes": [{"address": "b.example", "on": true}]}`)
	if s, problems, err = Load(path, testnet); err != nil || problems != nil || addresses(s) != "https://b.example" || !s.Own.Prune {
		t.Errorf("a file with a part of the settings: %+v, %v, %v", s, problems, err)
	}
}
